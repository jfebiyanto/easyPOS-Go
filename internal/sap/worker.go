package sap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Worker menjalankan antrean sap_sync_runs di dalam proses serve.
// shortcut: satu instance server; pakai advisory lock Postgres bila kelak lebih dari satu.
type Worker struct{ wake, done chan struct{} }

// StartWorker menandai run yang terputus sebagai gagal lalu memproses antrean tiap menit atau saat Wake.
func StartWorker(ctx context.Context, pool *pgxpool.Pool, key []byte, log *slog.Logger) *Worker {
	w := &Worker{wake: make(chan struct{}, 1), done: make(chan struct{})}
	if _, err := pool.Exec(ctx, "UPDATE sap_sync_runs SET status='failed', error='terhenti karena server dimulai ulang', finished_at=$1, updated_at=$1 WHERE status='running'", time.Now().UTC()); err != nil {
		log.Error("sap: menutup run terputus", "error", err)
	}
	im := Importer{Pool: pool, Key: key, Log: log, Stock: NewStockMemo()}
	go func() {
		defer close(w.done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			if err := Schedule(ctx, pool); err != nil && ctx.Err() == nil {
				log.Error("sap: menjadwalkan sinkronisasi", "error", err)
			}
			for ctx.Err() == nil {
				id, err := claim(ctx, pool)
				if err != nil && ctx.Err() == nil {
					log.Error("sap: mengambil antrean", "error", err)
				}
				if id == uuid.Nil {
					break
				}
				if err := im.safeRun(ctx, id); err != nil {
					log.Error("sap: impor gagal", "run", id, "error", err)
				}
			}
			if err := im.safePush(ctx); err != nil && ctx.Err() == nil {
				log.Error("sap: mengirim data", "error", err)
			}
			if err := im.safeStock(ctx); err != nil && ctx.Err() == nil {
				log.Error("sap: sinkronisasi stok", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-w.wake:
			case <-tick.C:
			}
		}
	}()
	return w
}

// Schedule mengantrekan sinkronisasi delta bagi company yang intervalnya sudah lewat. Run delta terakhir
// ikut dihitung agar run gagal atau dibatalkan tidak diulang tiap menit.
func Schedule(ctx context.Context, pool *pgxpool.Pool) error {
	now := time.Now().UTC()
	rows, err := pool.Query(ctx, `SELECT c.id FROM company_details c WHERE c.sap_enabled AND c.sap_auto_sync AND c.sap_initial_imported_at IS NOT NULL
AND coalesce(c.sap_endpoint_url,'')<>'' AND coalesce(c.sap_db_name,'')<>'' AND coalesce(c.sap_username,'')<>'' AND coalesce(c.sap_password,'')<>''
AND coalesce(c.sap_last_synced_at <= $1::timestamp - make_interval(mins => c.sap_sync_interval_minutes), true)
AND NOT EXISTS(SELECT 1 FROM sap_sync_runs r WHERE r.company_id=c.id AND (r.status IN ('queued','running')
OR r.mode='delta' AND r.created_at > $1::timestamp - make_interval(mins => c.sap_sync_interval_minutes)))`, now)
	if err != nil {
		return err
	}
	due, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, company := range due {
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		// indeks unik sap_sync_runs_active menahan balapan dengan tombol manual
		if _, err := pool.Exec(ctx, `INSERT INTO sap_sync_runs (id, company_id, mode, trigger, status, created_at, updated_at)
VALUES ($1,$2,'delta','schedule','queued',$3,$3) ON CONFLICT DO NOTHING`, id, company, now); err != nil {
			return err
		}
	}
	return nil
}

func claim(ctx context.Context, pool *pgxpool.Pool) (id uuid.UUID, err error) {
	err = pool.QueryRow(ctx, `UPDATE sap_sync_runs SET status='running', started_at=$1, updated_at=$1
WHERE id=(SELECT id FROM sap_sync_runs WHERE status='queued' ORDER BY created_at LIMIT 1) AND status='queued' RETURNING id`, time.Now().UTC()).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// safeRun menjaga server tetap hidup bila importer panik.
func (im Importer) safeRun(ctx context.Context, id uuid.UUID) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panik: %v", p)
			_, _ = im.Pool.Exec(context.WithoutCancel(ctx), "UPDATE sap_sync_runs SET status='failed', error='kesalahan internal; lihat log server' WHERE id=$1", id)
		}
	}()
	return im.Run(ctx, id)
}

func (im Importer) safePush(ctx context.Context) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panik: %v", p)
		}
	}()
	return im.Push(ctx)
}

func (im Importer) safeStock(ctx context.Context) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panik: %v", p)
		}
	}()
	return im.StockTick(ctx)
}

func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Wait menunggu pekerja berhenti setelah ctx dibatalkan.
func (w *Worker) Wait() { <-w.done }
