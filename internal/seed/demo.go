// Package seed: data contoh untuk lingkungan dev.
package seed

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jfebiyanto/easyPOS-Go/internal/catalog"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	sqlcdb "github.com/jfebiyanto/easyPOS-Go/internal/db"
	"github.com/jfebiyanto/easyPOS-Go/internal/identity"
	"github.com/jfebiyanto/easyPOS-Go/internal/numbering"
	"github.com/jfebiyanto/easyPOS-Go/internal/org"
	"github.com/jfebiyanto/easyPOS-Go/internal/partner"
	"github.com/jfebiyanto/easyPOS-Go/internal/payment"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/database"
	"github.com/jfebiyanto/easyPOS-Go/internal/promotion"
)

const companyName = "PT Demo easyPOS"

type m = map[string]any

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: true} }

type seeder struct {
	c   *crud.Ctx
	out io.Writer
	err error // error pertama; langkah berikutnya dilewati
}

// ensure membuat baris lewat mesin CRUD (validasi + audit) bila belum ada menurut kolom kunci.
func (s *seeder) ensure(res *crud.Resource, col, key string, in m) string {
	id, _ := s.find(res.Table, col, key)
	if id != "" || s.err != nil {
		return id
	}
	in[col] = key
	id, err := s.c.E.Save(s.c, res, in, nil)
	if err != nil {
		var ae *crud.APIError
		if errors.As(err, &ae) {
			err = fmt.Errorf("%s %v", ae.Msg, ae.Errs)
		}
		s.err = fmt.Errorf("%s %s: %w", res.Noun, key, err)
	}
	return id
}

func (s *seeder) find(table, col, key string) (string, bool) {
	if s.err != nil {
		return "", false
	}
	var id string
	err := s.c.Q.QueryRow(s.c.Ctx, fmt.Sprintf(`SELECT id::text FROM %s WHERE company_id=$1 AND "%s"=$2`, table, col), s.c.A.CompanyID, key).Scan(&id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.err = err
	}
	return id, id != ""
}

func (s *seeder) exec(sql string, args ...any) {
	if s.err == nil {
		_, s.err = s.c.Q.Exec(s.c.Ctx, sql, args...)
	}
}

// user mencetak password acak hanya saat akun dibuat; tidak disimpan di tempat lain.
func (s *seeder) user(username, name, role string, store any) {
	if _, ok := s.find("users", "username", username); ok || s.err != nil {
		return
	}
	pw := rand.Text()[:14] + "a1" // a1 menjamin ada huruf dan angka
	s.ensure(&org.Users, "username", username, m{"name": name, "role": role, "store_id": store, "password": pw})
	if s.err == nil {
		fmt.Fprintf(s.out, "user %-8s password %s\n", username, pw)
	}
}

// company mengembalikan id perusahaan demo, membuatnya hanya pada database kosong.
func company(ctx context.Context, pool *pgxpool.Pool) (id uuid.UUID, err error) {
	err = database.InTx(ctx, pool, func(tx pgx.Tx) error {
		var total int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM company_details").Scan(&total); err != nil {
			return err
		}
		if total > 0 {
			err := tx.QueryRow(ctx, "SELECT id FROM company_details WHERE name=$1", companyName).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				return errors.New("database sudah berisi perusahaan lain; seed-demo hanya untuk database kosong atau data demo")
			}
			return err
		}
		if id, err = uuid.NewV7(); err != nil {
			return err
		}
		now := time.Now().UTC()
		q := sqlcdb.New(tx)
		if err := q.InsertCompany(ctx, sqlcdb.InsertCompanyParams{ID: id, Name: companyName, CreatedAt: nullTime(now)}); err != nil {
			return err
		}
		return numbering.EnsureAll(ctx, tx, id, now)
	})
	return id, err
}

