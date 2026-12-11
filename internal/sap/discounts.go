package sap

import (
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// Diskon SAP menjadi promosi source=sap (hanya-baca), dicocokkan lewat sap_ref.

const customerAll = "all"

type promo struct {
	ref, code, name, typ    string
	value                   decimal.Decimal
	product, brand, group   any
	scope                   string
	customerRef, priceList  any
	tiers, groupKey, relate any
	from, until             any
	active                  bool
}

type tier struct {
	MinQty json.Number `json:"min_qty"`
	Price  json.Number `json:"price"`
}

func newPromo(prefix, ref string) promo {
	sum := sha1.Sum([]byte(ref))
	return promo{ref: ref, code: fmt.Sprintf("%s-%x", prefix, sum[:6])}
}

// sapDate: tanggal SAP menjadi awal atau akhir hari (tanpa mikrodetik) di zona company, disimpan UTC; kosong = tanpa batas.
func (s *session) sapDate(v any, endOfDay bool) any {
	d, err := time.ParseInLocation(time.DateOnly, day(v), s.loc)
	if err != nil {
		return nil
	}
	if endOfDay {
		d = time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, s.loc)
	}
	return d.UTC()
}

// storePromo: impor awal hanya menambah; sinkronisasi menulis hanya bila ada yang berbeda.
func (s *session) storePromo(p promo) (string, error) {
	s.seenRefs = append(s.seenRefs, p.ref)
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	conflict := "ON CONFLICT DO NOTHING"
	if !s.initial {
		const cols = "name,type,value,product_id,brand_id,product_group_id,customer_scope,customer_ref,price_list_code,tiers,group_key,group_relation,starts_at,ends_at,is_active"
		old := "p." + strings.ReplaceAll(cols, ",", ",p.")
		next := "excluded." + strings.ReplaceAll(cols, ",", ",excluded.")
		conflict = fmt.Sprintf("ON CONFLICT (company_id, sap_ref) DO UPDATE SET (%s,updated_at)=ROW(%s,excluded.updated_at) WHERE ROW(%s) IS DISTINCT FROM ROW(%s)",
			cols, next, strings.Replace(old, "p.tiers", "p.tiers::text", 1), strings.Replace(next, "excluded.tiers", "excluded.tiers::text", 1))
	}
	var inserted bool
	err = s.Pool.QueryRow(s.ctx, `INSERT INTO promotions AS p (id,company_id,sap_ref,code,source,name,type,value,min_qty,product_id,brand_id,product_group_id,
customer_scope,customer_ref,price_list_code,tiers,group_key,group_relation,starts_at,ends_at,is_active,created_at,updated_at)
VALUES ($1,$2,$3,$4,'sap',$5,$6,$7,1,$8,$9,$10,$11,$12,$13,$14::json,$15,$16,$17,$18,$19,$20,$20) `+conflict+` RETURNING xmax=0`,
		id, s.company, p.ref, p.code, cut(p.name, 255), p.typ, p.value.Round(2), p.product, p.brand, p.group,
		p.scope, p.customerRef, p.priceList, p.tiers, p.groupKey, p.relate, p.from, p.until, p.active, time.Now().UTC()).Scan(&inserted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return unchanged, nil
	case err != nil:
		return "", err
	case inserted:
		return created, nil
	}
	return updated, nil
}

func (s *session) deactivateMissing(prefix string) (int64, error) {
	tag, err := s.Pool.Exec(s.ctx, `UPDATE promotions SET is_active=false, updated_at=$4
WHERE company_id=$1 AND source='sap' AND starts_with(sap_ref, $2) AND sap_ref <> ALL($3) AND is_active`, s.company, prefix, s.seenRefs, time.Now().UTC())
	return tag.RowsAffected(), err
}

