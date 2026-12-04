package sap

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/jfebiyanto/easyPOS-Go/internal/audit"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/httpx"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/secret"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/validate"
)

const reenter = "Password SAP tersimpan tidak bisa dibuka (EASYPOS_SECRET_KEY berubah?). Isi ulang password."

type stored struct {
	Enabled, VerifySSL           bool
	URL, DB, User, SealedPass    string
	InitialImportedAt, LastSyncs *time.Time
}

func load(c *crud.Ctx, lock string) (s stored, err error) {
	err = c.Q.QueryRow(c.Ctx, `SELECT sap_enabled, sap_verify_ssl, coalesce(sap_endpoint_url,''), coalesce(sap_db_name,''),
coalesce(sap_username,''), coalesce(sap_password,''), sap_initial_imported_at, sap_last_synced_at FROM company_details WHERE id=$1 `+lock, c.A.CompanyID).
		Scan(&s.Enabled, &s.VerifySSL, &s.URL, &s.DB, &s.User, &s.SealedPass, &s.InitialImportedAt, &s.LastSyncs)
	return s, err
}

func (s stored) view(key []byte) map[string]any {
	return map[string]any{"enabled": s.Enabled, "endpoint_url": s.URL, "db_name": s.DB, "username": s.User,
		"has_password": s.SealedPass != "", "allow_self_signed": !s.VerifySSL, "locked": s.InitialImportedAt != nil,
		"initial_imported_at": s.InitialImportedAt, "last_synced_at": s.LastSyncs, "secret_key_ready": key != nil}
}

// LoadConfig membaca koneksi tersimpan beserta password yang sudah dibuka.
func LoadConfig(c *crud.Ctx, key []byte) (Config, error) {
	s, err := load(c, "")
	if err != nil {
		return Config{}, err
	}
	pass, err := secret.Open(key, s.SealedPass)
	if err != nil {
		return Config{}, invalid("password", reenter)
	}
	return Config{BaseURL: s.URL, DB: s.DB, User: s.User, Password: pass, AllowSelfSigned: !s.VerifySSL}, nil
}

type input struct {
	Enabled         bool   `json:"enabled"`
	EndpointURL     string `json:"endpoint_url"`
	DBName          string `json:"db_name"`
	Username        string `json:"username"`
	Password        string `json:"password"`
	AllowSelfSigned bool   `json:"allow_self_signed"`
	CurrentPassword string `json:"current_password"`
}

func invalid(field, msg string) error { return crud.Invalid(validate.Errors{field: {msg}}) }

// check menormalkan input; password tersimpan tidak boleh ikut ke URL baru.
func (in *input) check(old stored) error {
	errs := validate.Errors{}
	if in.EndpointURL != "" {
		norm, err := NormalizeURL(in.EndpointURL)
		if err != nil {
			errs.Add("endpoint_url", err.Error())
		} else {
			in.EndpointURL = norm
		}
	}
	for field, v := range map[string]struct {
		s   string
		max int
	}{"endpoint_url": {in.EndpointURL, 255}, "db_name": {in.DBName, 60}, "username": {in.Username, 60}, "password": {in.Password, 255}} {
		if len([]rune(v.s)) > v.max {
			errs.Add(field, "Terlalu panjang.")
		}
	}
	if in.Password == "" && old.SealedPass != "" && in.EndpointURL != old.URL {
		errs.Add("password", "URL berubah: isi ulang password SAP.")
	}
	if errs.Any() {
		return crud.Invalid(errs)
	}
	return nil
}

func (in input) complete(old stored) error {
	errs := validate.Errors{}
	for field, v := range map[string]string{"endpoint_url": in.EndpointURL, "db_name": in.DBName, "username": in.Username, "password": in.Password + old.SealedPass} {
		if v == "" {
			errs.Add(field, "Wajib diisi.")
		}
	}
	if errs.Any() {
		return crud.Invalid(errs)
	}
	return nil
}

func (in input) config(old stored, key []byte) (Config, error) {
	pass := in.Password
	if pass == "" {
		var err error
		if pass, err = secret.Open(key, old.SealedPass); err != nil {
			return Config{}, invalid("password", reenter)
		}
	}
	return Config{BaseURL: in.EndpointURL, DB: in.DBName, User: in.Username, Password: pass, AllowSelfSigned: in.AllowSelfSigned}, nil
}

