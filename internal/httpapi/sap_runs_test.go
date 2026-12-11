package httpapi_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestSAPRuns(t *testing.T) {
	e := sapSetup(t, []byte(strings.Repeat("k", 32)))
	owner, url := e.bearer("owner"), fakeSAP(t)
	for _, user := range []string{"manager", "cashier"} {
		auth := e.bearer(user)
		for _, c := range [][2]string{{"GET", "/api/sap/runs"}, {"POST", "/api/sap/runs"}, {"POST", "/api/sap/runs/cancel"}} {
			if r := e.do(c[0], c[1], auth, false, nil); r.Code != 403 {
				t.Fatalf("%s %s %s: %d", user, c[0], c[1], r.Code)
			}
		}
	}
	menu := func() string {
		r := e.do("GET", "/api/auth/me", owner, false, nil)
		return fmt.Sprint(r.Body["permissions"].(map[string]any)["admin.sap-import.index"])
	}
	want := func(r resp, code int, contains string) {
		t.Helper()
		if raw := fmt.Sprint(r.Body); r.Code != code || !strings.Contains(raw, contains) {
			t.Fatalf("code %d want %d (%q): %s", r.Code, code, contains, raw)
		}
	}
	start := map[string]any{"mode": "initial"}
	if !strings.Contains(menu(), "visible:false") {
		t.Fatalf("menu impor harus tersembunyi: %s", menu())
	}
	want(e.do("POST", "/api/sap/runs", owner, false, start), 422, "belum aktif")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, nil)), 200, "has_password:true")
	if !strings.Contains(menu(), "visible:true") {
		t.Fatalf("menu impor harus tampil: %s", menu())
	}
	want(e.do("POST", "/api/sap/runs", owner, false, map[string]any{"mode": "bogus"}), 422, "mode")
	want(e.do("POST", "/api/sap/runs", owner, false, map[string]any{"mode": "delta"}), 409, "impor awal")
	want(e.do("PUT", "/api/sap/sync-settings", owner, false, map[string]any{"auto_sync": true, "interval_minutes": 0}), 422, "interval_minutes")
	want(e.do("PUT", "/api/sap/sync-settings", owner, false, map[string]any{"auto_sync": false, "interval_minutes": 60}), 200, "interval_minutes:60")
	want(e.do("PUT", "/api/sap/sync-settings", e.bearer("manager"), false, map[string]any{"auto_sync": true, "interval_minutes": 5}), 403, "")

	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Go(func() { codes[i] = e.do("POST", "/api/sap/runs", owner, false, start).Code })
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == 200 {
			ok++
		} else if c != 409 {
			t.Fatalf("kode: %v", codes)
		}
	}
	if ok != 1 {
		t.Fatalf("hanya satu run aktif: %v", codes)
	}
	want(e.do("GET", "/api/sap/runs", owner, false, nil), 200, "queued")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"db_name": "LAIN"})), 409, "Impor sedang berjalan")
	want(e.do("POST", "/api/sap/runs/cancel", owner, false, nil), 200, "cancelled")
	want(e.do("POST", "/api/sap/runs/cancel", owner, false, nil), 409, "Tidak ada")

	// run macet lebih dari 3 jam tidak menghalangi run baru
	want(e.do("POST", "/api/sap/runs", owner, false, start), 200, "queued")
	exec := func(q string) {
		if _, err := e.pool.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE sap_sync_runs SET updated_at=updated_at - interval '4 hours' WHERE status='queued'")
	want(e.do("POST", "/api/sap/runs", owner, false, start), 200, "macet")
	exec("UPDATE sap_sync_runs SET status='success' WHERE status='queued'")
	exec("UPDATE company_details SET sap_initial_imported_at=now()")
	exec("UPDATE company_details SET sap_stock_synced_at='2026-12-03 20:00:00', sap_stock_sync_error='stok tertahan', timezone='Asia/Jakarta'")
	for _, field := range []string{"stock_synced_at:2026-12-03T20:00:00Z", "stock_sync_error:stok tertahan", "timezone:Asia/Jakarta"} {
		want(e.do("GET", "/api/sap/runs", owner, false, nil), 200, field)
	}
	want(e.do("POST", "/api/sap/runs", owner, false, start), 409, "sudah pernah")

	var audits int
	if err := e.pool.QueryRow(context.Background(), "SELECT count(*) FROM activity_logs WHERE action IN ('sap.import.started','sap.import.cancelled')").Scan(&audits); err != nil || audits != 4 {
		t.Fatalf("audit %d %v", audits, err)
	}
}
