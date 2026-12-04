// Package promotion: master promosi dan hierarki sumber diskon. Mesin perhitungannya ada di fase 4.
package promotion

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/jfebiyanto/easyPOS-Go/internal/audit"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/httpx"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/validate"
)

const (
	typeBuyXGetY     = "buy_x_get_y"
	typeSpecialPrice = "special_price"
	typeFixed        = "discount_amount"
)

// manualTypes: tipe yang boleh dibuat di sini. discount_percent dan volume_price hanya datang dari SAP B1.
var manualTypes = []string{typeFixed, typeSpecialPrice, typeBuyXGetY}

var Promotions = crud.Resource{
	Path: "promotions", Table: "promotions", Entity: "promotion", Noun: "Promosi", Key: "admin.promotions",
	Search: []string{"code", "name"}, Filters: []string{"type"},
	Fields: []crud.Field{
		crud.S("code", "Kode", 30).Req().Uniq(),
		crud.S("name", "Nama", 150).Req(),
		crud.S("type", "Tipe", 30).Req().In(manualTypes...),
		crud.D("value", "Nilai", 2).Range("0", "9999999999999.99"),
		crud.U("product_id", "Produk", "products"),
		crud.I("min_qty", "Min qty").Range("1", "1000000"),
		crud.I("buy_qty", "Beli (X)").Range("1", "1000000"),
		crud.I("get_qty", "Gratis (Y)").Range("1", "1000000"),
		crud.U("get_product_id", "Produk bonus", "products"),
		crud.I("max_applications", "Maks. kelipatan").Range("1", "1000000"),
		crud.Ts("starts_at", "Mulai"),
		crud.Ts("ends_at", "Berakhir"),
		crud.B("is_active", "Aktif", true),
		crud.S("description", "Deskripsi", 500),
		// Diisi impor SAP (fase 2); promosi manual memakai default kolom (source=manual, customer_scope=all).
		crud.S("source", "Sumber", 10).RO(),
		crud.S("sap_ref", "Referensi SAP", 100).RO(),
		crud.U("brand_id", "Merek", "brands").RO(),
		crud.U("product_group_id", "Grup produk", "product_groups").RO(),
		crud.S("customer_scope", "Sasaran pelanggan", 20).RO(),
		crud.S("customer_ref", "Kode pelanggan/grup", 50).RO(),
		crud.S("price_list_code", "Kode price list", 30).RO(),
	},
	Expand: []crud.Expand{
		{Field: "product_id", As: "product", Table: "products", Cols: []string{"sku", "name"}},
		{Field: "get_product_id", As: "get_product", Table: "products", Cols: []string{"sku", "name"}},
		{Field: "brand_id", As: "brand", Table: "brands"},
		{Field: "product_group_id", As: "product_group", Table: "product_groups"},
	},
	Validate: validatePromotion,
	Decorate: addTiers,
	Locked: func(_ *crud.Ctx, r crud.Record) string {
		if r["source"] == "sap" {
			return "Promosi dari SAP B1 hanya bisa dibaca; ubah di SAP lalu sinkronkan."
		}
		return ""
	},
}

// validatePromotion: aturan yang bergantung tipe (port Promotion::rules) lalu pengosongan field
// yang tidak dipakai tipe terpilih (port Promotion::normalize).
func validatePromotion(_ *crud.Ctx, m, _ crud.Record, _ map[string]any, errs validate.Errors) error {
	typ, _ := m["type"].(string)
	value, _ := m["value"].(string)
	require := func(field string) {
		if m[field] == nil {
			errs.Add(field, "Wajib diisi.")
		}
	}
	switch typ {
	case typeFixed:
		require("value")
		if value != "" && strings.Trim(value, "0.") == "" {
			errs.Add("value", "Harus lebih dari 0.")
		}
	case typeSpecialPrice:
		require("value")
		require("product_id")
	case typeBuyXGetY:
		require("product_id")
		require("buy_qty")
		require("get_qty")
	}
	from, _ := m["starts_at"].(string)
	until, _ := m["ends_at"].(string)
	if from != "" && until != "" && until < from { // format ISO: urutan teks = urutan waktu
		errs.Add("ends_at", "Tidak boleh sebelum waktu mulai.")
	}

	if typ == typeBuyXGetY {
		m["value"], m["min_qty"] = "0.00", int64(1)
		return nil
	}
	if m["min_qty"] == nil {
		m["min_qty"] = int64(1)
	}
	m["buy_qty"], m["get_qty"], m["get_product_id"], m["max_applications"] = nil, nil, nil, nil
	return nil
}

