package sap_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/jfebiyanto/easyPOS-Go/internal/sap"
)

func fake(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /b1s/v1/Login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["Password"] != "benar" || in["CompanyDB"] != "DEMO" {
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"code":-304,"message":{"lang":"en-us","value":"Invalid user name or password"}}}`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "B1SESSION", Value: "s1", Path: "/"})
		_, _ = w.Write([]byte(`{}`))
	})
	mux.HandleFunc("GET /b1s/v1/Items", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("B1SESSION"); err != nil || c.Value != "s1" || r.Header.Get("Prefer") != "odata.maxpagesize=200" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Query().Get("$skip") == "" {
			_, _ = w.Write([]byte(`{"value":[{"ItemCode":"A","Price":12345678901234.55}],"odata.nextLink":"Items?$skip=1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"value":[{"ItemCode":"B"}]}`))
	})
	mux.HandleFunc("GET /b1s/v1/Jahat", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"value":[],"odata.nextLink":"http://example.com/b1s/v1/Items"}`))
	})
	mux.HandleFunc("GET /b1s/v1/Pindah", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	})
	mux.HandleFunc("GET /b1s/v1/Html", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte("<html>proxy-internal-detail</html>"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestClient(t *testing.T) {
	ctx := context.Background()
	srv := fake(t)
	cfg := sap.Config{BaseURL: srv.URL + "/b1s/v1/Login", DB: "DEMO", User: "manager", Password: "salah"}
	c, err := sap.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Login(ctx); err == nil || !strings.Contains(err.Error(), "Invalid user name or password") {
		t.Fatalf("pesan SAP harus diteruskan: %v", err)
	}
	cfg.Password = "benar"
	c, _ = sap.New(cfg)
	if err := c.Login(ctx); err != nil {
		t.Fatal(err)
	}
	var got []string
	err = c.Each(ctx, "Items", url.Values{"$select": {"ItemCode"}}, func(row map[string]any) error {
		got = append(got, row["ItemCode"].(string))
		if p, ok := row["Price"].(json.Number); ok && p.String() != "12345678901234.55" {
			t.Errorf("angka harus utuh: %s", p)
		}
		return nil
	})
	if err != nil || strings.Join(got, ",") != "A,B" {
		t.Fatalf("paging: %v %v", got, err)
	}
	noop := func(map[string]any) error { return nil }
	for _, res := range []string{"Jahat", "Pindah"} {
		if err := c.Each(ctx, res, nil, noop); err == nil || !strings.Contains(err.Error(), "host lain") {
			t.Fatalf("%s harus ditolak: %v", res, err)
		}
	}
	if err := c.Each(ctx, "Html", nil, noop); err == nil || strings.Contains(err.Error(), "proxy-internal-detail") {
		t.Fatalf("isi mentah tidak boleh bocor: %v", err)
	}
	if v, err := c.Find(ctx, "TidakAda", nil); v != nil || err != nil {
		t.Fatalf("404 = nil: %v %v", v, err)
	}
}

func TestAlamat(t *testing.T) {
	for ip, ok := range map[string]bool{
		"8.8.8.8": true, "192.168.1.10": true, "10.0.0.5": true, "127.0.0.1": true,
		"169.254.169.254": false, "::ffff:169.254.169.254": false, "fe80::1": false, "0.0.0.0": false, "224.0.0.1": false,
	} {
		if sap.AllowedIP(netip.MustParseAddr(ip)) != ok {
			t.Errorf("%s: harus %v", ip, ok)
		}
	}
	c, _ := sap.New(sap.Config{BaseURL: "http://169.254.169.254/b1s/v1", DB: "x", User: "x", Password: "x"})
	if err := c.Login(context.Background()); err == nil || !strings.Contains(err.Error(), "tidak diizinkan") {
		t.Fatalf("link-local: %v", err)
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		" https://Host:50000/b1s/v1/ ":    "https://host:50000/b1s/v1",
		"https://host:50000/b1s/v1/login": "https://host:50000/b1s/v1",
		"ftp://host/b1s":                  "", "host:50000": "", "https://user:pw@host/b1s": "", "https://host/b1s?x=1": "",
	} {
		got, err := sap.NormalizeURL(in)
		if got != want || (want == "") != (err != nil) {
			t.Errorf("%q => %q %v", in, got, err)
		}
	}
}

func TestSQLQuery(t *testing.T) {
	ctx := context.Background()
	const code, name, sql = "EPOS_STOCK_MUTATION", "nama", `SELECT T0."TransSeq" FROM "OIVL" T0 WHERE T0."TransSeq" > :lastTransSeq`
	var stored string // teks di SAP; kosong = 404
	var calls []string
	var body map[string]string
	list := `{"value":[{"TransSeq":5}],"odata.nextLink":"x"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/List") && list != "":
			_, _ = w.Write([]byte(list))
		case r.Method == http.MethodGet && stored != "":
			_ = json.NewEncoder(w).Encode(map[string]string{"SqlText": stored})
		case r.Method == http.MethodGet || strings.HasSuffix(r.URL.Path, "/List"):
			w.WriteHeader(404)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	c, err := sap.New(sap.Config{BaseURL: srv.URL + "/b1s/v1"})
	if err != nil {
		t.Fatal(err)
	}
	const one = "/b1s/v1/SQLQueries('EPOS_STOCK_MUTATION')"
	ensure := func(label, current, want string) {
		t.Helper()
		stored, calls = current, nil
		if err := c.EnsureSQLQuery(ctx, code, name, sql); err != nil || strings.Join(calls, ", ") != want {
			t.Fatalf("%s: %v %q", label, err, calls)
		}
	}
	ensure("belum ada", "", "GET "+one+", POST /b1s/v1/SQLQueries")
	if len(body) != 3 || body["SqlCode"] != code || body["SqlName"] != name || body["SqlText"] != sql {
		t.Fatalf("body POST: %v", body)
	}
	ensure("teks beda", "SELECT 1", "GET "+one+", PATCH "+one)
	if len(body) != 1 || body["SqlText"] != sql {
		t.Fatalf("body PATCH: %v", body)
	}
	ensure("diformat ulang SAP", "select  T0.TransSeq\r\nFROM OIVL T0 where T0.\"TransSeq\" > :lastTransSeq ", "GET "+one)

	calls = nil
	rows, more, err := c.RunSQLQuery(ctx, code, "lastTransSeq=120")
	if err != nil || !more || len(rows) != 1 || rows[0]["TransSeq"] != json.Number("5") {
		t.Fatalf("run: %v %v %v", rows, more, err)
	}
	if strings.Join(calls, "") != "POST "+one+"/List" || body["ParamList"] != "lastTransSeq=120" {
		t.Fatalf("request: %q %v", calls, body)
	}
	list = `{"value":[]}`
	if _, more, err = c.RunSQLQuery(ctx, code, ""); err != nil || more {
		t.Fatalf("tanpa nextLink: %v %v", more, err)
	}
	list = ""
	if _, _, err = c.RunSQLQuery(ctx, code, ""); !errors.Is(err, sap.ErrNotFound) {
		t.Fatalf("404: %v", err)
	}
}
