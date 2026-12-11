// Package sap: klien SAP Business One Service Layer dan konfigurasinya.
package sap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

type Config struct {
	BaseURL, DB, User, Password string
	AllowSelfSigned             bool
}

type Client struct {
	cfg      Config
	base     *url.URL
	http     *http.Client
	loggedIn bool
}

var errOtherHost = errors.New("SAP B1 mengarahkan ke host lain; ditolak")

// NormalizeURL membuang spasi, garis miring, dan akhiran /Login dari URL Service Layer.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("URL harus berbentuk https://host:50000/b1s/v1")
	}
	u.Host = strings.ToLower(u.Host)
	path := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(strings.ToLower(path), "/login") {
		path = path[:len(path)-len("/login")]
	}
	u.Path, u.RawPath = path, ""
	return u.String(), nil
}

// AllowedIP: LAN privat boleh (SAP sering di LAN/VPN); link-local memuat metadata cloud.
func AllowedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && !ip.IsLinkLocalUnicast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

// diperiksa saat dial, sehingga DNS rebinding tidak bisa melewatinya
func checkDial(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !AllowedIP(ap.Addr()) {
		return errors.New("alamat SAP tidak diizinkan")
	}
	return nil
}

func New(cfg Config) (*Client, error) {
	norm, err := NormalizeURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	base, err := url.Parse(norm)
	if err != nil {
		return nil, err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	// Proxy sengaja tidak dipakai agar pemeriksaan alamat berlaku pada server tujuan.
	tr := &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 15 * time.Second, Control: checkDial}).DialContext,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: cfg.AllowSelfSigned}, //nolint:gosec // pilihan eksplisit Owner
	}
	return &Client{cfg: cfg, base: base, http: &http.Client{Transport: tr, Jar: jar, Timeout: 60 * time.Second,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Host != base.Host || r.URL.Scheme != base.Scheme || len(via) >= 5 {
				return errOtherHost
			}
			return nil
		}}}, nil
}

func (c *Client) url(path string, q url.Values) string {
	s := c.base.String() + "/" + path
	if len(q) > 0 {
		s += "?" + strings.ReplaceAll(q.Encode(), "+", "%20") // Service Layer tidak membaca + sebagai spasi
	}
	return s
}

var errNotFound = errors.New("tidak ditemukan")

// httpError membawa status HTTP agar penolakan SAP bisa dibedakan dari gangguan.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

type notFound struct{ error }

func (notFound) Is(target error) bool { return target == errNotFound }

// do mengembalikan body objek JSON; error 404 cocok dengan errNotFound.
func (c *Client) do(ctx context.Context, method, target, action string, body any) (out map[string]any, err error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Prefer", "odata.maxpagesize=200")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // tanpa URL berisi filter
		}
		return nil, fmt.Errorf("gagal %s di SAP B1: %w", action, err)
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, 64<<20))
	dec.UseNumber()
	decErr := dec.Decode(&out)
	if res.StatusCode >= 300 {
		var err error = &httpError{res.StatusCode, fmt.Sprintf("gagal %s di SAP B1 (HTTP %d): %s", action, res.StatusCode, errorMessage(out))}
		if res.StatusCode == http.StatusNotFound {
			return nil, notFound{err}
		}
		return nil, err
	}
	if decErr != nil && !errors.Is(decErr, io.EOF) { // 204 tanpa body = sukses
		return nil, fmt.Errorf("gagal %s di SAP B1: respons bukan JSON", action)
	}
	return out, nil
}

func errorMessage(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	msg, _ := e["message"].(string)
	if m, ok := e["message"].(map[string]any); ok {
		msg, _ = m["value"].(string)
	}
	if msg == "" {
		return "respons tidak dikenali"
	}
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200])
	}
	return msg
}

func (c *Client) Login(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodPost, c.url("Login", nil), "login",
		map[string]string{"CompanyDB": c.cfg.DB, "UserName": c.cfg.User, "Password": c.cfg.Password})
	c.loggedIn = err == nil
	return err
}

