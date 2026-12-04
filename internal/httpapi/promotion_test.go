package httpapi_test

import (
	"testing"

	"github.com/google/uuid"
)

func (e *env) product(auth, sku string) string {
	e.t.Helper()
	pg := data(e.t, e.want(e.do("POST", "/api/product-groups", auth, false, m{"code": "G" + sku, "name": "G"}), 201))["id"]
	unit := e.unit(auth, "U"+sku)
	return data(e.t, e.want(e.do("POST", "/api/products", auth, false, m{"product_group_id": pg, "unit_id": unit, "sku": sku, "name": "Produk " + sku, "base_price": "1000"}), 201))["id"].(string)
}

func TestPromotionCRUD(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	prod, bonus := e.product(owner, "A"), e.product(owner, "B")

	d := data(t, e.want(e.do("POST", "/api/promotions", owner, false, m{"code": "BXGY", "name": "Beli 2", "type": "buy_x_get_y",
		"product_id": prod, "buy_qty": 2, "get_qty": 1, "get_product_id": bonus, "max_applications": 3,
		"starts_at": "2026-01-01T07:00:00+07:00", "ends_at": "2026-01-31T16:59:00Z",
		"source": "sap", "customer_scope": "customer"}), 201))
	id := d["id"].(string)
	if d["value"] != "0.00" || d["source"] != "manual" || d["customer_scope"] != "all" || d["min_qty"] != float64(1) {
		t.Fatalf("default/field baca-saja: %v", d)
	}
	if d["starts_at"] != "2026-01-01T00:00:00" { // offset dikonversi ke UTC
		t.Fatalf("starts_at harus UTC: %v", d["starts_at"])
	}
	if d["get_product"].(m)["sku"] != "B" {
		t.Fatalf("expand: %v", d)
	}

	for field, body := range map[string]m{
		"code":       {"code": "BXGY", "name": "dobel", "type": "discount_amount", "value": "1"},
		"type":       {"code": "X", "name": "x", "type": "discount_percent", "value": "10"},
		"value":      {"code": "X", "name": "x", "type": "discount_amount", "value": "0"},
		"product_id": {"code": "X", "name": "x", "type": "special_price", "value": "10"},
		"buy_qty":    {"code": "X", "name": "x", "type": "buy_x_get_y", "product_id": prod, "get_qty": 1},
		"min_qty":    {"code": "X", "name": "x", "type": "discount_amount", "value": "1", "min_qty": 0},
	} {
		if r := e.do("POST", "/api/promotions", owner, false, body); r.Code != 422 || !errField(r, field) {
			t.Fatalf("%s: %d %v", field, r.Code, r.Body)
		}
	}
	if r := e.do("POST", "/api/promotions", owner, false, m{"code": "X", "name": "x", "type": "special_price", "value": "1", "product_id": uuid.NewString()}); r.Code != 422 || !errField(r, "product_id") {
		t.Fatalf("produk asing: %d %v", r.Code, r.Body)
	}

	up := data(t, e.want(e.do("PUT", "/api/promotions/"+id, owner, false, m{"type": "discount_amount", "value": "250", "min_qty": 3}), 200))
	if up["value"] != "250.00" || up["min_qty"] != float64(3) || up["buy_qty"] != nil || up["get_product_id"] != nil || up["max_applications"] != nil {
		t.Fatalf("ganti tipe: %v", up)
	}
	list := e.want(e.do("GET", "/api/promotions?type=discount_amount&q=bxgy", owner, false, nil), 200)
	if len(list.Body["data"].([]any)) != 1 {
		t.Fatalf("filter: %v", list.Body)
	}

	// promosi SAP hanya bisa dibaca
	e.sql(`UPDATE promotions SET source='sap', type='volume_price', tiers='[{"min_qty":1,"price":900}]' WHERE id=$1`, id)
	if d := data(t, e.want(e.do("GET", "/api/promotions/"+id, owner, false, nil), 200)); len(d["tiers"].([]any)) != 1 {
		t.Fatalf("tingkat harga: %v", d)
	}
	e.want(e.do("PUT", "/api/promotions/"+id, owner, false, m{"name": "ubah"}), 409)
	e.want(e.do("DELETE", "/api/promotions/"+id, owner, false, nil), 409)
	e.sql("UPDATE promotions SET source='manual'")
	e.want(e.do("DELETE", "/api/promotions/"+id, owner, false, nil), 204)
}

func TestPromotionAksesDanIsolasi(t *testing.T) {
	e := setup(t)
	owner, manager, cashier := e.bearer("owner"), e.bearer("manager"), e.bearer("cashier")
	e.want(e.do("GET", "/api/promotions", manager, false, nil), 200)
	e.want(e.do("POST", "/api/promotions", manager, false, m{}), 403)
	e.want(e.do("GET", "/api/promotions", cashier, false, nil), 403)
	e.want(e.do("GET", "/api/promotions", "", false, nil), 401)

	other, _ := e.otherCompany()
	foreign := uuid.NewString()
	e.sql("INSERT INTO promotions (id, company_id, code, name, created_at, updated_at) VALUES ($1,$2,'F','Asing',now(),now())", foreign, other)
	e.want(e.do("GET", "/api/promotions/"+foreign, owner, false, nil), 404)
	e.want(e.do("PUT", "/api/promotions/"+foreign, owner, false, m{"name": "x"}), 404)
	e.want(e.do("DELETE", "/api/promotions/"+foreign, owner, false, nil), 404)
}

func TestPromotionHierarchy(t *testing.T) {
	e := setup(t)
	owner, manager, cashier := e.bearer("owner"), e.bearer("manager"), e.bearer("cashier")
	order := func(auth string) []any {
		return data(t, e.want(e.do("GET", "/api/promotion-hierarchy", auth, false, nil), 200))["order"].([]any)
	}
	if got := order(manager); len(got) != 5 || got[0] != "sap_period_volume" {
		t.Fatalf("bawaan: %v", got)
	}
	next := []string{"buy_x_get_y", "discount_amount", "special_price", "sap_discount_group", "sap_period_volume"}
	e.want(e.do("PUT", "/api/promotion-hierarchy", manager, false, m{"order": next}), 403)
	e.want(e.do("GET", "/api/promotion-hierarchy", cashier, false, nil), 403)
	for _, bad := range [][]string{nil, next[:4], append(next[:4:4], "buy_x_get_y"), append(next[:4:4], "asing")} {
		if r := e.do("PUT", "/api/promotion-hierarchy", owner, false, m{"order": bad}); r.Code != 422 || !errField(r, "order") {
			t.Fatalf("%v: %d %v", bad, r.Code, r.Body)
		}
	}
	e.want(e.do("PUT", "/api/promotion-hierarchy", owner, false, m{"order": next}), 200)
	if got := order(owner); got[0] != "buy_x_get_y" || got[4] != "sap_period_volume" {
		t.Fatalf("tersimpan: %v", got)
	}
}
