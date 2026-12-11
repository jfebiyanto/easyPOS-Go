// Package payment: kartu kredit (OCRC SAP B1) dan tipe pembayaran. QRIS dan EDC bersifat manual (tanpa Xendit).
package payment

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jfebiyanto/easyPOS-Go/internal/audit"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/httpx"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/storage"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/validate"
)

const (
	kindCash   = "cash"
	kindCustom = "custom"
	cardSAPMsg = "Integrasi SAP aktif: kartu kredit hanya bisa dibaca dan diisi dari SAP B1."
)

func sapEnabled(c *crud.Ctx) (bool, error) {
	var on bool
	err := c.Q.QueryRow(c.Ctx, "SELECT sap_enabled FROM company_details WHERE id=$1", c.A.CompanyID).Scan(&on)
	return on, err
}

var CreditCards = crud.Resource{
	Path: "credit-cards", Table: "credit_cards", Entity: "credit_card", Noun: "Kartu kredit", Key: "admin.credit-cards",
	Search: []string{"code", "name"}, Order: "t.code",
	Fields: []crud.Field{
		crud.S("code", "Kode", 20).Req().Uniq(),
		crud.S("name", "Nama", 150).Req(),
		crud.S("gl_account", "Akun GL", 25),
	},
	Validate: func(c *crud.Ctx, _, _ crud.Record, _ map[string]any, _ validate.Errors) error {
		on, err := sapEnabled(c)
		if err == nil && on {
			return crud.Conflict(cardSAPMsg)
		}
		return err
	},
	Locked: func(c *crud.Ctx, _ crud.Record) string {
		if on, err := sapEnabled(c); err != nil || on { // gagal membaca = tetap terkunci
			return cardSAPMsg
		}
		return ""
	},
}

var PaymentTypes = crud.Resource{
	Path: "payment-types", Table: "payment_types", Entity: "payment_type", Noun: "Tipe pembayaran", Key: "admin.payment-types",
	Search: []string{"code", "description"}, Order: "t.order_number, t.code",
	Fields: []crud.Field{
		crud.S("code", "Kode", 30).Req().Uniq(),
		crud.S("description", "Deskripsi", 500),
		crud.I("order_number", "Urutan").Range("1", "1000000").Req().Def(int64(1)),
		crud.S("kind", "Jenis", 10).In(kindCash, kindCustom),
		crud.S("count_type", "Hitung kas", 10).In("summary", "detail").Req().Def("summary"),
		crud.U("credit_card_id", "Kartu kredit", "credit_cards"),
		crud.B("is_qr_payment", "Pembayaran QR", false),
		crud.B("is_active", "Aktif", true),
		crud.S("qr_image_path", "Gambar QR", 255).RO(), // hanya lewat endpoint unggah
	},
	Expand:    []crud.Expand{{Field: "credit_card_id", As: "credit_card", Table: "credit_cards"}},
	Validate:  validatePaymentType,
	AfterSave: saveStores,
	BeforeWrite: func(_ *crud.Ctx, m, _ crud.Record, _ map[string]any) (map[string]any, error) {
		if m["is_qr_payment"] != true { // bukan pembayaran QR: gambar lama dibuang
			return map[string]any{"qr_image_path": nil}, nil
		}
		return nil, nil
	},
	Decorate: decorate,
}

// storeIDs membaca `store_ids`; provided=false bila tidak dikirim.
func storeIDs(in map[string]any) (ids []string, provided, ok bool) {
	raw, provided := in["store_ids"]
	if !provided {
		return nil, false, true
	}
	list, isList := raw.([]any)
	if !isList {
		return nil, true, false
	}
	for _, v := range list {
		s, _ := v.(string)
		if _, err := uuid.Parse(s); err != nil {
			return nil, true, false
		}
		if s = strings.ToLower(s); !slices.Contains(ids, s) {
			ids = append(ids, s)
		}
	}
	return ids, true, true
}