func tryLogin(ctx context.Context, cfg Config) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cl, err := New(cfg)
	if err != nil {
		return err
	}
	if err := cl.Login(ctx); err != nil {
		return err
	}
	cl.Logout(ctx)
	return nil
}

// limiter menghitung kejadian per pengguna dalam satu menit.
// shortcut: di memori satu instance; pindah ke DB bila server lebih dari satu.
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

func (l *limiter) recent(k string) []time.Time {
	keep := l.hits[k][:0]
	for _, t := range l.hits[k] {
		if time.Since(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	l.hits[k] = keep
	return keep
}

func (l *limiter) full(k string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recent(k)) >= 5
}

func (l *limiter) add(k string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.hits[k] = append(l.recent(k), time.Now())
}

var errTooMany = &crud.APIError{Status: http.StatusTooManyRequests, Msg: "Terlalu banyak percobaan. Coba lagi sebentar lagi."}

type handler struct {
	b            *crud.Binder
	key          []byte
	wake         func()
	tests, wrong *limiter
}

// Mount memasang konfigurasi, uji koneksi, dan impor SAP (Owner saja). wake membangunkan pekerja.
func Mount(b *crud.Binder, r chi.Router, key []byte, wake func()) {
	h := &handler{b: b, key: key, wake: wake, tests: &limiter{hits: map[string][]time.Time{}}, wrong: &limiter{hits: map[string][]time.Time{}}}
	r.With(b.Route("admin.company.update-sap")).Get("/sap/config", h.get)
	r.With(b.Route("admin.company.update-sap")).Put("/sap/config", h.put)
	r.With(b.Route("admin.company.test-sap")).Post("/sap/test", h.test)
	r.With(b.Route("admin.sap-import.index")).Get("/sap/runs", h.runs)
	r.With(b.Route("admin.sap-import.run")).Post("/sap/runs", h.startRun)
	r.With(b.Route("admin.sap-import.sync-settings")).Put("/sap/sync-settings", h.syncSettings)
	r.With(b.Route("admin.sap-import.cancel")).Post("/sap/runs/cancel", h.cancelRun)
}

func (h *handler) get(w http.ResponseWriter, r *http.Request) {
	s, err := load(h.b.Ctx(r), "")
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	httpx.JSON(w, 200, map[string]any{"data": s.view(h.key)})
}

func (h *handler) test(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	var in input
	if err := httpx.Decode(r, &in); err != nil {
		httpx.Error(w, 422, "Body tidak valid.")
		return
	}
	old, err := load(c, "")
	if err == nil {
		err = in.check(old)
	}
	if err == nil {
		err = in.complete(old)
	}
	var cfg Config
	if err == nil {
		cfg, err = in.config(old, h.key)
	}
	if err == nil && h.tests.full(c.A.UserID.String()) {
		err = errTooMany
	}
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	h.tests.add(c.A.UserID.String())
	res := map[string]any{"ok": true, "message": "Koneksi ke SAP B1 berhasil."}
	if err := tryLogin(r.Context(), cfg); err != nil {
		res = map[string]any{"ok": false, "message": err.Error()}
	}
	httpx.JSON(w, 200, map[string]any{"data": res})
}

func (h *handler) confirm(c *crud.Ctx, password string) error {
	who := c.A.UserID.String()
	if h.wrong.full(who) {
		return errTooMany
	}
	if password == "" {
		return invalid("current_password", "Isi password akun easyPOS Anda untuk menyimpan.")
	}
	var hash string
	if err := c.Q.QueryRow(c.Ctx, "SELECT password FROM users WHERE id=$1", c.A.UserID).Scan(&hash); err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		h.wrong.add(who)
		return invalid("current_password", "Password akun easyPOS salah.")
	}
	return nil
}

// changes: field yang berubah untuk audit; password tidak pernah ditulis.
func changes(in input, old stored) map[string]any {
	m := map[string]any{}
	diff := func(field string, before, after any) {
		if before != after {
			m[field] = map[string]any{"old": before, "new": after}
		}
	}
	diff("enabled", old.Enabled, in.Enabled)
	diff("endpoint_url", old.URL, in.EndpointURL)
	diff("db_name", old.DB, in.DBName)
	diff("username", old.User, in.Username)
	diff("allow_self_signed", !old.VerifySSL, in.AllowSelfSigned)
	if in.Password != "" {
		m["password"] = "diubah"
	}
	return m
}

