package sap_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// bpSAP: server tiruan Business Partner.
type bpSAP struct {
	writes                  []string
	series, found           string
	loseReply, reject, down bool
}

func (f *bpSAP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[strings.LastIndex(r.URL.Path, "/v1/")+4:]
	reply := func(code int, body string) { w.WriteHeader(code); _, _ = w.Write([]byte(body)) }
	switch {
	case path == "Login" || path == "Logout":
		reply(200, `{}`)
	case f.down:
		reply(502, `{}`)
	case path == "SeriesService_GetDocumentSeries":
		reply(200, `{"value":`+f.series+`}`)
	case r.Method == http.MethodGet:
		if !strings.HasPrefix(r.URL.Query().Get("$filter"), "U_SOL_TRKY eq '") {
			reply(400, `{}`)
			return
		}
		reply(200, `{"value":[`+f.found+`]}`)
	default:
		b, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, r.Method+" "+path+" "+string(b))
		switch {
		case f.reject:
			reply(400, `{"error":{"message":{"value":"email tidak valid"}}}`)
		case f.loseReply:
			reply(502, `{}`)
		default:
			reply(201, `{"CardCode":"CE0001"}`)
		}
	}
}

const goodSeries = `[{"Series":1,"IsManual":"tNO","Locked":"tNO","U_SOL_RETAIL":"N"},{"Series":2,"IsManual":"tYES","U_SOL_RETAIL":"Y"},
{"Series":3,"IsManual":"tNO","Locked":"tYES","U_SOL_RETAIL":"Y"},{"Series":4,"IsManual":"tNO","Locked":"tNO","U_SOL_RETAIL":"Y"}]`

func TestPushPelanggan(t *testing.T) {
	r := newRig(t)
	f := &bpSAP{series: `[]`}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	r.exec("UPDATE company_details SET sap_endpoint_url=$1, sap_initial_imported_at=now()", srv.URL+"/b1s/v1")
	group, id := uuid.New(), uuid.New()
	r.exec("INSERT INTO customer_groups (id, company_id, code, name, source) VALUES ($1,$2,'102','Retail','sap')", group, r.seed.Company)
	r.exec(`INSERT INTO customers (id, company_id, code, name, phone, customer_group_id, source, sap_sync_status)
VALUES ($1,$2,'CR1','Thomas','0812',$3,'manual','pending')`, id, r.seed.Company, group)
	// pelanggan manual yang tidak diantrekan tidak ikut terkirim
	r.exec("INSERT INTO customers (id, company_id, name, source) VALUES ($1,$2,'Diam','manual')", uuid.New(), r.seed.Company)
	push := func() {
		t.Helper()
		f.writes = nil
		if err := r.imp.Push(context.Background()); err != nil {
			t.Log(err)
		}
	}
	state := "SELECT concat_ws(' ', code, sap_sync_status, sap_synced_at IS NOT NULL) FROM customers WHERE name LIKE 'Thomas%'"

	push() // tanpa series retail
	r.want(state, "CR1 failed f")
	r.want("SELECT sap_sync_error LIKE '%Numbering series%' FROM customers WHERE name='Thomas'", "true")
	push() // gagal tidak diulang otomatis
	if len(f.writes) != 0 {
		t.Fatalf("gagal diulang: %q", f.writes)
	}

	f.series, f.loseReply = goodSeries, true
	r.exec("UPDATE customers SET sap_sync_status='pending' WHERE name='Thomas'")
	push() // jawaban hilang: tetap menunggu
	r.want(state, "CR1 pending f")
	for _, part := range []string{"POST BusinessPartners {", `"Series":4`, `"CardType":"cCustomer"`, `"CardName":"Thomas"`, `"Cellular":"0812"`, `"GroupCode":102`,
		`"U_SOL_RETAIL":"N"`, `"U_SOL_FRST":"Y"`, `"U_SOL_TRKY":"` + id.String() + `"`} {
		if len(f.writes) != 1 || !strings.Contains(f.writes[0], part) {
			t.Fatalf("buat BP, tidak ada %s: %q", part, f.writes)
		}
	}

	// BP ternyata sudah dibuat: dipakai lagi, tidak dobel
	f.loseReply, f.found = false, `{"CardCode":"CE0001"}`
	push()
	r.want(state, "CE0001 synced t")
	if len(f.writes) != 1 || !strings.HasPrefix(f.writes[0], "PATCH BusinessPartners('CE0001') ") {
		t.Fatalf("idempoten: %q", f.writes)
	}

	// ubah: PATCH; field yang dikosongkan ikut dikosongkan
	r.exec("UPDATE customers SET name='Thomas S', phone=NULL, sap_sync_status='pending' WHERE name='Thomas'")
	push()
	if len(f.writes) != 1 || !strings.Contains(f.writes[0], `"CardName":"Thomas S"`) || !strings.Contains(f.writes[0], `"Cellular":""`) || strings.Contains(f.writes[0], "Series") {
		t.Fatalf("patch: %q", f.writes)
	}

	f.down = true
	r.exec("UPDATE customers SET sap_sync_status='pending' WHERE name='Thomas S'")
	push()
	r.want(state, "CE0001 pending t")
	f.down, f.reject = false, true
	push()
	r.want(state, "CE0001 failed t")
	r.want("SELECT name||' '||(sap_sync_error LIKE '%email tidak valid%') FROM customers WHERE code='CE0001'", "Thomas S true")
}

// BP buatan easyPOS yang jawabannya hilang tidak boleh diimpor sebagai pelanggan kedua.
func TestDeltaTidakMenggandakanPelanggan(t *testing.T) {
	r := newRig(t)
	r.run()
	id := uuid.New()
	r.exec("INSERT INTO customers (id, company_id, code, name, source, sap_sync_status) VALUES ($1,$2,'CR9','Thomas','manual','pending')", id, r.seed.Company)
	r.fake.rows = map[string]string{"BusinessPartners": `[{"CardCode":"CE0001","CardName":"Thomas","U_SOL_TRKY":"` + id.String() + `"}]`}
	r.delta()
	r.want("SELECT status"+lastRun, "success")
	r.want("SELECT count(*) FROM customers WHERE name='Thomas'", "1")
}
