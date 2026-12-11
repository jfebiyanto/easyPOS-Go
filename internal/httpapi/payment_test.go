package httpapi_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCreditCards(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	id := data(t, e.want(e.do("POST", "/api/credit-cards", owner, false, m{"code": "2", "name": "EDC Bank", "gl_account": "1100"}), 201))["id"].(string)
	if r := e.do("POST", "/api/credit-cards", owner, false, m{"code": "2"}); r.Code != 422 || !errField(r, "code") || !errField(r, "name") {
		t.Fatalf("validasi: %d %v", r.Code, r.Body)
	}
	// dipakai tipe pembayaran → 409
	pt := data(t, e.want(e.do("POST", "/api/payment-types", owner, false, m{"code": "EDC", "credit_card_id": id, "store_ids": []string{e.seed.StoreA.String()}}), 201))["id"].(string)
	e.want(e.do("DELETE", "/api/credit-cards/"+id, owner, false, nil), 409)
	e.want(e.do("DELETE", "/api/payment-types/"+pt, owner, false, nil), 204)

	// integrasi SAP aktif → baca saja
	e.sql("UPDATE company_details SET sap_enabled=true")
	e.want(e.do("GET", "/api/credit-cards", owner, false, nil), 200)
	e.want(e.do("POST", "/api/credit-cards", owner, false, m{"code": "3", "name": "x"}), 409)
	e.want(e.do("PUT", "/api/credit-cards/"+id, owner, false, m{"name": "ubah"}), 409)
	e.want(e.do("DELETE", "/api/credit-cards/"+id, owner, false, nil), 409)
	// custom wajib kartu kredit, cash tidak
	stores := []string{e.seed.StoreA.String()}
	if r := e.do("POST", "/api/payment-types", owner, false, m{"code": "EDC", "store_ids": stores}); r.Code != 422 || !errField(r, "credit_card_id") {
		t.Fatalf("custom tanpa kartu: %d %v", r.Code, r.Body)
	}
	d := data(t, e.want(e.do("POST", "/api/payment-types", owner, false, m{"code": "cash", "credit_card_id": id, "store_ids": stores}), 201))
	if d["kind"] != "cash" || d["credit_card_id"] != nil {
		t.Fatalf("cash: %v", d)
	}
	e.sql("UPDATE company_details SET sap_enabled=false")
	e.want(e.do("DELETE", "/api/credit-cards/"+id, owner, false, nil), 204)
}