// merge: satu baris SAP bisa menghasilkan beberapa promosi.
func merge(a, b string) string {
	rank := map[string]int{unchanged: 1, updated: 2, created: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// periodVolume: SpecialPrices menjadi satu promosi volume_price per area data; tingkat mulai dari harga area (qty 1).
// Hanya BP *1 (semua) dan BP tertentu; *2 dst. dilewati.
func (s *session) periodVolume(row map[string]any) (string, error) {
	sku, err := s.code(row["ItemCode"], 40)
	if err != nil {
		return "", err
	}
	product, err := s.lookup("products", "sku", sku)
	if err != nil {
		return "", err
	}
	if product == uuid.Nil {
		return "", rowError("produk tidak ada")
	}
	outcome := ""
	for _, area := range list(row["SpecialPriceDataAreas"]) {
		bp := or(cut(area["BPCode"], 50), cut(row["CardCode"], 50))
		if bp == "" || strings.HasPrefix(bp, "*") && bp != "*1" {
			continue
		}
		priceList := or(str(area["PriceListNo"]), str(row["PriceListNum"]))
		type step struct{ qty, price decimal.Decimal }
		steps := []step{{decimal.NewFromInt(1), num(area["SpecialPrice"])}}
		for _, q := range list(area["SpecialPriceQuantityAreas"]) {
			if qty := num(q["Quantity"]); qty.IsPositive() {
				steps = append(steps, step{qty, num(q["SpecialPrice"])})
			}
		}
		slices.SortStableFunc(steps, func(a, b step) int { return a.qty.Cmp(b.qty) })
		tiers := make([]tier, len(steps))
		for i, t := range steps {
			tiers[i] = tier{json.Number(t.qty.String()), json.Number(t.price.Round(2).String())}
		}
		raw, err := json.Marshal(tiers)
		if err != nil {
			return "", err
		}
		p := newPromo("PV", "PV|"+sku+"|"+bp+"|"+priceList+"|"+or(str(area["RowNumber"]), "0"))
		p.name, p.typ, p.product, p.tiers = "Period & Volume "+sku, "volume_price", product, string(raw)
		p.scope, p.priceList = customerAll, opt(priceList)
		if bp != "*1" {
			p.scope, p.customerRef = "customer", bp
		}
		p.from, p.until = s.sapDate(area["DateFrom"], false), s.sapDate(area["Dateto"], true)
		p.active = str(row["Valid"]) != "tNO"
		result, err := s.storePromo(p)
		if err != nil {
			return "", err
		}
		outcome = merge(outcome, result)
	}
	return outcome, nil
}

var relations = map[string]string{"dgrLowestDiscount": "lowest", "dgrHighestDiscount": "highest", "dgrAverageDiscount": "average",
	"dgrDiscountTotals": "total", "dgrMultipliedDiscount": "multiplied"}

// discountGroup: EnhancedDiscountGroups menjadi satu promosi discount_percent per baris Fixed;
// baris Variable dan properti item belum didukung.
func (s *session) discountGroup(row map[string]any) (string, error) {
	entry, err := s.code(row["AbsEntry"], 20)
	if err != nil {
		return "", err
	}
	scope, ref := "", cut(row["ObjectCode"], 50)
	switch str(row["Type"]) {
	case "dgt_AllBPs":
		scope, ref = customerAll, ""
	case "dgt_CustomerGroup":
		scope = "customer_group"
	case "dgt_SpecificBP":
		scope = "customer"
	}
	if scope == "" || scope != customerAll && ref == "" {
		return "", nil
	}
	outcome := ""
	for i, line := range list(row["DiscountGroupLineCollection"]) {
		percent := num(line["Discount"]).Round(2)
		if str(line["DiscountType"]) != "dgdt_Fixed" || !percent.IsPositive() {
			continue
		}
		p := newPromo("DG", fmt.Sprintf("DG|%s|%d", entry, i))
		label, ok, err := s.discountTarget(&p, str(line["ObjectType"]), cut(line["ObjectCode"], 50))
		if err != nil {
			return "", err
		}
		if !ok {
			s.note(fmt.Sprintf("baris %d: sasaran tidak didukung atau datanya tidak ada", i))
			continue
		}
		p.name = fmt.Sprintf("Discount Group #%s · %s %s%%", entry, label, percent.String())
		p.typ, p.value, p.scope, p.customerRef = "discount_percent", percent, scope, opt(ref)
		p.groupKey, p.relate = "DG|"+entry, or(relations[str(row["DiscountRelations"])], "lowest")
		p.from, p.until = s.sapDate(row["ValidFrom"], false), s.sapDate(row["ValidTo"], true)
		p.active = str(row["Active"]) != "tNO"
		result, err := s.storePromo(p)
		if err != nil {
			return "", err
		}
		outcome = merge(outcome, result)
	}
	return outcome, nil
}

// discountTarget mengisi sasaran baris grup diskon; ok=false bila tipenya belum didukung atau datanya tidak ada.
func (s *session) discountTarget(p *promo, objectType, code string) (label string, ok bool, err error) {
	var table, key string
	var set *any
	switch objectType {
	case "dgboNone":
		return "Semua item", true, nil
	case "dgboItems":
		table, key, set = "products", "sku", &p.product
	case "dgboItemGroups":
		table, key, set = "product_groups", "code", &p.group
	case "dgboManufacturer":
		table, key, set = "brands", "code", &p.brand
	default:
		return "", false, nil
	}
	var id uuid.UUID
	err = s.Pool.QueryRow(s.ctx, fmt.Sprintf("SELECT id, name FROM %s WHERE company_id=$1 AND %s=$2", table, key), s.company, code).Scan(&id, &label)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	*set = id
	return label, err == nil, err
}