// addTiers menyertakan tingkat harga promosi volume_price (kolom json, hanya diisi impor SAP).
func addTiers(c *crud.Ctx, recs []crud.Record, _ bool) error {
	by := map[string]crud.Record{}
	ids := []string{}
	for _, r := range recs {
		if r["type"] == "volume_price" {
			id := r["id"].(string)
			by[id], ids = r, append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := c.Q.Query(c.Ctx, "SELECT id::text, coalesce(tiers::text,'[]') FROM promotions WHERE id = ANY($1::uuid[])", ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		by[id]["tiers"] = json.RawMessage(raw)
	}
	return rows.Err()
}

// ---- hierarki ----

type Source struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// HierarchySources: sumber diskon; urutan di sini = urutan bawaan.
var HierarchySources = []Source{
	{"sap_period_volume", "Period & Volume Discount (SAP B1)"},
	{"sap_discount_group", "Discount Group (SAP B1)"},
	{typeSpecialPrice, "Harga Khusus (easyPOS)"},
	{typeFixed, "Potongan Tetap (easyPOS)"},
	{typeBuyXGetY, "Beli X Gratis Y (easyPOS)"},
}

func sourceKeys() []string {
	out := make([]string, len(HierarchySources))
	for i, s := range HierarchySources {
		out[i] = s.Key
	}
	return out
}

// Order merapikan urutan tersimpan: kunci tak dikenal/dobel dibuang, yang belum tersimpan ditaruh di bawah.
func Order(saved []string) []string {
	known := sourceKeys()
	out := []string{}
	for _, k := range append(slices.Clone(saved), known...) {
		if slices.Contains(known, k) && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// complete: true bila order berisi semua sumber tepat sekali.
func complete(order []string) bool {
	return len(order) == len(HierarchySources) && slices.Equal(Order(order), order)
}

// LoadOrder membaca hierarki company (dipakai juga mesin promosi fase 4).
func LoadOrder(c *crud.Ctx) ([]string, error) {
	var raw []byte
	if err := c.Q.QueryRow(c.Ctx, "SELECT promotion_hierarchy FROM company_details WHERE id=$1", c.A.CompanyID).Scan(&raw); err != nil {
		return nil, err
	}
	var saved []string
	_ = json.Unmarshal(raw, &saved) // kosong atau rusak = urutan bawaan
	return Order(saved), nil
}

// Mount memasang CRUD promosi dan endpoint hierarki.
func Mount(b *crud.Binder, r chi.Router) {
	b.Mount(r, &Promotions)

	show := func(w http.ResponseWriter, c *crud.Ctx) {
		order, err := LoadOrder(c)
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		httpx.JSON(w, 200, map[string]any{"data": map[string]any{"order": order, "sources": HierarchySources}})
	}

	r.With(b.Route("admin.promotion-hierarchy.edit")).Get("/promotion-hierarchy", func(w http.ResponseWriter, req *http.Request) {
		show(w, b.Ctx(req))
	})

	r.With(b.Route("admin.promotion-hierarchy.update")).Put("/promotion-hierarchy", func(w http.ResponseWriter, req *http.Request) {
		c := b.Ctx(req)
		var in struct {
			Order []string `json:"order"`
		}
		if err := httpx.Decode(req, &in); err != nil || !complete(in.Order) {
			crud.WriteErr(w, crud.Invalid(validate.Errors{"order": {"Harus berisi semua sumber diskon, masing-masing tepat sekali."}}))
			return
		}
		old, err := LoadOrder(c)
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		raw, _ := json.Marshal(in.Order)
		err = b.E.InTx(c, func(tc *crud.Ctx) error {
			if _, err := tc.Q.Exec(tc.Ctx, "UPDATE company_details SET promotion_hierarchy=$1::json, updated_at=$2 WHERE id=$3", string(raw), time.Now().UTC(), c.A.CompanyID); err != nil {
				return err
			}
			return audit.Log(tc.Ctx, tc.Q, audit.Entry{CompanyID: c.A.CompanyID, ActorID: c.A.UserID, ActorName: c.A.Name, StoreID: c.A.StoreID,
				Action: "promotion.hierarchy_updated", Description: fmt.Sprintf("Hierarki promosi diubah: %s", strings.Join(in.Order, " > ")),
				Properties: map[string]any{"old": old, "new": in.Order}})
		})
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		show(w, c)
	})
}