func TestPaymentTypes(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	a, b := e.seed.StoreA.String(), e.seed.StoreB.String()

	d := data(t, e.want(e.do("POST", "/api/payment-types", owner, false, m{"code": "TRF", "kind": nil, "store_ids": []string{a, b, a}}), 201))
	id := d["id"].(string)
	if d["kind"] != "custom" || d["count_type"] != "summary" || d["order_number"] != float64(1) || len(d["store_ids"].([]any)) != 2 {
		t.Fatalf("default: %v", d)
	}
	up := data(t, e.want(e.do("PUT", "/api/payment-types/"+id, owner, false, m{"store_ids": []string{b}, "count_type": "detail"}), 200))
	if s := up["store_ids"].([]any); len(s) != 1 || s[0] != b {
		t.Fatalf("sinkron gerai: %v", up)
	}
	if kept := data(t, e.want(e.do("PUT", "/api/payment-types/"+id, owner, false, m{"order_number": 3}), 200)); len(kept["store_ids"].([]any)) != 1 {
		t.Fatalf("gerai tidak boleh hilang bila tidak dikirim: %v", kept)
	}
	e.want(e.do("PUT", "/api/payment-types/"+id, owner, false, m{"store_ids": []string{b}}), 200) // sama → tidak dicatat
	var n int
	var last string
	if err := e.pool.QueryRow(t.Context(), "SELECT count(*), (array_agg(properties::text ORDER BY id DESC))[1] FROM activity_logs WHERE action='payment_type.stores_updated'").Scan(&n, &last); err != nil || n != 2 || strings.Count(last, a) != 1 || strings.Count(last, b) != 2 {
		t.Fatalf("audit gerai (buat + ubah): %v %d %s", err, n, last)
	}
	for field, body := range map[string]m{
		"code":         {"code": "TRF", "store_ids": []string{a}},
		"store_ids":    {"code": "X", "store_ids": []string{}},
		"count_type":   {"code": "X", "count_type": "lain", "store_ids": []string{a}},
		"order_number": {"code": "X", "order_number": 0, "store_ids": []string{a}},
		"is_active":    {"code": "X", "is_qr_payment": true, "store_ids": []string{a}},
	} {
		if r := e.do("POST", "/api/payment-types", owner, false, body); r.Code != 422 || !errField(r, field) {
			t.Fatalf("%s: %d %v", field, r.Code, r.Body)
		}
	}
	if r := e.do("POST", "/api/payment-types", owner, false, m{"code": "X", "store_ids": []string{uuid.NewString()}}); r.Code != 422 || !errField(r, "store_ids") {
		t.Fatalf("gerai asing: %d %v", r.Code, r.Body)
	}

	// gambar hanya untuk tipe QR
	if r := e.upload("/api/payment-types/"+id+"/qr-image", owner, "qr.png", png1x1); r.Code != 422 || !errField(r, "image") {
		t.Fatalf("bukan QR: %d %v", r.Code, r.Body)
	}
	qr := data(t, e.want(e.do("POST", "/api/payment-types", owner, false, m{"code": "QRIS", "is_qr_payment": true, "is_active": false, "store_ids": []string{a}}), 201))["id"].(string)
	path := "/api/payment-types/" + qr + "/qr-image"
	if r := e.upload(path, owner, "qr.png", []byte("bukan gambar")); r.Code != 422 {
		t.Fatalf("isi bukan gambar: %d %v", r.Code, r.Body)
	}
	url := data(t, e.want(e.upload(path, owner, "qr.exe", png1x1), 200))["qr_image_url"].(string)
	if e.rawGet(url) != 200 {
		t.Fatalf("gambar tidak tersaji: %s", url)
	}
	e.want(e.do("PUT", "/api/payment-types/"+qr, owner, false, m{"is_active": true}), 200)
	e.want(e.do("DELETE", path, owner, false, nil), 409) // aktif wajib bergambar
	// bukan QR lagi → gambar dibuang dari data dan disk
	off := data(t, e.want(e.do("PUT", "/api/payment-types/"+qr, owner, false, m{"is_qr_payment": false}), 200))
	if off["qr_image_url"] != nil || e.rawGet(url) != 404 {
		t.Fatalf("gambar lama harus dibuang: %v", off)
	}
	// hapus tipe ikut menghapus file
	e.want(e.do("PUT", "/api/payment-types/"+qr, owner, false, m{"is_qr_payment": true, "is_active": false}), 200)
	url = data(t, e.want(e.upload(path, owner, "qr.png", png1x1), 200))["qr_image_url"].(string)
	e.want(e.do("DELETE", "/api/payment-types/"+qr, owner, false, nil), 204)
	if e.rawGet(url) != 404 {
		t.Fatal("file harus terhapus")
	}
}

func TestPaymentAksesDanIsolasi(t *testing.T) {
	e := setup(t)
	owner, manager, cashier := e.bearer("owner"), e.bearer("manager"), e.bearer("cashier")
	other, _ := e.otherCompany()
	for path, ins := range map[string]string{
		"credit-cards":  "INSERT INTO credit_cards (id, company_id, code, name, created_at, updated_at) VALUES ($1,$2,'F','Asing',now(),now())",
		"payment-types": "INSERT INTO payment_types (id, company_id, code, created_at, updated_at) VALUES ($1,$2,'F',now(),now())",
	} {
		p := "/api/" + path
		e.want(e.do("GET", p, manager, false, nil), 200)
		e.want(e.do("POST", p, manager, false, m{}), 403)
		e.want(e.do("GET", p, cashier, false, nil), 403)
		e.want(e.do("GET", p, "", false, nil), 401)

		foreign := uuid.NewString()
		e.sql(ins, foreign, other)
		e.want(e.do("GET", p+"/"+foreign, owner, false, nil), 404)
		e.want(e.do("PUT", p+"/"+foreign, owner, false, m{"code": "x"}), 404)
		e.want(e.do("DELETE", p+"/"+foreign, owner, false, nil), 404)
	}
	e.want(e.do("POST", "/api/payment-types/"+uuid.NewString()+"/qr-image", manager, false, nil), 403)
}
