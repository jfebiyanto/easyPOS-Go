package sap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/jfebiyanto/easyPOS-Go/internal/audit"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	sqlcdb "github.com/jfebiyanto/easyPOS-Go/internal/db"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/httpx"
)

const staleAfter = 3 * time.Hour

// Active: integrasi menyala dan konfigurasinya lengkap.
func Active(ctx context.Context, q sqlcdb.DBTX, company uuid.UUID) (ok bool, err error) {
	err = q.QueryRow(ctx, `SELECT sap_enabled AND coalesce(sap_endpoint_url,'')<>'' AND coalesce(sap_db_name,'')<>''
AND coalesce(sap_username,'')<>'' AND coalesce(sap_password,'')<>'' FROM company_details WHERE id=$1`, company).Scan(&ok)
	return ok, err
}

type runObject struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Table string `json:"table"`
	progress
}

type runView struct {
	ID         uuid.UUID   `json:"id"`
	Mode       string      `json:"mode"`
	Trigger    string      `json:"trigger"`
	Status     string      `json:"status"`
	Error      string      `json:"error"`
	CreatedAt  *time.Time  `json:"created_at"`
	FinishedAt *time.Time  `json:"finished_at"`
	Objects    []runObject `json:"objects"`
}

func listRuns(c *crud.Ctx) ([]runView, error) {
	rows, err := c.Q.Query(c.Ctx, `SELECT id, mode, trigger, status, coalesce(error,''), created_at, finished_at, coalesce(summary::text,'{}')
FROM sap_sync_runs WHERE company_id=$1 ORDER BY created_at DESC, id DESC LIMIT 5`, c.A.CompanyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runView{}
	for rows.Next() {
		var v runView
		var raw string
		if err := rows.Scan(&v.ID, &v.Mode, &v.Trigger, &v.Status, &v.Error, &v.CreatedAt, &v.FinishedAt, &raw); err != nil {
			return nil, err
		}
		summary := map[string]progress{}
		if err := json.Unmarshal([]byte(raw), &summary); err != nil {
			return nil, err
		}
		for _, o := range objects {
			p := summary[o.Key]
			if p.Status == "" {
				p.Status = "pending"
			}
			v.Objects = append(v.Objects, runObject{o.Key, o.Label, o.Table, p})
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (h *handler) runs(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	var imported, last, stockSynced *time.Time
	var stockError, timezone string
	var products, customers, interval int
	var auto bool
	active, err := Active(c.Ctx, c.Q, c.A.CompanyID)
	if err == nil {
		err = c.Q.QueryRow(c.Ctx, `SELECT sap_initial_imported_at, sap_last_synced_at, sap_auto_sync, sap_sync_interval_minutes,
(SELECT count(*) FROM products WHERE company_id=$1), (SELECT count(*) FROM customers WHERE company_id=$1),
sap_stock_synced_at, coalesce(sap_stock_sync_error,''), timezone
FROM company_details WHERE id=$1`, c.A.CompanyID).Scan(&imported, &last, &auto, &interval, &products, &customers, &stockSynced, &stockError, &timezone)
	}
	var runs []runView
	if err == nil {
		runs, err = listRuns(c)
	}
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	httpx.JSON(w, 200, map[string]any{"data": map[string]any{"active": active, "initial_imported_at": imported,
		"last_synced_at": last, "auto_sync": auto, "interval_minutes": interval,
		"products": products, "customers": customers, "runs": runs,
		"stock_synced_at": stockSynced, "stock_sync_error": stockError, "timezone": timezone}})
}

func logRun(c *crud.Ctx, action, desc string, run uuid.UUID) error {
	return audit.Log(c.Ctx, c.Q, audit.Entry{CompanyID: c.A.CompanyID, ActorID: c.A.UserID, ActorName: c.A.Name, StoreID: c.A.StoreID,
		Action: action, SubjectType: "company", SubjectID: c.A.CompanyID, Description: desc, Properties: map[string]any{"run_id": run}})
}

func (h *handler) startRun(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	var in struct {
		Mode string `json:"mode"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		httpx.Error(w, 422, "Body tidak valid.")
		return
	}
	if err := h.queue(c, in.Mode); err != nil {
		crud.WriteErr(w, err)
		return
	}
	if h.wake != nil {
		h.wake()
	}
	h.runs(w, r)
}

func (h *handler) queue(c *crud.Ctx, mode string) error {
	if mode != "initial" && mode != "delta" {
		return invalid("mode", "mode yang tersedia: initial, delta.")
	}
	active, err := Active(c.Ctx, c.Q, c.A.CompanyID)
	if err != nil {
		return err
	}
	if !active {
		return invalid("mode", "Integrasi SAP B1 belum aktif atau konfigurasinya belum lengkap.")
	}
	return c.E.InTx(c, func(tc *crud.Ctx) error {
		var imported bool
		if err := tc.Q.QueryRow(tc.Ctx, "SELECT sap_initial_imported_at IS NOT NULL FROM company_details WHERE id=$1 FOR UPDATE", tc.A.CompanyID).Scan(&imported); err != nil {
			return err
		}
		if imported && mode == "initial" {
			return crud.Conflict("Impor awal sudah pernah dijalankan.")
		}
		if !imported && mode == "delta" {
			return crud.Conflict("Jalankan impor awal dulu.")
		}
		now := time.Now().UTC()
		if _, err := tc.Q.Exec(tc.Ctx, `UPDATE sap_sync_runs SET status='failed', error='macet: tidak ada progres lebih dari 3 jam', finished_at=$2, updated_at=$2
WHERE company_id=$1 AND status IN ('queued','running') AND updated_at < $3`, tc.A.CompanyID, now, now.Add(-staleAfter)); err != nil {
			return err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		_, err = tc.Q.Exec(tc.Ctx, `INSERT INTO sap_sync_runs (id, company_id, mode, trigger, status, created_at, updated_at)
VALUES ($1,$2,$3,'manual','queued',$4,$4)`, id, tc.A.CompanyID, mode, now)
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.ConstraintName == "sap_sync_runs_active" {
			return crud.Conflict("Masih ada impor yang berjalan.")
		}
		if err != nil {
			return err
		}
		return logRun(tc, "sap.import.started", "Memulai impor SAP B1", id)
	})
}

func (h *handler) syncSettings(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	var in struct {
		AutoSync bool `json:"auto_sync"`
		Interval int  `json:"interval_minutes"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		httpx.Error(w, 422, "Body tidak valid.")
		return
	}
	if in.Interval < 1 || in.Interval > 10080 {
		crud.WriteErr(w, invalid("interval_minutes", "Isi 1 sampai 10080 menit."))
		return
	}
	err := c.E.InTx(c, func(tc *crud.Ctx) error {
		tag, err := tc.Q.Exec(tc.Ctx, `UPDATE company_details SET sap_auto_sync=$2, sap_sync_interval_minutes=$3, updated_at=$4
WHERE id=$1 AND (sap_auto_sync, sap_sync_interval_minutes) IS DISTINCT FROM ($2, $3)`, tc.A.CompanyID, in.AutoSync, in.Interval, time.Now().UTC())
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return audit.Log(tc.Ctx, tc.Q, audit.Entry{CompanyID: tc.A.CompanyID, ActorID: tc.A.UserID, ActorName: tc.A.Name, StoreID: tc.A.StoreID,
			Action: "company.sap_sync_updated", SubjectType: "company", SubjectID: tc.A.CompanyID, Description: "Mengubah jadwal sinkronisasi SAP B1",
			Properties: map[string]any{"auto_sync": in.AutoSync, "interval_minutes": in.Interval}})
	})
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	h.runs(w, r)
}

func (h *handler) cancelRun(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	err := c.E.InTx(c, func(tc *crud.Ctx) error {
		var id uuid.UUID
		err := tc.Q.QueryRow(tc.Ctx, `UPDATE sap_sync_runs SET status='cancelled', error='Dibatalkan pengguna.', finished_at=$2, updated_at=$2
WHERE company_id=$1 AND status IN ('queued','running') RETURNING id`, tc.A.CompanyID, time.Now().UTC()).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return crud.Conflict("Tidak ada impor yang berjalan.")
		}
		if err != nil {
			return err
		}
		return logRun(tc, "sap.import.cancelled", "Membatalkan impor SAP B1", id)
	})
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	h.runs(w, r)
}
