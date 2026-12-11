package sap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
)

// pushTables berurutan mengikuti ketergantungan: produk butuh satuan, grup, dan merek yang sudah ada di SAP.
var pushTables = []string{"units", "product_groups", "brands", "products"}

// pushed: field yang punya padanan di SAP; perubahan field lain tetap hanya di easyPOS.
var pushed = map[string][]string{
	"units": {"name"}, "product_groups": {"name"}, "brands": {"name"},
	"products": {"name", "product_group_id", "brand_id", "barcode", "is_active", "unit_id", "sales_unit_id", "manage_by", "track_stock"},
}

// Mark mengantrekan baris yang dibuat atau diubah di easyPOS bila integrasi aktif.
// Menyimpan ulang baris yang gagal mengantrekannya kembali.
func Mark(c *crud.Ctx, table, id string, merged, old crud.Record) error {
	changed := old == nil || old["sap_push_status"] == "failed"
	for _, f := range pushed[table] {
		changed = changed || fmt.Sprint(old[f]) != fmt.Sprint(merged[f])
	}
	if !changed {
		return nil
	}
	if active, err := Active(c.Ctx, c.Q, c.A.CompanyID); err != nil || !active {
		return err
	}
	op := "update"
	if old == nil {
		op = "create"
	}
	// baris baru yang belum sampai di SAP tetap "create" walau diubah lagi
	_, err := c.Q.Exec(c.Ctx, "UPDATE "+table+` SET sap_push_op=CASE WHEN sap_push_op='create' AND sap_push_status<>'synced' THEN 'create' ELSE $2 END,
sap_push_status='pending', sap_push_error=NULL WHERE id=$1::uuid`, id, op)
	return err
}

// held: baris yang perubahannya belum sampai di SAP tidak boleh ditimpa sinkronisasi.
func (s *session) held(table string, id uuid.UUID) (held bool, err error) {
	if pushed[table] == nil {
		return false, nil
	}
	err = s.Pool.QueryRow(s.ctx, "SELECT coalesce(sap_push_status='pending' OR (sap_push_status='failed' AND sap_push_op='create'), false) FROM "+table+" WHERE id=$1", id).Scan(&held)
	return held, err
}

// refused: SAP menolak isinya (aturan bisnis), jadi mengulang tidak akan berhasil.
type refused string

func (e refused) Error() string { return string(e) }

// waiting: dependensi belum terkirim; dicoba lagi pada putaran berikutnya.
type waiting string

func (e waiting) Error() string { return string(e) }

func isRefusal(err error) bool {
	var r refused
	var he *httpError
	if errors.As(err, &r) {
		return true
	}
	return errors.As(err, &he) && he.status >= 400 && he.status < 500 && he.status != 401 && he.status != 408 && he.status != 429
}

type pending struct {
	table, op, code, name string
	id                    uuid.UUID
	stamp                 *time.Time
}

// Push mengirim semua baris yang menunggu. Gangguan koneksi menyisakan antrean untuk putaran berikutnya.
func (im Importer) Push(ctx context.Context) error {
	rows, err := im.Pool.Query(ctx, `SELECT c.id FROM company_details c WHERE c.sap_enabled AND c.sap_initial_imported_at IS NOT NULL AND EXISTS(
SELECT 1 FROM units WHERE company_id=c.id AND sap_push_status='pending'
UNION ALL SELECT 1 FROM product_groups WHERE company_id=c.id AND sap_push_status='pending'
UNION ALL SELECT 1 FROM brands WHERE company_id=c.id AND sap_push_status='pending'
UNION ALL SELECT 1 FROM products WHERE company_id=c.id AND sap_push_status='pending'
UNION ALL SELECT 1 FROM customers WHERE company_id=c.id AND sap_sync_status='pending' AND source='manual')`)
	if err != nil {
		return err
	}
	companies, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, company := range companies {
		s := &session{Importer: im, ctx: ctx, company: company, watermarks: map[string]string{},
			ids: map[string]map[string]uuid.UUID{}, barcodes: map[string]string{}}
		if err := s.push(); err != nil {
			return err
		}
	}
	return nil
}

