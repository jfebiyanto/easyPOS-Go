package sap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/database"
)

const (
	created   = "created"
	updated   = "updated"
	unchanged = "unchanged"
	skipped   = "skipped"
)

type object struct {
	Key, Label, Table string
}

// objects berurutan mengikuti ketergantungan data.
var objects = []object{
	{"tax_group", "Grup Pajak (Output Tax)", "OVTG"},
	{"warehouse", "Gudang", "OWHS"},
	{"credit_card", "Kartu Kredit", "OCRC"},
	{"item_category", "Grup Produk", "OITB"},
	{"manufacturer", "Merek", "OMRC"},
	{"unit", "Satuan", "OUOM"},
	{"customer_group", "Grup Pelanggan", "OCRG"},
	{"customer", "Pelanggan", "OCRD"},
	{"item_master", "Produk", "OITM"},
	{"price_list", "Daftar Harga", "OPLN"},
	{"price_list_detail", "Harga per Produk", "ITM1"},
	{"period_volume", "Diskon Periode & Volume", "OSPP"},
	{"discount_group", "Grup Diskon", "OEDG"},
	{"stock_mutation", "Mutasi Stok", "OIVL"},
	{"warehouse_stock", "Saldo Stok SAP (rekonsiliasi)", "OITW"},
}

type progress struct {
	Status    string `json:"status"`
	Fetched   int    `json:"fetched"`
	Created   int    `json:"created"`
	Updated   int    `json:"updated"`
	Unchanged int    `json:"unchanged"`
	Skipped   int    `json:"skipped"`
}

// Importer menjalankan satu run dari sap_sync_runs yang berstatus running.
type Importer struct {
	Pool  *pgxpool.Pool
	Key   []byte
	Log   *slog.Logger
	Stock *StockMemo // nil = memo kosong per sinkronisasi
}

var errCancelled = errors.New("run dibatalkan")

// rowError: baris SAP yang dilewati dengan alasan.
type rowError string

func (e rowError) Error() string { return string(e) }

type session struct {
	Importer
	ctx                context.Context
	run, company       uuid.UUID
	initial            bool
	unlinked           bool // ada pelanggan easyPOS yang menunggu CardCode
	lastSync           *time.Time
	reconciled         bool // run ini merekonsiliasi seluruh saldo OITW
	today              string
	loc                *time.Location // zona waktu company
	seenRefs           []string       // sap_ref diskon yang masih ada di SAP pada objek berjalan
	client             *Client
	summary            map[string]*progress
	watermarks         map[string]string
	changed            map[string]string               // objek → filter OData "berubah sejak"; kosong = ambil semua
	ids                map[string]map[string]uuid.UUID // tabel → kode SAP → id
	phones, barcodes   map[string]string               // nilai → kode pemilik pada run ini
	retailLists        map[string]uuid.UUID            // PriceListNo → id
	object, currentRow string
}