func validatePaymentType(c *crud.Ctx, m, old crud.Record, in map[string]any, errs validate.Errors) error {
	if m["kind"] == nil { // port PaymentType::booted: kode CASH = cash, selain itu custom
		m["kind"] = kindCustom
		if code, _ := m["code"].(string); strings.EqualFold(code, "CASH") {
			m["kind"] = kindCash
		}
	}
	if m["kind"] == kindCash {
		m["credit_card_id"] = nil // cash tidak dipetakan ke Credit Card SAP
	} else if m["credit_card_id"] == nil {
		on, err := sapEnabled(c)
		if err != nil {
			return err
		}
		if on {
			errs.Add("credit_card_id", "Wajib diisi selama integrasi SAP aktif.")
		}
	}
	// Gambar diunggah lewat endpoint terpisah, jadi tipe QR hanya boleh aktif setelah punya gambar.
	var image string
	if old != nil {
		image, _ = old["qr_image_path"].(string)
	}
	if m["is_qr_payment"] == true && m["is_active"] == true && image == "" {
		errs.Add("is_active", "Unggah gambar QR dulu: simpan sebagai nonaktif, unggah gambarnya, lalu aktifkan.")
	}

	ids, provided, ok := storeIDs(in)
	if !provided && old != nil {
		return nil
	}
	if !ok || len(ids) == 0 {
		errs.Add("store_ids", "Pilih minimal satu gerai.")
		return nil
	}
	var n int
	if err := c.Q.QueryRow(c.Ctx, "SELECT count(*) FROM stores WHERE company_id=$1 AND id = ANY($2::uuid[])", c.A.CompanyID, ids).Scan(&n); err != nil {
		return err
	}
	if n != len(ids) {
		errs.Add("store_ids", "Gerai tidak ditemukan.")
	}
	return nil
}

func saveStores(c *crud.Ctx, id string, m, _ crud.Record, in map[string]any) error {
	ids, provided, _ := storeIDs(in)
	if !provided {
		return nil
	}
	rows, err := c.Q.Query(c.Ctx, "SELECT store_id::text FROM payment_type_store WHERE payment_type_id=$1::uuid ORDER BY 1", id)
	if err != nil {
		return err
	}
	before, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if _, err := c.Q.Exec(c.Ctx, "DELETE FROM payment_type_store WHERE payment_type_id=$1::uuid", id); err != nil {
		return err
	}
	if _, err := c.Q.Exec(c.Ctx, "INSERT INTO payment_type_store (payment_type_id, store_id) SELECT $1::uuid, unnest($2::uuid[])", id, ids); err != nil {
		return err
	}
	// Daftar gerai bukan kolom, jadi tidak ikut diff audit mesin CRUD.
	slices.Sort(ids)
	if slices.Equal(before, ids) {
		return nil
	}
	return audit.Log(c.Ctx, c.Q, audit.Entry{CompanyID: c.A.CompanyID, ActorID: c.A.UserID, ActorName: c.A.Name, StoreID: c.A.StoreID,
		Action: "payment_type.stores_updated", SubjectType: "payment_type", SubjectID: uuid.MustParse(id), Description: fmt.Sprintf("Gerai tipe pembayaran diubah: %v", m["code"]),
		Properties: map[string]any{"old": map[string]any{"store_ids": before}, "new": map[string]any{"store_ids": ids}}})
}

