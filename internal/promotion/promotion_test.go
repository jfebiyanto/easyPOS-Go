package promotion

import (
	"slices"
	"testing"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/validate"
)

func TestValidatePerTipe(t *testing.T) {
	cases := []struct {
		name string
		in   crud.Record
		bad  []string
	}{
		{"potongan sah", crud.Record{"type": "discount_amount", "value": "500.00"}, nil},
		{"potongan nol", crud.Record{"type": "discount_amount", "value": "0.00"}, []string{"value"}},
		{"potongan tanpa nilai", crud.Record{"type": "discount_amount"}, []string{"value"}},
		{"harga khusus nol boleh", crud.Record{"type": "special_price", "value": "0.00", "product_id": "p"}, nil},
		{"harga khusus tanpa produk", crud.Record{"type": "special_price", "value": "1.00"}, []string{"product_id"}},
		{"beli x tanpa isian", crud.Record{"type": "buy_x_get_y"}, []string{"product_id", "buy_qty", "get_qty"}},
		{"periode terbalik", crud.Record{"type": "discount_amount", "value": "1.00", "starts_at": "2026-05-02T00:00:00", "ends_at": "2026-05-01T00:00:00"}, []string{"ends_at"}},
	}
	for _, c := range cases {
		errs := validate.Errors{}
		_ = validatePromotion(nil, c.in, nil, nil, errs)
		for _, f := range c.bad {
			if !errs.Has(f) {
				t.Errorf("%s: field %s harus error: %v", c.name, f, errs)
			}
		}
		if len(errs) != len(c.bad) {
			t.Errorf("%s: error %v, mau %v", c.name, errs, c.bad)
		}
	}
}

func TestNormalisasiTipe(t *testing.T) {
	m := crud.Record{"type": "buy_x_get_y", "value": "99.00", "min_qty": int64(5), "product_id": "p", "buy_qty": int64(2), "get_qty": int64(1)}
	_ = validatePromotion(nil, m, nil, nil, validate.Errors{})
	if m["value"] != "0.00" || m["min_qty"] != int64(1) || m["buy_qty"] != int64(2) {
		t.Fatalf("beli x: %v", m)
	}
	// ganti tipe: sisa isian beli X gratis Y harus kosong
	m["type"], m["value"], m["get_product_id"], m["max_applications"] = "discount_amount", "10.00", "q", int64(3)
	m["min_qty"] = nil
	_ = validatePromotion(nil, m, nil, nil, validate.Errors{})
	if m["buy_qty"] != nil || m["get_qty"] != nil || m["get_product_id"] != nil || m["max_applications"] != nil || m["min_qty"] != int64(1) {
		t.Fatalf("potongan: %v", m)
	}
}

func TestOrder(t *testing.T) {
	def := sourceKeys()
	if !slices.Equal(Order(nil), def) {
		t.Fatalf("bawaan: %v", Order(nil))
	}
	got := Order([]string{"buy_x_get_y", "asing", "buy_x_get_y"})
	want := []string{"buy_x_get_y", "sap_period_volume", "sap_discount_group", "special_price", "discount_amount"}
	if !slices.Equal(got, want) {
		t.Fatalf("dirapikan: %v", got)
	}
	if !complete(want) || complete(want[:4]) || complete(append(slices.Clone(want[:4]), "buy_x_get_y", "buy_x_get_y")) || complete(append(slices.Clone(want[:4]), "asing")) {
		t.Fatal("complete salah")
	}
}