func (im Importer) Run(ctx context.Context, runID uuid.UUID) error {
	s := &session{Importer: im, ctx: ctx, run: runID, summary: map[string]*progress{}, watermarks: map[string]string{},
		ids: map[string]map[string]uuid.UUID{}, phones: map[string]string{}, barcodes: map[string]string{}, retailLists: map[string]uuid.UUID{}}
	var mode, tz string
	var marksRaw string
	err := im.Pool.QueryRow(ctx, `SELECT r.company_id, r.mode, c.timezone, coalesce(c.sap_sync_watermarks::text,'{}'), c.sap_last_synced_at,
EXISTS(SELECT 1 FROM customers x WHERE x.company_id=c.id AND x.source='manual' AND x.sap_sync_status='pending' AND x.sap_synced_at IS NULL)
FROM sap_sync_runs r JOIN company_details c ON c.id=r.company_id WHERE r.id=$1 AND r.status='running'`, runID).Scan(&s.company, &mode, &tz, &marksRaw, &s.lastSync, &s.unlinked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	s.initial = mode == "initial"
	if !s.initial {
		marks := map[string]string{}
		if err := json.Unmarshal([]byte(marksRaw), &marks); err != nil {
			return fmt.Errorf("membaca penanda sinkronisasi: %w", err)
		}
		s.changed = map[string]string{"items": changedSince(marks["items"], s.lastSync), "business_partners": changedSince(marks["business_partners"], s.lastSync)}
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	s.loc, s.today = loc, time.Now().In(loc).Format(time.DateOnly)
	for _, o := range objects {
		s.summary[o.Key] = &progress{Status: "pending"}
	}
	started := time.Now().UTC()
	err = s.importAll()
	if s.client != nil {
		out, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		s.client.Logout(out)
	}
	return s.finish(started, err)
}

func (s *session) importAll() error {
	if err := s.save(s.ctx); err != nil {
		return err
	}
	cfg, err := LoadConfig(&crud.Ctx{Ctx: s.ctx, Q: s.Pool, A: crud.Actor{CompanyID: s.company}}, s.Key)
	if err != nil {
		var ae *crud.APIError
		if errors.As(err, &ae) {
			return errors.New(reenter)
		}
		return err
	}
	if s.client, err = New(cfg); err != nil {
		return err
	}
	if err := s.client.Login(s.ctx); err != nil {
		return err
	}
	for _, step := range s.steps() {
		if err := s.each(step); err != nil {
			return err
		}
	}
	if err := s.stockStep(); err != nil {
		return err
	}
	return s.balanceStep()
}

type step struct {
	object, resource string
	query            url.Values
	row              func(row map[string]any) (string, error) // "" = di luar cakupan
	refPrefix        string                                   // diskon: sap_ref berawalan ini yang hilang di SAP dinonaktifkan
}

func (s *session) each(st step) error {
	if err := s.checkCancelled(); err != nil {
		return err
	}
	p := s.summary[st.object]
	p.Status = "running"
	if err := s.save(s.ctx); err != nil {
		return err
	}
	s.object, s.seenRefs = st.object, []string{}
	err := s.client.Each(s.ctx, st.resource, st.query, func(row map[string]any) error {
		p.Fetched++
		s.currentRow = ""
		outcome, err := st.row(row)
		if err != nil {
			if !skippable(err) {
				return err
			}
			s.note(err.Error())
			outcome = skipped
		}
		switch outcome {
		case created:
			p.Created++
		case updated:
			p.Updated++
		case unchanged:
			p.Unchanged++
		default:
			p.Skipped++
		}
		if p.Fetched%100 == 0 {
			if err := s.save(s.ctx); err != nil {
				return err
			}
			return s.checkCancelled()
		}
		return nil
	})
	if err == nil && st.refPrefix != "" && !s.initial {
		var off int64
		off, err = s.deactivateMissing(st.refPrefix)
		p.Updated += int(off)
	}
	switch {
	case errors.Is(err, errCancelled):
		p.Status = "pending"
	case err != nil:
		p.Status = "failed"
	default:
		p.Status = "done"
		err = s.save(s.ctx)
	}
	return err
}

// changedSince: batas "ge" membaca ulang baris di detik yang sama agar tidak ada yang terlewat.
// Tanpa penanda: berubah sejak sehari sebelum sinkronisasi terakhir.
func changedSince(mark string, lastSync *time.Time) string {
	if date, clock, ok := strings.Cut(mark, " "); ok {
		return fmt.Sprintf("UpdateDate gt '%[1]s' or (UpdateDate eq '%[1]s' and UpdateTime ge '%[2]s')", date, clock)
	}
	if lastSync != nil {
		return fmt.Sprintf("UpdateDate ge '%s'", lastSync.AddDate(0, 0, -1).Format(time.DateOnly))
	}
	return ""
}

// onlyChanged menambahkan filter delta suatu objek ke query.
func (s *session) onlyChanged(object string, q url.Values) url.Values {
	changed := s.changed[object]
	if changed == "" {
		return q
	}
	if base := q.Get("$filter"); base != "" {
		changed = base + " and (" + changed + ")"
	}
	q.Set("$filter", changed)
	return q
}

// skippable: kesalahan data satu baris; gangguan lain (koneksi, server mati) menggagalkan run.
func skippable(err error) bool {
	var re rowError
	var pe *pgconn.PgError
	return errors.As(err, &re) || errors.As(err, &pe) && (strings.HasPrefix(pe.Code, "22") || strings.HasPrefix(pe.Code, "23"))
}

func (s *session) note(reason string) {
	s.Log.Warn("sap impor: baris dilewati atau disesuaikan", "objek", s.object, "kode", s.currentRow, "alasan", reason)
}

func (s *session) save(ctx context.Context) error {
	raw, err := json.Marshal(s.summary)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, "UPDATE sap_sync_runs SET summary=$2, updated_at=$3 WHERE id=$1", s.run, string(raw), time.Now().UTC())
	return err
}

func (s *session) checkCancelled() error {
	var status string
	if err := s.Pool.QueryRow(s.ctx, "SELECT status FROM sap_sync_runs WHERE id=$1", s.run).Scan(&status); err != nil {
		return err
	}
	if status != "running" {
		return errCancelled
	}
	return nil
}

// finish menutup run; run yang sudah dibatalkan hanya disimpan progresnya.
func (s *session) finish(started time.Time, runErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 30*time.Second)
	defer cancel()
	if err := s.save(ctx); err != nil {
		return errors.Join(runErr, err)
	}
	if errors.Is(runErr, errCancelled) {
		return nil
	}
	if runErr != nil {
		msg := runErr.Error()
		if s.ctx.Err() != nil {
			msg = "terhenti karena server dimatikan"
		}
		if r := []rune(msg); len(r) > 500 {
			msg = string(r[:500])
		}
		_, err := s.Pool.Exec(ctx, "UPDATE sap_sync_runs SET status='failed', error=$2, finished_at=$3, updated_at=$3 WHERE id=$1 AND status='running'", s.run, msg, time.Now().UTC())
		return errors.Join(runErr, err)
	}
	marks, err := json.Marshal(s.watermarks)
	if err != nil {
		return err
	}
	var reconciledAt *time.Time
	if s.reconciled {
		reconciledAt = &started
	}
	return database.InTx(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE sap_sync_runs SET status='success', finished_at=$2, updated_at=$2 WHERE id=$1 AND status='running'", s.run, time.Now().UTC())
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE company_details SET sap_last_synced_at=$2, sap_initial_imported_at=coalesce(sap_initial_imported_at,$2),
sap_stock_reconciled_at=coalesce($4,sap_stock_reconciled_at),
sap_sync_watermarks=(coalesce(sap_sync_watermarks::jsonb,'{}'::jsonb) || $3::jsonb)::json WHERE id=$1`, s.company, started, string(marks), reconciledAt)
		if err != nil {
			return fmt.Errorf("menyimpan penanda sinkronisasi: %w", err)
		}
		return nil
	})
}
