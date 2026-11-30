// Package partner: grup pelanggan dan pelanggan. Tanpa poin/loyalty.
package partner

import (
	"errors"
	"fmt"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/numbering"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/validate"
)

const (
	sourceSAP = "sap"
	sapLocked = "Data dari SAP B1 hanya bisa dibaca; ubah di SAP lalu sinkronkan."
)

// guardSAP menolak perubahan field yang dikuasai SAP B1 pada baris source=sap.
func guardSAP(m, old crud.Record, fields ...string) error {
	if old == nil || old["source"] != sourceSAP {
		return nil
	}
	for _, f := range fields {
		if fmt.Sprint(m[f]) != fmt.Sprint(old[f]) {
			return crud.Conflict(sapLocked)
		}
	}
	return nil
}

func noDeleteSAP(r crud.Record) string {
	if r["source"] == sourceSAP {
		return "Data dari SAP B1 tidak bisa dihapus."
	}
	return ""
}

var CustomerGroups = crud.Resource{
	Path: "customer-groups", Table: "customer_groups", Entity: "customer_group", Noun: "Grup pelanggan", Key: "admin.customer-groups",
	Search: []string{"code", "name"}, Order: "t.code",
	Fields: []crud.Field{
		crud.S("code", "Kode", 30).Req().Uniq(),
		crud.S("name", "Nama", 150).Req(),
		crud.B("is_default", "Default", false),
		crud.B("is_active", "Aktif", true),
		crud.S("source", "Sumber", 10).RO(),
	},
	Validate: func(_ *crud.Ctx, m, old crud.Record, _ map[string]any, errs validate.Errors) error {
		if m["is_default"] == true && m["is_active"] != true {
			errs.Add("is_default", "Grup nonaktif tidak bisa menjadi default.")
		}
		return guardSAP(m, old, "code", "name", "is_active") // penanda default tetap diatur di sini
	},
	AfterSave: func(c *crud.Ctx, id string, m, _ crud.Record, _ map[string]any) error {
		if m["is_default"] != true { // satu default per company
			return nil
		}
		_, err := c.Q.Exec(c.Ctx, "UPDATE customer_groups SET is_default=false, updated_at=$1 WHERE company_id=$2 AND id<>$3::uuid AND is_default", time.Now().UTC(), c.A.CompanyID, id)
		return err
	},
	CanDelete: func(_ *crud.Ctx, r crud.Record) (string, error) {
		if msg := noDeleteSAP(r); msg != "" {
			return msg, nil
		}
		if r["is_default"] == true {
			return "Grup default tidak bisa dihapus; jadikan grup lain default dulu.", nil
		}
		return "", nil // grup yang dipakai pelanggan ditolak oleh cek pemakaian otomatis
	},
}

var Customers = crud.Resource{
	Path: "customers", Table: "customers", Entity: "customer", Noun: "Pelanggan", Key: "admin.customers", Show: true,
	Search: []string{"code", "name", "phone"}, Order: "lower(t.name)", Filters: []string{"customer_group_id", "is_member"},
	Fields: []crud.Field{
		crud.S("code", "Kode", 30).Uniq(),
		crud.S("name", "Nama", 150).Req(),
		crud.S("phone", "Telepon", 30).Uniq(),
		crud.S("email", "Email", 150).Mail(),
		crud.S("address", "Alamat", 500),
		crud.U("customer_group_id", "Grup pelanggan", "customer_groups"),
		crud.B("is_member", "Member", true),
		crud.B("is_active", "Aktif", true),
		crud.S("source", "Sumber", 10).RO(),
		crud.B("is_retail", "Retail SAP", false).RO(),
	},
	Expand: []crud.Expand{{Field: "customer_group_id", As: "customer_group", Table: "customer_groups"}},
	Validate: func(c *crud.Ctx, m, old crud.Record, _ map[string]any, _ validate.Errors) error {
		if old == nil {
			if m["customer_group_id"] != nil {
				return nil
			}
			var id string
			err := c.Q.QueryRow(c.Ctx, "SELECT id::text FROM customer_groups WHERE company_id=$1 AND is_default AND is_active LIMIT 1", c.A.CompanyID).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			m["customer_group_id"] = id
			return err
		}
		// Pelanggan retail (SAP atau default gerai) tidak boleh menjadi member.
		var isDefault bool
		if err := c.Q.QueryRow(c.Ctx, "SELECT EXISTS(SELECT 1 FROM stores WHERE company_id=$1 AND default_customer_id=$2::uuid)", c.A.CompanyID, old["id"]).Scan(&isDefault); err != nil {
			return err
		}
		if isDefault || old["is_retail"] == true {
			m["is_member"] = false
		}
		return guardSAP(m, old, "code", "name", "phone", "email", "address", "customer_group_id", "is_active")
	},
	CanDelete: func(_ *crud.Ctx, r crud.Record) (string, error) { return noDeleteSAP(r), nil },
}

// nextCode mengambil nomor pelanggan berikutnya, melewati kode yang sudah dipakai (diisi manual).
// Counter ikut transaksi simpan, jadi nomor tidak hilang bila simpan gagal.
func nextCode(c *crud.Ctx, now time.Time) (string, error) {
	tx, ok := c.Q.(pgx.Tx)
	if !ok {
		return "", errors.New("partner: nextCode butuh transaksi")
	}
	for {
		code, err := numbering.Next(c.Ctx, tx, c.A.CompanyID, "customer", now)
		if err != nil {
			return "", err
		}
		var used bool
		if err := tx.QueryRow(c.Ctx, "SELECT EXISTS(SELECT 1 FROM customers WHERE company_id=$1 AND code=$2)", c.A.CompanyID, code).Scan(&used); err != nil || !used {
			return code, err
		}
	}
}

// Mount memasang CRUD grup pelanggan dan pelanggan. loc = zona waktu penomoran.
func Mount(b *crud.Binder, r chi.Router, loc *time.Location) {
	b.Mount(r, &CustomerGroups)
	customers := Customers
	customers.BeforeWrite = func(c *crud.Ctx, m, old crud.Record, _ map[string]any) (map[string]any, error) {
		if old != nil {
			return nil, nil
		}
		if m["code"] == nil {
			code, err := nextCode(c, time.Now().In(loc))
			if err != nil {
				return nil, err
			}
			m["code"] = code
		}
		return map[string]any{"joined_at": time.Now().UTC()}, nil
	}
	b.Mount(r, &customers)
}