// Logout diabaikan bila gagal: sesi SAP kedaluwarsa sendiri.
func (c *Client) Logout(ctx context.Context) {
	if c.loggedIn {
		_, _ = c.do(ctx, http.MethodPost, c.url("Logout", nil), "logout", nil)
		c.loggedIn = false
	}
}

// Each mengiterasi semua baris resource mengikuti odata.nextLink.
func (c *Client) Each(ctx context.Context, resource string, q url.Values, fn func(row map[string]any) error) error {
	for target := c.url(resource, q); target != ""; {
		out, err := c.do(ctx, http.MethodGet, target, "mengambil "+resource, nil)
		if err != nil {
			return err
		}
		rows, ok := out["value"].([]any)
		if !ok {
			return fmt.Errorf("gagal mengambil %s di SAP B1: respons tanpa daftar", resource)
		}
		for _, r := range rows {
			row, ok := r.(map[string]any)
			if !ok {
				return fmt.Errorf("gagal mengambil %s di SAP B1: baris tidak dikenali", resource)
			}
			if err := fn(row); err != nil {
				return err
			}
		}
		next, _ := out["odata.nextLink"].(string)
		if next == "" {
			next, _ = out["@odata.nextLink"].(string)
		}
		if target, err = c.next(next); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) next(link string) (string, error) {
	if link == "" {
		return "", nil
	}
	if !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
		if strings.HasPrefix(link, "/") {
			return c.base.Scheme + "://" + c.base.Host + link, nil
		}
		return c.base.String() + "/" + link, nil
	}
	u, err := url.Parse(link)
	if err != nil || u.Host != c.base.Host || u.Scheme != c.base.Scheme {
		return "", errOtherHost
	}
	return link, nil
}

// Find mengambil satu resource; nil bila 404.
func (c *Client) Find(ctx context.Context, path string, q url.Values) (map[string]any, error) {
	out, err := c.do(ctx, http.MethodGet, c.url(path, q), "mengambil "+path, nil)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	return out, err
}

func (c *Client) Create(ctx context.Context, path string, body any) (map[string]any, error) {
	return c.do(ctx, http.MethodPost, c.url(path, nil), "membuat "+path, body)
}

func (c *Client) Update(ctx context.Context, path string, body any) error {
	_, err := c.do(ctx, http.MethodPatch, c.url(path, nil), "memperbarui "+path, body)
	return err
}

// EnsureSQLQuery membuat SQL Query tersimpan, atau memperbaruinya bila teksnya berbeda.
func (c *Client) EnsureSQLQuery(ctx context.Context, code, name, sql string) error {
	path := "SQLQueries(" + quote(code) + ")"
	cur, err := c.Find(ctx, path, nil)
	switch {
	case err != nil:
	case cur == nil:
		_, err = c.Create(ctx, "SQLQueries", map[string]string{"SqlCode": code, "SqlName": name, "SqlText": sql})
	case normalizeSQL(str(cur["SqlText"])) != normalizeSQL(sql):
		err = c.Update(ctx, path, map[string]string{"SqlText": sql})
	}
	if err != nil {
		return fmt.Errorf("Gagal menyiapkan SQL Query %s di SAP B1: %w", code, err)
	}
	return nil
}

// SAP menulis ulang teks query; tanpa normalisasi query di-PATCH setiap sinkronisasi.
func normalizeSQL(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, `"`, "")), " "))
}

// RunSQLQuery membaca halaman pertama saja; nextLink tidak diikuti, pemanggil mengulang dengan cursor baru.
func (c *Client) RunSQLQuery(ctx context.Context, code, params string) (rows []map[string]any, hasMore bool, err error) {
	out, err := c.do(ctx, http.MethodPost, c.url("SQLQueries("+quote(code)+")/List", nil), "menjalankan SQL Query "+code,
		map[string]string{"ParamList": params})
	if err != nil {
		return nil, false, err
	}
	if _, ok := out["value"].([]any); !ok {
		return nil, false, fmt.Errorf("gagal menjalankan SQL Query %s di SAP B1: respons tanpa daftar", code)
	}
	return list(out["value"]), out["odata.nextLink"] != nil || out["@odata.nextLink"] != nil, nil
}