// Demo mengisi data contoh. Aman dijalankan ulang: baris yang sudah ada dibiarkan.
func Demo(ctx context.Context, pool *pgxpool.Pool, out io.Writer) error {
	cid, err := company(ctx, pool)
	if err != nil {
		return err
	}
	s := &seeder{out: out, c: &crud.Ctx{Ctx: ctx, Q: pool, E: crud.NewEngine(pool), A: crud.Actor{CompanyID: cid, Name: "seed-demo", Role: identity.RoleOwner}}}

	ppn := s.ensure(&org.TaxGroups, "code", "PPN11", m{"name": "PPN 11%", "rate": "11"})
	idr := s.ensure(&org.Currencies, "code", "IDR", m{"symbol": "Rp", "decimal_places": "0"})
	for _, v := range []int{100, 200, 500, 1000, 2000, 5000, 10000, 20000, 50000, 75000, 100000} {
		id, _ := uuid.NewV7()
		s.exec(`INSERT INTO currency_denominations (id, currency_id, value, is_active, created_at, updated_at)
SELECT $1,$2::uuid,$3::int,true,$4,$4 WHERE NOT EXISTS (SELECT 1 FROM currency_denominations WHERE currency_id=$2::uuid AND value=$3::int)`, id, idr, v, time.Now().UTC())
	}
	s.setupCompany(ppn)

	pcs := s.ensure(&catalog.Units, "code", "PCS", m{"name": "Pcs"})
	dus := s.ensure(&catalog.Units, "code", "DUS", m{"name": "Dus"})
	s.ensure(&catalog.Units, "code", "PAK", m{"name": "Pak"})
	uomGroup := s.ensure(&catalog.UomGroups, "code", "DUS-PCS", m{"name": "Dus - Pcs", "base_unit_id": pcs,
		"lines": []any{m{"unit_id": dus, "alt_qty": "1", "base_qty": "12"}}})

	groups := []string{
		s.ensure(&catalog.ProductGroups, "code", "MNM", m{"name": "Minuman"}),
		s.ensure(&catalog.ProductGroups, "code", "MKN", m{"name": "Makanan"}),
		s.ensure(&catalog.ProductGroups, "code", "RMT", m{"name": "Rumah Tangga"}),
	}
	brands := []string{
		s.ensure(&catalog.Brands, "code", "DEMO-A", m{"name": "Merek Demo A"}),
		s.ensure(&catalog.Brands, "code", "DEMO-B", m{"name": "Merek Demo B"}),
		s.ensure(&catalog.Brands, "code", "DEMO-C", m{"name": "Merek Demo C"}),
	}

	list := s.ensure(&catalog.PriceLists, "code", "UMUM", m{"name": "Harga Umum", "is_default": true})
	var products []string
	for i := 1; i <= 20; i++ {
		sku := fmt.Sprintf("DEMO-%03d", i)
		price := 2000 + i*500
		in := m{"name": fmt.Sprintf("Produk Demo %02d", i), "product_group_id": groups[i%3], "brand_id": brands[i%3],
			"unit_id": pcs, "barcode": fmt.Sprintf("200000000%03d", i), "base_price": strconv.Itoa(price)}
		switch {
		case i <= 5:
			in["uom_group_id"] = uomGroup
			in["barcodes"] = []any{m{"code": fmt.Sprintf("200100000%03d", i), "unit_id": dus}}
		case i <= 7:
			in["manage_by"] = "batch"
		case i == 8:
			in["manage_by"] = "serial"
		}
		id := s.ensure(&catalog.Products, "sku", sku, in)
		products = append(products, id)
		if i <= 5 { // harga Dus sedikit lebih murah daripada 12 x satuan
			itemID, _ := uuid.NewV7()
			s.exec(`INSERT INTO price_list_items (id, price_list_id, product_id, unit_id, min_qty, price, created_at, updated_at)
VALUES ($1,$2::uuid,$3::uuid,$4::uuid,1,$5::int,$6,$6) ON CONFLICT DO NOTHING`, itemID, list, id, dus, price*11, time.Now().UTC())
		}
	}

	s.ensure(&promotion.Promotions, "code", "DEMO-KHUSUS", m{"name": "Harga khusus Produk Demo 09", "type": "special_price", "product_id": products[8], "value": "5000"})
	s.ensure(&promotion.Promotions, "code", "DEMO-BELI2", m{"name": "Beli 2 gratis 1 Produk Demo 10", "type": "buy_x_get_y", "product_id": products[9], "buy_qty": "2", "get_qty": "1"})

	custGroup := s.ensure(&partner.CustomerGroups, "code", "UMUM", m{"name": "Umum", "is_default": true})
	retail := s.ensure(&partner.Customers, "code", "DEMO-UMUM", m{"name": "Pelanggan Umum", "customer_group_id": custGroup, "is_member": false})
	for i := 1; i <= 4; i++ {
		s.ensure(&partner.Customers, "code", fmt.Sprintf("DEMO-C%d", i), m{"name": fmt.Sprintf("Pelanggan Demo %d", i), "customer_group_id": custGroup})
	}

	var stores []any
	for i, code := range []string{"DM1", "DM2"} {
		wh := s.ensure(&org.Warehouses, "code", "GD-"+code, m{"name": fmt.Sprintf("Gudang Demo %d", i+1)})
		stores = append(stores, s.ensure(&org.Stores, "code", code, m{"name": fmt.Sprintf("Gerai Demo %d", i+1), "pic_name": "PIC Demo",
			"currency": "IDR", "ppn_enabled": true, "warehouse_id": wh, "sales_price_list_id": list, "default_customer_id": retail}))
	}

	s.user("owner", "Owner Demo", identity.RoleOwner, nil)
	s.user("manager", "Manager Demo", identity.RoleStoreManager, stores[0])
	s.user("kasir", "Kasir Demo", identity.RoleCashier, stores[0])

	s.ensure(&payment.PaymentTypes, "code", "CASH", m{"description": "Tunai", "order_number": "1", "store_ids": stores})
	// QRIS dibuat nonaktif: tipe QR baru boleh aktif setelah gambar QR asli diunggah.
	s.ensure(&payment.PaymentTypes, "code", "QRIS", m{"description": "QRIS manual", "order_number": "2", "is_qr_payment": true, "is_active": false, "store_ids": stores})
	s.ensure(&payment.PaymentTypes, "code", "EDC", m{"description": "Kartu lewat mesin EDC", "order_number": "3", "store_ids": stores})

	if s.err == nil {
		fmt.Fprintln(out, "OK: data demo siap")
	}
	return s.err
}

// setupCompany hanya mengisi profil yang belum diatur, agar ubahan pengguna tidak tertimpa.
func (s *seeder) setupCompany(taxGroup string) {
	if s.err != nil {
		return
	}
	old, err := s.c.E.Load(s.c, &org.Company, "")
	if err == nil && old["tax_group_id"] == nil {
		_, err = s.c.E.Save(s.c, &org.Company, m{"base_currency_code": "IDR", "timezone": "Asia/Jakarta",
			"ppn_enabled": true, "ppn_inclusive": true, "tax_group_id": taxGroup}, old)
	}
	s.err = err
}