func decorate(c *crud.Ctx, recs []crud.Record, _ bool) error {
	for _, r := range recs {
		r["qr_image_url"] = nil
		if p, _ := r["qr_image_path"].(string); p != "" {
			r["qr_image_url"] = "/media/" + p
		}
		rows, err := c.Q.Query(c.Ctx, "SELECT s.id::text, s.code, s.name FROM payment_type_store p JOIN stores s ON s.id=p.store_id WHERE p.payment_type_id=$1::uuid ORDER BY s.code", r["id"])
		if err != nil {
			return err
		}
		ids, stores := []string{}, []map[string]string{}
		for rows.Next() {
			var id, code, name string
			if err := rows.Scan(&id, &code, &name); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
			stores = append(stores, map[string]string{"id": id, "code": code, "name": name})
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		r["store_ids"], r["stores"] = ids, stores
	}
	return nil
}

// setImage menyimpan path gambar QR ("" = hapus) beserta jejak auditnya.
func setImage(c *crud.Ctx, rec crud.Record, rel, action, desc string) error {
	return c.E.InTx(c, func(tc *crud.Ctx) error {
		var path any
		if rel != "" {
			path = rel
		}
		id := rec["id"].(string)
		if _, err := tc.Q.Exec(tc.Ctx, "UPDATE payment_types SET qr_image_path=$1, updated_at=$2 WHERE company_id=$3 AND id=$4::uuid", path, time.Now().UTC(), c.A.CompanyID, id); err != nil {
			return err
		}
		return audit.Log(tc.Ctx, tc.Q, audit.Entry{CompanyID: c.A.CompanyID, ActorID: c.A.UserID, ActorName: c.A.Name, StoreID: c.A.StoreID,
			Action: action, SubjectType: "payment_type", SubjectID: uuid.MustParse(id), Description: fmt.Sprintf("%s: %v", desc, rec["code"]),
			Properties: map[string]any{"old": map[string]any{"qr_image_path": rec["qr_image_path"]}, "new": map[string]any{"qr_image_path": path}}})
	})
}

// Mount memasang CRUD kartu kredit, tipe pembayaran, dan gambar QR.
func Mount(b *crud.Binder, r chi.Router, storageDir string) {
	b.Mount(r, &CreditCards)

	res := PaymentTypes
	removeImage := func(rec crud.Record) {
		if p, _ := rec["qr_image_path"].(string); p != "" {
			storage.Remove(storageDir, p)
		}
	}
	res.AfterDelete = func(_ *crud.Ctx, rec crud.Record) { removeImage(rec) }
	res.AfterUpdate = func(_ *crud.Ctx, m, old crud.Record) {
		if m["is_qr_payment"] != true {
			removeImage(old)
		}
	}
	b.Mount(r, &res)

	respond := func(w http.ResponseWriter, c *crud.Ctx, id string) {
		out, err := b.One(c, &res, id)
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		httpx.JSON(w, 200, map[string]any{"data": out})
	}
	const path = "/payment-types/{id}/qr-image"

	r.With(b.Route("admin.payment-types.update")).Post(path, func(w http.ResponseWriter, req *http.Request) {
		c := b.Ctx(req)
		rec, err := b.E.Load(c, &res, chi.URLParam(req, "id"))
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		bad := func(msg string) { crud.WriteErr(w, crud.Invalid(validate.Errors{"image": {msg}})) }
		if rec["is_qr_payment"] != true {
			bad("Aktifkan Pembayaran QR dan simpan dulu.")
			return
		}
		rel, invalid, err := storage.SaveImage(w, req, storageDir, "payment-qr")
		if invalid != "" {
			bad(invalid)
			return
		}
		if err == nil {
			if err = setImage(c, rec, rel, "payment_type.qr_image_updated", "Gambar QR diubah"); err != nil {
				storage.Remove(storageDir, rel)
			}
		}
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		removeImage(rec)
		respond(w, c, rec["id"].(string))
	})

	r.With(b.Route("admin.payment-types.update")).Delete(path, func(w http.ResponseWriter, req *http.Request) {
		c := b.Ctx(req)
		rec, err := b.E.Load(c, &res, chi.URLParam(req, "id"))
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		if p, _ := rec["qr_image_path"].(string); p != "" {
			if rec["is_qr_payment"] == true && rec["is_active"] == true {
				crud.WriteErr(w, crud.Conflict("Tipe QR yang aktif wajib punya gambar. Nonaktifkan dulu."))
				return
			}
			if err := setImage(c, rec, "", "payment_type.qr_image_removed", "Gambar QR dihapus"); err != nil {
				crud.WriteErr(w, err)
				return
			}
			removeImage(rec)
		}
		respond(w, c, rec["id"].(string))
	})
}
