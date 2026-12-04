package sap

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Pemetaan field mengikuti app/Support/Sap/SapImportService.php.

func str(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	}
	return ""
}

func cut(v any, max int) string {
	if r := []rune(str(v)); len(r) > max {
		return strings.TrimSpace(string(r[:max]))
	}
	return str(v)
}

func opt(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func num(v any) decimal.Decimal {
	d, _ := decimal.NewFromString(str(v))
	return d
}

func day(v any) string {
	s := str(v)
	if len(s) < 10 {
		return ""
	}
	if _, err := time.Parse(time.DateOnly, s[:10]); err != nil {
		return ""
	}
	return s[:10]
}

func list(v any) (out []map[string]any) {
	items, _ := v.([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func isActive(row map[string]any) bool {
	return str(row["Valid"]) != "tNO" && str(row["Frozen"]) != "tYES"
}

func sel(fields string) url.Values { return url.Values{"$select": {fields}} }

type col struct {
	name string
	val  any
}

// code mengambil kode SAP baris; kosong berarti baris dilewati dengan catatan.
func (s *session) code(v any, max int) (string, error) {
	c := cut(v, max)
	if c == "" {
		return "", rowError("kode kosong")
	}
	s.currentRow = c
	return c, nil
}

func (s *session) lookup(table, key, code string) (id uuid.UUID, err error) {
	err = s.Pool.QueryRow(s.ctx, fmt.Sprintf("SELECT id FROM %s WHERE company_id=$1 AND %s=$2", table, key), s.company, code).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// insert menambah baris; kode yang sudah ada dibiarkan (id-nya dikembalikan, outcome skipped).
func (s *session) insert(table, key, code string, cols []col) (uuid.UUID, string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return id, "", err
	}
	names, marks := []string{"id", "company_id", key, "created_at", "updated_at"}, []string{"$1", "$2", "$3", "$4", "$4"}
	args := []any{id, s.company, code, time.Now().UTC()}
	for _, c := range cols {
		args = append(args, c.val)
		names, marks = append(names, c.name), append(marks, "$"+strconv.Itoa(len(args)))
	}
	tag, err := s.Pool.Exec(s.ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (company_id, %s) DO NOTHING",
		table, strings.Join(names, ","), strings.Join(marks, ","), key), args...)
	if err != nil {
		return uuid.Nil, "", err
	}
	if tag.RowsAffected() == 1 {
		return id, created, nil
	}
	id, err = s.lookup(table, key, code)
	return id, skipped, err
}

// upsert mencocokkan kode lalu memperbarui; baris yang sama tidak ditulis.
func (s *session) upsert(table, key, code string, cols []col) (uuid.UUID, string, error) {
	id, err := s.lookup(table, key, code)
	if err != nil || id == uuid.Nil {
		if err != nil {
			return id, "", err
		}
		return s.insert(table, key, code, cols)
	}
	if held, err := s.held(table, id); err != nil || held {
		return id, skipped, err
	}
	args := []any{id, time.Now().UTC()}
	var sets, olds, news []string
	for _, c := range cols {
		args = append(args, c.val)
		sets = append(sets, fmt.Sprintf("%s=$%d", c.name, len(args)))
	}
	// pembanding memakai parameter terpisah agar tipe tiap parameter tidak ambigu
	for _, c := range cols {
		args = append(args, c.val)
		olds, news = append(olds, c.name), append(news, "$"+strconv.Itoa(len(args)))
	}
	diff := make([]string, len(olds))
	for i := range olds {
		diff[i] = olds[i] + " IS DISTINCT FROM " + news[i]
	}
	tag, err := s.Pool.Exec(s.ctx, fmt.Sprintf("UPDATE %s SET %s, updated_at=$2 WHERE id=$1 AND (%s)",
		table, strings.Join(sets, ","), strings.Join(diff, " OR ")), args...)
	if err != nil {
		return id, "", err
	}
	if tag.RowsAffected() == 0 {
		return id, unchanged, nil
	}
	return id, updated, nil
}

// store: impor awal hanya menambah, sinkronisasi berikutnya mencocokkan.
func (s *session) store(table, key, code string, cols ...col) (string, error) {
	write := s.upsert
	if s.initial {
		write = s.insert
	}
	id, outcome, err := write(table, key, code, cols)
	if err == nil {
		s.remember(table, code, id)
	}
	return outcome, err
}

func (s *session) remember(table, code string, id uuid.UUID) {
	if s.ids[table] == nil {
		s.ids[table] = map[string]uuid.UUID{}
	}
	s.ids[table][code] = id
}

// ensure mengembalikan id baris pendukung (satuan, grup cadangan), membuatnya bila belum ada.
func (s *session) ensure(table, code, name string) (uuid.UUID, error) {
	if id := s.ids[table][code]; id != uuid.Nil {
		return id, nil
	}
	id, _, err := s.insert(table, "code", code, []col{{"name", name}})
	if err == nil {
		s.remember(table, code, id)
	}
	return id, err
}

func (s *session) steps() []step {
	partner := "CardCode,CardName,GroupCode,Phone1,Cellular,EmailAddress,Address,Valid,Frozen,U_SOL_RETAIL,UpdateDate,UpdateTime"
	if s.unlinked {
		partner += ",U_SOL_TRKY"
	}
	return []step{
		{"tax_group", "VatGroups", nil, s.taxGroup, ""},
		// Service Layer menolak UDF pada $select untuk Warehouses dan PriceLists, jadi baris penuh.
		{"warehouse", "Warehouses", nil, s.warehouse, ""},
		{"credit_card", "CreditCards", sel("CreditCardCode,CreditCardName,GLAccount"), s.creditCard, ""},
		{"item_category", "ItemGroups", sel("Number,GroupName"), s.named("product_groups", "Number", "GroupName", 30), ""},
		{"manufacturer", "Manufacturers", sel("Code,ManufacturerName"), s.named("brands", "Code", "ManufacturerName", 30), ""},
		{"unit", "UnitOfMeasurements", sel("Code,Name"), s.named("units", "Code", "Name", 20), ""},
		{"customer_group", "BusinessPartnerGroups", url.Values{"$select": {"Code,Name"}, "$filter": {"Type eq 'bbpgt_CustomerGroup'"}},
			s.named("customer_groups", "Code", "Name", 30, col{"source", "sap"}), ""},
		{"customer", "BusinessPartners", s.onlyChanged("business_partners", url.Values{"$select": {partner},
			"$filter": {"CardType eq 'cCustomer'"}}), s.customer, ""},
		{"item_master", "Items", s.onlyChanged("items", sel("ItemCode,ItemName,ItemsGroupCode,Manufacturer,InventoryUOM,SalesUnit,BarCode,Valid,Frozen,InventoryItem,ManageBatchNumbers,ManageSerialNumbers,UpdateDate,UpdateTime")), s.item, ""},
		{"price_list", "PriceLists", nil, s.priceList, ""},
		{"price_list_detail", "Items", s.onlyChanged("items", sel("ItemCode,ItemPrices")), s.prices, ""},
		// tanpa penanda waktu perubahan: diambil utuh setiap sinkronisasi
		{"period_volume", "SpecialPrices", nil, s.periodVolume, "PV|"},
		{"discount_group", "EnhancedDiscountGroups", nil, s.discountGroup, "DG|"},
	}
}

func (s *session) named(table, codeField, nameField string, max int, extra ...col) func(map[string]any) (string, error) {
	return func(row map[string]any) (string, error) {
		code, err := s.code(row[codeField], max)
		if err != nil {
			return "", err
		}
		return s.store(table, "code", code, append([]col{{"name", or(cut(row[nameField], 255), code)}}, extra...)...)
	}
}

// taxGroup selalu mencocokkan kode: Tax Group manual berkode sama diambil alih SAP.
func (s *session) taxGroup(row map[string]any) (string, error) {
	if str(row["Category"]) != "bovcOutputTax" || str(row["Inactive"]) == "tYES" {
		return "", nil
	}
	code, err := s.code(row["Code"], 30)
	if err != nil {
		return "", err
	}
	rate, from := decimal.Zero, ""
	found := false
	for _, line := range list(row["VatGroups_Lines"]) {
		if f := day(line["Effectivefrom"]); f <= s.today && (!found || f >= from) {
			rate, from, found = num(line["Rate"]), f, true
		}
	}
	id, outcome, err := s.upsert("tax_groups", "code", code, []col{{"name", or(cut(row["Name"], 255), code)}, {"rate", rate},
		{"effective_from", opt(from)}, {"source", "sap"}, {"is_active", true}})
	if err != nil {
		return "", err
	}
	_, err = s.Pool.Exec(s.ctx, "UPDATE company_details SET ppn_rate=$2 WHERE tax_group_id=$1", id, rate)
	return outcome, err
}

func (s *session) warehouse(row map[string]any) (string, error) {
	code, err := s.code(row["WarehouseCode"], 30)
	if err != nil {
		return "", err
	}
	transit := str(row["U_SOL_ITWH"]) == "Y"
	return s.store("warehouses", "code", code,
		col{"name", or(cut(row["WarehouseName"], 255), code)},
		col{"profit_center", opt(cut(row["U_SOL_PRFC"], 50))},
		col{"cash_account", opt(cut(row["U_SOL_CASH_ACC"], 25))},
		col{"qris_account", opt(cut(row["U_SOL_QRIS_ACC"], 25))},
		col{"edc_account", opt(cut(row["U_SOL_EDC_ACC"], 25))},
		col{"transit_warehouse_code", opt(cut(row["U_SOL_WHTR"], 30))},
		col{"is_transit", transit},
		col{"is_retail", !transit && str(row["U_SOL_RETAIL"]) == "Y"},
		col{"is_active", str(row["Inactive"]) != "tYES"})
}

func (s *session) creditCard(row map[string]any) (string, error) {
	code, err := s.code(row["CreditCardCode"], 20)
	if err != nil {
		return "", err
	}
	return s.store("credit_cards", "code", code, col{"name", or(cut(row["CreditCardName"], 255), code)}, col{"gl_account", opt(cut(row["GLAccount"], 25))})
}

// watermark mencatat perubahan terbaru menurut jam SAP.
func (s *session) watermark(object string, row map[string]any) {
	d := day(row["UpdateDate"])
	if d == "" {
		return
	}
	t := str(row["UpdateTime"])
	if len(t) == 5 {
		t += ":00"
	}
	if _, err := time.Parse(time.TimeOnly, t); err != nil {
		t = "00:00:00"
	}
	if stamp := d + " " + t; stamp > s.watermarks[object] {
		s.watermarks[object] = stamp
	}
}

// free memastikan nilai unik (telepon, barcode) belum dipakai kode lain.
func (s *session) free(seen map[string]string, value, owner, takenSQL string) (bool, error) {
	if value == "" {
		return false, nil
	}
	taken := seen[value] != "" && seen[value] != owner
	if !taken {
		if err := s.Pool.QueryRow(s.ctx, takenSQL, s.company, value, owner).Scan(&taken); err != nil {
			return false, err
		}
	}
	if !taken {
		seen[value] = owner
	}
	return !taken, nil
}

func (s *session) customer(row map[string]any) (string, error) {
	s.watermark("business_partners", row)
	code, err := s.code(row["CardCode"], 30)
	if err != nil {
		return "", err
	}
	if !s.initial {
		// pelanggan yang dibuat di easyPOS tetap dikelola dari easyPOS
		var manual bool
		// U_SOL_TRKY: BP buatan easyPOS yang CardCode-nya belum sempat tersimpan
		if err := s.Pool.QueryRow(s.ctx, "SELECT EXISTS(SELECT 1 FROM customers WHERE company_id=$1 AND source='manual' AND (code=$2 OR id::text=$3))",
			s.company, code, str(row["U_SOL_TRKY"])).Scan(&manual); err != nil || manual {
			return skipped, err
		}
	}
	retail := str(row["U_SOL_RETAIL"]) == "Y"
	cols := []col{{"source", "sap"}, {"name", or(cut(row["CardName"], 255), code)}, {"email", opt(cut(row["EmailAddress"], 150))},
		{"address", opt(str(row["Address"]))}, {"is_active", isActive(row)}, {"is_retail", retail}}
	if retail {
		cols = append(cols, col{"is_member", false})
	}
	if g := s.ids["customer_groups"][str(row["GroupCode"])]; g != uuid.Nil {
		cols = append(cols, col{"customer_group_id", g})
	}
	phone := or(cut(row["Cellular"], 30), cut(row["Phone1"], 30))
	ok, err := s.free(s.phones, phone, code, "SELECT EXISTS(SELECT 1 FROM customers WHERE company_id=$1 AND phone=$2 AND code IS DISTINCT FROM $3)")
	if err != nil {
		return "", err
	}
	if ok {
		cols = append(cols, col{"phone", phone})
	} else if phone != "" {
		s.note("telepon sudah dipakai pelanggan lain")
	}
	return s.store("customers", "code", code, cols...)
}

func (s *session) item(row map[string]any) (string, error) {
	s.watermark("items", row)
	sku, err := s.code(row["ItemCode"], 40)
	if err != nil {
		return "", err
	}
	group := s.ids["product_groups"][str(row["ItemsGroupCode"])]
	if group == uuid.Nil {
		if group, err = s.ensure("product_groups", "SAP-DEFAULT", "Tanpa Kategori (SAP)"); err != nil {
			return "", err
		}
	}
	unitCode := or(or(cut(row["SalesUnit"], 20), cut(row["InventoryUOM"], 20)), "PCS")
	unit, err := s.ensure("units", unitCode, unitCode)
	if err != nil {
		return "", err
	}
	var brand any
	if id := s.ids["brands"][str(row["Manufacturer"])]; id != uuid.Nil && num(row["Manufacturer"]).IsPositive() {
		brand = id
	}
	manage := "none"
	if str(row["ManageBatchNumbers"]) == "tYES" {
		manage = "batch"
	} else if str(row["ManageSerialNumbers"]) == "tYES" {
		manage = "serial"
	}
	cols := []col{{"product_group_id", group}, {"unit_id", unit}, {"brand_id", brand}, {"name", or(cut(row["ItemName"], 255), sku)},
		{"track_stock", str(row["InventoryItem"]) != "tNO"}, {"is_active", isActive(row)}}
	// manage_by dikunci begitu produk punya batch, serial, atau stok
	var used bool
	if !s.initial {
		if err := s.Pool.QueryRow(s.ctx, `SELECT EXISTS(SELECT 1 FROM products p WHERE p.company_id=$1 AND p.sku=$2 AND (
EXISTS(SELECT 1 FROM product_batches x WHERE x.product_id=p.id) OR EXISTS(SELECT 1 FROM product_serials x WHERE x.product_id=p.id)
OR EXISTS(SELECT 1 FROM warehouse_stocks x WHERE x.product_id=p.id) OR EXISTS(SELECT 1 FROM stock_ledger x WHERE x.product_id=p.id)))`, s.company, sku).Scan(&used); err != nil {
			return "", err
		}
	}
	if !used {
		cols = append(cols, col{"manage_by", manage})
	}
	barcode := cut(row["BarCode"], 60)
	ok, err := s.free(s.barcodes, barcode, sku, `SELECT EXISTS(SELECT 1 FROM products WHERE company_id=$1 AND barcode=$2 AND sku<>$3)
OR EXISTS(SELECT 1 FROM product_barcodes b JOIN products p ON p.id=b.product_id WHERE b.company_id=$1 AND b.code=$2 AND p.sku<>$3)`)
	if err != nil {
		return "", err
	}
	if ok {
		cols = append(cols, col{"barcode", barcode})
	} else if barcode != "" {
		s.note("barcode sudah dipakai produk lain")
	}
	return s.store("products", "sku", sku, cols...)
}

func (s *session) priceList(row map[string]any) (string, error) {
	if str(row["U_SOL_RETAIL"]) != "Y" {
		return "", nil
	}
	code, err := s.code(row["PriceListNo"], 30)
	if err != nil {
		return "", err
	}
	outcome, err := s.store("price_lists", "code", code, col{"name", or(cut(row["PriceListName"], 255), code)}, col{"is_active", str(row["Active"]) != "tNO"})
	if err == nil {
		s.retailLists[code] = s.ids["price_lists"][code]
	}
	return outcome, err
}

// prices mengisi harga price list retail; harga dasar = price list retail bernomor terkecil.
func (s *session) prices(row map[string]any) (string, error) {
	sku, err := s.code(row["ItemCode"], 40)
	if err != nil {
		return "", err
	}
	product := s.ids["products"][sku]
	if product == uuid.Nil {
		if product, err = s.lookup("products", "sku", sku); err != nil {
			return "", err
		}
	}
	if product == uuid.Nil {
		return "", rowError("produk belum terimpor")
	}
	type price struct {
		no    int
		list  uuid.UUID
		value decimal.Decimal
	}
	var found []price
	for _, p := range list(row["ItemPrices"]) {
		no := str(p["PriceList"])
		n, err := strconv.Atoi(no)
		if id := s.retailLists[no]; err == nil && id != uuid.Nil && num(p["Price"]).IsPositive() {
			found = append(found, price{n, id, num(p["Price"]).Round(2)}) // presisi kolom, agar delta tidak menulis ulang
		}
	}
	if len(found) == 0 {
		return unchanged, nil
	}
	slices.SortFunc(found, func(a, b price) int { return a.no - b.no })
	outcome := unchanged
	for _, p := range found {
		id, err := uuid.NewV7()
		if err != nil {
			return "", err
		}
		// impor awal hanya menambah; delta memperbarui harga yang berbeda
		conflict := "ON CONFLICT DO NOTHING"
		if !s.initial {
			conflict = `ON CONFLICT (price_list_id, product_id, (COALESCE(unit_id, '00000000-0000-0000-0000-000000000000'::uuid)), min_qty)
DO UPDATE SET price=excluded.price, updated_at=excluded.updated_at WHERE price_list_items.price IS DISTINCT FROM excluded.price`
		}
		var inserted bool
		err = s.Pool.QueryRow(s.ctx, `INSERT INTO price_list_items (id, price_list_id, product_id, price, min_qty, created_at, updated_at)
VALUES ($1,$2,$3,$4,1,$5,$5) `+conflict+` RETURNING xmax=0`, id, p.list, product, p.value, time.Now().UTC()).Scan(&inserted)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return "", err
		case inserted:
			outcome = created
		case outcome == unchanged:
			outcome = updated
		}
	}
	tag, err := s.Pool.Exec(s.ctx, "UPDATE products SET base_price=$2, updated_at=$3 WHERE id=$1 AND base_price IS DISTINCT FROM $4",
		product, found[0].value, time.Now().UTC(), found[0].value)
	if err == nil && outcome == unchanged && tag.RowsAffected() == 1 {
		outcome = updated
	}
	return outcome, err
}
