package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jfebiyanto/easyPOS-Go/internal/httpapi"
	"github.com/jfebiyanto/easyPOS-Go/internal/identity"
	"github.com/jfebiyanto/easyPOS-Go/internal/testutil"
)

func sapSetup(t *testing.T, key []byte) *env {
	pool, _, seed := testutil.NewDB(t)
	loc, _ := time.LoadLocation("Asia/Jakarta")
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{Pool: pool, Identity: identity.New(pool), Loc: loc, LoginLimit: 1000, StorageDir: t.TempDir(), SecretKey: key}))
	t.Cleanup(srv.Close)
	return &env{t: t, pool: pool, seed: seed, url: srv.URL}
}

func fakeSAP(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if strings.HasSuffix(r.URL.Path, "/Login") && in["Password"] != "pw-sap-rahasia" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":{"value":"Invalid user name or password"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/b1s/v1"
}

func sapBody(url string, over map[string]any) map[string]any {
	b := map[string]any{"enabled": true, "endpoint_url": url, "db_name": "SBODEMO", "username": "manager", "password": "pw-sap-rahasia", "allow_self_signed": false}
	for k, v := range over {
		b[k] = v
	}
	return b
}

func TestSAPConfig(t *testing.T) {
	e := sapSetup(t, []byte(strings.Repeat("k", 32)))
	owner, url := e.bearer("owner"), fakeSAP(t)
	for _, user := range []string{"manager", "cashier"} {
		auth := e.bearer(user)
		for _, c := range [][2]string{{"GET", "/api/sap/config"}, {"PUT", "/api/sap/config"}, {"POST", "/api/sap/test"}} {
			if r := e.do(c[0], c[1], auth, false, nil); r.Code != 403 {
				t.Fatalf("%s %s %s: %d", user, c[0], c[1], r.Code)
			}
		}
	}
	want := func(r resp, code int, contains string) {
		t.Helper()
		raw := fmt.Sprint(r.Body)
		if r.Code != code || !strings.Contains(raw, contains) {
			t.Fatalf("code %d want %d (%q): %s", r.Code, code, contains, raw)
		}
		if strings.Contains(raw, "pw-sap-rahasia") {
			t.Fatalf("password bocor: %s", raw)
		}
	}
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": ""})), 422, "password")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody("ftp://x", nil)), 422, "endpoint_url")
	want(e.do("POST", "/api/sap/test", owner, false, map[string]any{"endpoint_url": url, "db_name": "SBODEMO", "username": "manager", "password": "salah"}), 200, "Invalid user name")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url+"/Login", nil)), 200, "has_password:true")

	var stored string
	if err := e.pool.QueryRow(context.Background(), "SELECT sap_password FROM company_details").Scan(&stored); err != nil || !strings.HasPrefix(stored, "v1:") || strings.Contains(stored, "rahasia") {
		t.Fatalf("harus terenkripsi: %q %v", stored, err)
	}
	var logs string
	if err := e.pool.QueryRow(context.Background(), "SELECT coalesce(string_agg(properties::text,' '),'') FROM activity_logs WHERE action='company.sap_updated'").Scan(&logs); err != nil || !strings.Contains(logs, "endpoint_url") || strings.Contains(logs, "pw-sap") || strings.Contains(logs, "v1:") {
		t.Fatalf("audit: %q %v", logs, err)
	}

	// uji koneksi dengan nilai tersimpan; URL lain tanpa password ditolak
	want(e.do("POST", "/api/sap/test", owner, false, map[string]any{"endpoint_url": url, "db_name": "SBODEMO", "username": "manager"}), 200, "ok:true")
	other := fakeSAP(t)
	want(e.do("POST", "/api/sap/test", owner, false, map[string]any{"endpoint_url": other, "db_name": "SBODEMO", "username": "manager"}), 422, "password")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(other, map[string]any{"password": ""})), 422, "password")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "username": "lain"})), 200, "lain")

	// setelah impor awal koneksi terkunci
	if _, err := e.pool.Exec(context.Background(), "UPDATE company_details SET sap_initial_imported_at=now()"); err != nil {
		t.Fatal(err)
	}
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "username": "lain", "db_name": "LAIN"})), 422, "db_name")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "username": "lain"})), 200, "locked:true") // tanpa perubahan
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": ""})), 422, "current_password")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "salah", "current_password": testutil.Password})), 422, "sap_connection")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "current_password": testutil.Password})), 200, "manager")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "enabled": false})), 422, "current_password")
	for i := 0; i < 4; i++ { // 1 salah (kosong tidak dihitung) + 4 = 5
		e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "enabled": false, "current_password": "salah"}))
	}
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "enabled": false, "current_password": "salah"})), 422, "current_password")
	want(e.do("PUT", "/api/sap/config", owner, false, sapBody(url, map[string]any{"password": "", "enabled": false, "current_password": testutil.Password})), 429, "Terlalu banyak")
}

func TestSAPConfigTanpaKey(t *testing.T) {
	e := sapSetup(t, nil)
	r := e.do("PUT", "/api/sap/config", e.bearer("owner"), false, sapBody(fakeSAP(t), nil))
	if r.Code != 422 || !strings.Contains(fmt.Sprint(r.Body), "EASYPOS_SECRET_KEY") {
		t.Fatalf("%d %v", r.Code, r.Body)
	}
}

func TestSAPKeyBerganti(t *testing.T) {
	e := sapSetup(t, []byte(strings.Repeat("k", 32)))
	owner, url := e.bearer("owner"), fakeSAP(t)
	if _, err := e.pool.Exec(context.Background(), "UPDATE company_details SET sap_endpoint_url=$1, sap_db_name='SBODEMO', sap_username='manager', sap_password='v1:AAAA'", url); err != nil {
		t.Fatal(err)
	}
	r := e.do("POST", "/api/sap/test", owner, false, map[string]any{"endpoint_url": url, "db_name": "SBODEMO", "username": "manager"})
	if r.Code != 422 || !strings.Contains(fmt.Sprint(r.Body), "Isi ulang") {
		t.Fatalf("%d %v", r.Code, r.Body)
	}
}