func (h *handler) put(w http.ResponseWriter, r *http.Request) {
	c := h.b.Ctx(r)
	var in input
	if err := httpx.Decode(r, &in); err != nil {
		httpx.Error(w, 422, "Body tidak valid.")
		return
	}
	old, err := load(c, "")
	if err == nil {
		err = h.validateSave(c, &in, old)
	}
	if err == nil {
		err = h.save(c, in, old)
	}
	if err != nil {
		crud.WriteErr(w, err)
		return
	}
	h.get(w, r)
}

func (h *handler) validateSave(c *crud.Ctx, in *input, old stored) error {
	locked := old.InitialImportedAt != nil
	if locked && in.DBName != old.DB {
		return invalid("db_name", "Database SAP tidak bisa diganti setelah impor awal.")
	}
	if err := in.check(old); err != nil {
		return err
	}
	if in.Enabled {
		if err := in.complete(old); err != nil {
			return err
		}
	}
	if in.Password != "" && h.key == nil {
		return invalid("password", "Server belum punya EASYPOS_SECRET_KEY; password SAP tidak bisa disimpan.")
	}
	if !locked || len(changes(*in, old)) == 0 {
		return nil
	}
	if err := h.confirm(c, in.CurrentPassword); err != nil {
		return err
	}
	if !in.Enabled {
		return nil
	}
	cfg, err := in.config(old, h.key)
	if err != nil {
		return err
	}
	if err := tryLogin(c.Ctx, cfg); err != nil {
		return invalid("sap_connection", err.Error())
	}
	return nil
}

func (h *handler) save(c *crud.Ctx, in input, seen stored) error {
	return c.E.InTx(c, func(tc *crud.Ctx) error {
		old, err := load(tc, "FOR UPDATE")
		if err != nil {
			return err
		}
		// validasi dilakukan di luar transaksi, jadi tolak bila baris sudah berubah
		if old.URL != seen.URL || old.DB != seen.DB || old.SealedPass != seen.SealedPass || (old.InitialImportedAt == nil) != (seen.InitialImportedAt == nil) {
			return crud.Conflict("Konfigurasi SAP baru saja diubah. Muat ulang halaman.")
		}
		diff := changes(in, old)
		if len(diff) == 0 {
			return nil
		}
		// baris company terkunci di sini dan saat run dibuat, jadi keduanya tidak bisa menyalip
		var running bool
		if err := tc.Q.QueryRow(tc.Ctx, "SELECT EXISTS(SELECT 1 FROM sap_sync_runs WHERE company_id=$1 AND status IN ('queued','running') AND updated_at >= $2)",
			tc.A.CompanyID, time.Now().UTC().Add(-staleAfter)).Scan(&running); err != nil {
			return err
		}
		if running {
			return crud.Conflict("Impor sedang berjalan. Tunggu selesai atau batalkan dulu.")
		}
		sealed := old.SealedPass
		if in.Password != "" {
			if sealed, err = secret.Seal(h.key, in.Password); err != nil {
				return err
			}
		}
		_, err = tc.Q.Exec(tc.Ctx, `UPDATE company_details SET sap_enabled=$2, sap_verify_ssl=$3, sap_endpoint_url=nullif($4,''),
sap_db_name=nullif($5,''), sap_username=nullif($6,''), sap_password=nullif($7,''), updated_at=$8 WHERE id=$1`,
			tc.A.CompanyID, in.Enabled, !in.AllowSelfSigned, in.EndpointURL, in.DBName, in.Username, sealed, time.Now().UTC())
		if err != nil {
			return err
		}
		return audit.Log(tc.Ctx, tc.Q, audit.Entry{CompanyID: tc.A.CompanyID, ActorID: tc.A.UserID, ActorName: tc.A.Name, StoreID: tc.A.StoreID,
			Action: "company.sap_updated", SubjectType: "company", SubjectID: tc.A.CompanyID, Description: "Mengubah konfigurasi integrasi SAP B1", Properties: diff})
	})
}
