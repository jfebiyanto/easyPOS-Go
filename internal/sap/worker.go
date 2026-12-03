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
	im := Importer{Pool: pool, Key: key, Log: log}
	go func() {
		defer close(w.done)
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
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

func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Wait menunggu pekerja berhenti setelah ctx dibatalkan.
func (w *Worker) Wait() { <-w.done }