func (s *session) push() error {
	cfg, err := LoadConfig(&crud.Ctx{Ctx: s.ctx, Q: s.Pool, A: crud.Actor{CompanyID: s.company}}, s.Key)
	if err != nil {
		return err
	}
	if s.client, err = New(cfg); err != nil {
		return err
	}
	if err := s.client.Login(s.ctx); err != nil {
		return err
	}
	defer func() {
		out, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 10*time.Second)
		defer cancel()
		s.client.Logout(out)
	}()
	for _, table := range append(slices.Clone(pushTables), "customers") {
		query := "SELECT id, sap_push_op, code, name, updated_at FROM " + table + " WHERE company_id=$1 AND sap_push_status='pending' ORDER BY id"
		switch table {
		case "products":
			query = strings.Replace(query, "code", "sku", 1)
		case "customers":
			query = `SELECT id, CASE WHEN sap_synced_at IS NULL THEN 'create' ELSE 'update' END, coalesce(code,''), name, updated_at
FROM customers WHERE company_id=$1 AND sap_sync_status='pending' AND source='manual' ORDER BY id`
		}
		rows, err := s.Pool.Query(s.ctx, query, s.company)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pending, error) {
			p := pending{table: table}
			return p, r.Scan(&p.id, &p.op, &p.code, &p.name, &p.stamp)
		})
		if err != nil {
			return err
		}
		for _, p := range list {
			if err := s.send(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// send mengirim satu baris dan mencatat hasilnya; error yang dikembalikan menghentikan putaran.
func (s *session) send(p pending) error {
	var err error
	switch p.table {
	case "units":
		err = s.sendUnit(p)
	case "product_groups":
		err = s.sendNamed(p, "ItemGroups", "Number", "GroupName")
	case "brands":
		err = s.sendNamed(p, "Manufacturers", "Code", "ManufacturerName")
	case "customers":
		err = s.sendCustomer(p)
	default:
		err = s.sendItem(p)
	}
	var wait waiting
	switch {
	case err == nil:
		// updated_at berbeda = diubah lagi selagi dikirim, tetap menunggu
		return s.setPush(p, "synced", nil, " AND updated_at IS NOT DISTINCT FROM $4", p.stamp)
	case errors.As(err, &wait):
		return s.setPush(p, "pending", wait.Error(), "")
	case isRefusal(err):
		s.Log.Warn("sap kirim: ditolak", "tabel", p.table, "kode", p.code, "alasan", err.Error())
		msg := err.Error()
		if p.op == "update" && p.table != "customers" { // pelanggan tetap menyimpan nilai easyPOS
			if e := s.setPush(p, "failed", msg, ""); e != nil {
				return e
			}
			// ikuti SAP: perubahan yang ditolak dikembalikan ke nilai SAP
			restored, e := s.restore(p)
			if e != nil {
				s.Log.Warn("sap kirim: nilai SAP belum bisa dikembalikan", "tabel", p.table, "kode", p.code, "alasan", e.Error())
			}
			if restored {
				msg = "Ditolak SAP, nilai dikembalikan mengikuti SAP. " + msg
			}
		}
		return s.setPush(p, "failed", msg, "")
	default:
		if e := s.setPush(p, "pending", err.Error(), ""); e != nil {
			return e
		}
		return err
	}
}

func (s *session) setPush(p pending, status string, msg any, cond string, extra ...any) error {
	columns := " SET sap_push_status=$2, sap_push_error=$3 WHERE id=$1"
	if p.table == "customers" {
		columns = " SET sap_sync_status=$2, sap_sync_error=$3 WHERE id=$1"
	}
	_, err := s.Pool.Exec(s.ctx, "UPDATE "+p.table+columns+cond, append([]any{p.id, status, msg}, extra...)...)
	return err
}

func quote(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

func (s *session) first(resource, filter string) (found map[string]any, err error) {
	err = s.client.Each(s.ctx, resource, url.Values{"$filter": {filter}}, func(row map[string]any) error {
		if found == nil {
			found = row
		}
		return nil
	})
	return found, err
}

func (s *session) sendUnit(p pending) error {
	row, err := s.first("UnitOfMeasurements", "Code eq "+quote(p.code))
	switch {
	case err != nil:
		return err
	case row == nil && p.op == "create":
		_, err = s.client.Create(s.ctx, "UnitOfMeasurements", map[string]any{"Code": p.code, "Name": p.name})
		return err
	case row == nil:
		return refused("Satuan tidak ada di SAP.")
	case str(row["Name"]) == p.name:
		return nil
	case p.op == "create":
		return refused("Kode satuan sudah ada di SAP dengan nama lain.")
	}
	return s.client.Update(s.ctx, "UnitOfMeasurements("+url.PathEscape(str(row["AbsEntry"]))+")", map[string]any{"Name": p.name})
}

// sendNamed: grup produk dan merek dinomori SAP, jadi kode easyPOS diganti nomor itu setelah dibuat.
func (s *session) sendNamed(p pending, resource, key, nameField string) error {
	if p.op == "update" {
		if _, err := strconv.Atoi(p.code); err != nil {
			return refused("Data ini tidak ada di SAP.")
		}
		return s.client.Update(s.ctx, resource+"("+p.code+")", map[string]any{nameField: p.name})
	}
	// cari dulu berdasarkan nama agar pengiriman ulang tidak membuat dobel
	row, err := s.first(resource, nameField+" eq "+quote(p.name))
	if err == nil && row == nil {
		row, err = s.client.Create(s.ctx, resource, map[string]any{nameField: p.name})
	}
	if err != nil {
		return err
	}
	code := str(row[key])
	if code == "" {
		return refused("SAP tidak mengembalikan nomor.")
	}
	other, err := s.lookup(p.table, "code", code)
	if err != nil {
		return err
	}
	if other != uuid.Nil && other != p.id {
		return refused("Nama sudah ada di SAP (kode " + code + ").")
	}
	_, err = s.Pool.Exec(s.ctx, "UPDATE "+p.table+" SET code=$2 WHERE id=$1", p.id, code)
	return err
}

func pathKey(v string) string { return url.PathEscape(quote(v)) }

func itemPath(sku string) string { return "Items(" + pathKey(sku) + ")" }

func yes(b bool) string {
	if b {
		return "tYES"
	}
	return "tNO"
}

type localItem struct {
	group, groupStatus, brand, brandStatus, unit, unitStatus, salesUnit, barcode, manage string
	track, active                                                                        bool
}

func (s *session) sendItem(p pending) error {
	var l localItem
	err := s.Pool.QueryRow(s.ctx, `SELECT g.code, coalesce(g.sap_push_status,''), coalesce(b.code,''), coalesce(b.sap_push_status,''),
u.code, coalesce(u.sap_push_status,''), coalesce(su.code,''), coalesce(p.barcode,''), p.manage_by, p.track_stock, p.is_active
FROM products p JOIN product_groups g ON g.id=p.product_group_id JOIN units u ON u.id=p.unit_id
LEFT JOIN brands b ON b.id=p.brand_id LEFT JOIN units su ON su.id=p.sales_unit_id WHERE p.id=$1`, p.id).
		Scan(&l.group, &l.groupStatus, &l.brand, &l.brandStatus, &l.unit, &l.unitStatus, &l.salesUnit, &l.barcode, &l.manage, &l.track, &l.active)
	if err != nil {
		return err
	}
	for what, status := range map[string]string{"grup produk": l.groupStatus, "merek": l.brandStatus, "satuan": l.unitStatus} {
		if status == "pending" || status == "failed" {
			return waiting("Menunggu " + what + " terkirim ke SAP.")
		}
	}
	row, err := s.client.Find(s.ctx, itemPath(p.code), nil)
	if err != nil {
		return err
	}
	if p.op == "create" {
		if row != nil {
			if str(row["ItemName"]) == p.name {
				return nil // pengiriman sebelumnya sudah sampai
			}
			return refused("SKU sudah ada di SAP.")
		}
		body := itemChanges(p, l, map[string]any{})
		body["ItemCode"] = p.code
		_, err = s.client.Create(s.ctx, "Items", body)
		return err
	}
	if row == nil {
		return refused("Produk tidak ada di SAP.")
	}
	body := itemChanges(p, l, row)
	if len(body) == 0 {
		return nil
	}
	return s.client.Update(s.ctx, itemPath(p.code), body)
}

// itemChanges hanya memuat field yang berbeda dari SAP, sehingga field yang dikunci SAP setelah transaksi
// tidak ikut terkirim bila tidak diubah. row kosong = item baru (semua dikirim).
func itemChanges(p pending, l localItem, row map[string]any) map[string]any {
	body := map[string]any{}
	set := func(field string, want any, have string) {
		if fmt.Sprint(want) != have {
			body[field] = want
		}
	}
	set("ItemName", p.name, str(row["ItemName"]))
	if n, err := strconv.Atoi(l.group); err == nil {
		set("ItemsGroupCode", n, str(row["ItemsGroupCode"]))
	}
	if n, err := strconv.Atoi(l.brand); err == nil {
		set("Manufacturer", n, str(row["Manufacturer"]))
	} else if l.brand == "" && num(row["Manufacturer"]).IsPositive() {
		body["Manufacturer"] = -1
	}
	// shortcut: barcode yang dikosongkan tidak dikirim, karena impor juga mengosongkan barcode bentrok
	if l.barcode != "" {
		set("BarCode", l.barcode, str(row["BarCode"]))
	}
	if len(row) == 0 || l.active != isActive(row) {
		body["Valid"], body["Frozen"] = yes(l.active), yes(!l.active)
	}
	set("InventoryItem", yes(l.track), str(row["InventoryItem"]))
	set("ManageBatchNumbers", yes(l.manage == "batch"), str(row["ManageBatchNumbers"]))
	set("ManageSerialNumbers", yes(l.manage == "serial"), str(row["ManageSerialNumbers"]))
	// satuan dasar easyPOS diimpor dari SalesUnit, atau InventoryUOM bila kosong
	unitChanged := l.unit != or(str(row["SalesUnit"]), str(row["InventoryUOM"]))
	if unitChanged {
		body["InventoryUOM"] = l.unit
	}
	if l.salesUnit != "" {
		set("SalesUnit", l.salesUnit, str(row["SalesUnit"]))
	} else if unitChanged {
		body["SalesUnit"] = l.unit
	}
	return body
}

// restore menyalin kembali nilai SAP setelah perubahan ditolak.
func (s *session) restore(p pending) (bool, error) {
	var row map[string]any
	var err error
	switch p.table {
	case "units":
		if row, err = s.first("UnitOfMeasurements", "Code eq "+quote(p.code)); row != nil {
			_, _, err = s.upsert(p.table, "code", p.code, []col{{"name", str(row["Name"])}})
		}
	case "product_groups", "brands":
		resource, field := "ItemGroups", "GroupName"
		if p.table == "brands" {
			resource, field = "Manufacturers", "ManufacturerName"
		}
		if _, e := strconv.Atoi(p.code); e != nil {
			return false, nil
		}
		if row, err = s.client.Find(s.ctx, resource+"("+p.code+")", nil); row != nil {
			_, _, err = s.upsert(p.table, "code", p.code, []col{{"name", str(row[field])}})
		}
	default:
		if row, err = s.client.Find(s.ctx, itemPath(p.code), nil); row != nil {
			for table, code := range map[string]string{"product_groups": str(row["ItemsGroupCode"]), "brands": str(row["Manufacturer"])} {
				id, e := s.lookup(table, "code", code)
				if e != nil {
					return false, e
				}
				s.remember(table, code, id)
			}
			_, err = s.item(row)
		}
	}
	return row != nil && err == nil, err
}
