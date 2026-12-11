package sap_test

import "testing"

const specialPrices = `[
 {"ItemCode":"A1","CardCode":"*1","PriceListNum":2,"Valid":"tYES","SpecialPriceDataAreas":[
  {"BPCode":"*1","PriceListNo":2,"RowNumber":0,"SpecialPrice":4500,"DateFrom":"2026-11-05T00:00:00Z","Dateto":"2026-11-30T00:00:00Z",
   "SpecialPriceQuantityAreas":[{"Quantity":24,"SpecialPrice":4000},{"Quantity":10,"SpecialPrice":4250.555},{"Quantity":0,"SpecialPrice":1}]},
  {"BPCode":"C1","PriceListNo":2,"RowNumber":1,"SpecialPrice":4100},
  {"BPCode":"*2","RowNumber":2,"SpecialPrice":1}]},
 {"ItemCode":"TIDAKADA","SpecialPriceDataAreas":[{"BPCode":"*1","SpecialPrice":1}]},
 {"ItemCode":"A2","SpecialPriceDataAreas":[{"BPCode":"*3","SpecialPrice":1}]}]`

const discountGroups = `[
 {"AbsEntry":7,"Type":"dgt_CustomerGroup","ObjectCode":"10","DiscountRelations":"dgrDiscountTotals","Active":"tYES","ValidFrom":"2026-11-01T00:00:00Z","DiscountGroupLineCollection":[
  {"ObjectType":"dgboItems","ObjectCode":"A1","DiscountType":"dgdt_Fixed","Discount":5},
  {"ObjectType":"dgboItemGroups","ObjectCode":"100","DiscountType":"dgdt_Fixed","Discount":7.5},
  {"ObjectType":"dgboManufacturer","ObjectCode":"5","DiscountType":"dgdt_Fixed","Discount":10},
  {"ObjectType":"dgboNone","DiscountType":"dgdt_Variable","Discount":3},
  {"ObjectType":"dgboItemProperties","ObjectCode":"1","DiscountType":"dgdt_Fixed","Discount":3},
  {"ObjectType":"dgboItems","ObjectCode":"TIDAKADA","DiscountType":"dgdt_Fixed","Discount":3},
  {"ObjectType":"dgboNone","DiscountType":"dgdt_Fixed","Discount":0}]},
 {"AbsEntry":8,"Type":"dgt_SpecificBP","ObjectCode":"","DiscountGroupLineCollection":[{"ObjectType":"dgboNone","DiscountType":"dgdt_Fixed","Discount":1}]},
 {"AbsEntry":9,"Type":"dgt_AllBPs","Active":"tNO","DiscountGroupLineCollection":[{"ObjectType":"dgboNone","DiscountType":"dgdt_Fixed","Discount":2}]}]`

func TestDiskonSAP(t *testing.T) {
	r := newRig(t)
	r.exec("UPDATE company_details SET timezone='Asia/Jakarta'")
	r.fake.rows = map[string]string{"SpecialPrices": specialPrices, "EnhancedDiscountGroups": discountGroups}
	r.run()
	r.want("SELECT status||' '||coalesce(error,'')"+lastRun, "success ")
	// tingkat urut qty, area pertama = qty 1; tanggal = awal/akhir hari di zona company, disimpan UTC
	r.want(`SELECT concat_ws(' ', type, source, customer_scope, coalesce(customer_ref,'-'), price_list_code, tiers::text, starts_at, ends_at, is_active)
FROM promotions WHERE sap_ref='PV|A1|*1|2|0'`, `volume_price sap all - 2 [{"min_qty":1,"price":4500},{"min_qty":10,"price":4250.56},{"min_qty":24,"price":4000}] 2026-11-04 17:00:00 2026-11-30 16:59:59 t`)
	r.want("SELECT concat_ws(' ', customer_scope, customer_ref, coalesce(starts_at::text,'-')) FROM promotions WHERE sap_ref='PV|A1|C1|2|1'", "customer C1 -")
	r.want("SELECT count(*) FROM promotions WHERE type='volume_price'", "2")
	r.want(`SELECT string_agg(concat_ws(':', pr.sap_ref, pr.value::float8, coalesce(p.sku,'-'), coalesce(g.code,'-'), coalesce(b.code,'-'), pr.customer_scope, coalesce(pr.customer_ref,'-'), pr.group_relation, pr.is_active), ' ' ORDER BY pr.sap_ref)
FROM promotions pr LEFT JOIN products p ON p.id=pr.product_id LEFT JOIN product_groups g ON g.id=pr.product_group_id LEFT JOIN brands b ON b.id=pr.brand_id WHERE pr.type='discount_percent'`,
		"DG|7|0:5:A1:-:-:customer_group:10:total:t DG|7|1:7.5:-:100:-:customer_group:10:total:t DG|7|2:10:-:-:5:customer_group:10:total:t DG|9|0:2:-:-:-:all:-:lowest:f")
	r.want("SELECT concat_ws(' ', summary->'period_volume'->>'created', summary->'period_volume'->>'skipped', summary->'discount_group'->>'created', summary->'discount_group'->>'skipped')"+lastRun, "1 2 2 1")

	// tanpa perubahan tidak ada yang ditulis
	r.exec("UPDATE promotions SET updated_at='2000-01-01'")
	r.delta()
	r.want("SELECT count(*) FROM promotions WHERE updated_at<>'2000-01-01'", "0")

	// SAP gagal dibaca: tidak ada yang dinonaktifkan
	r.fake.fail = "SpecialPrices"
	r.delta()
	r.want("SELECT count(*) FROM promotions WHERE is_active", "5")
	r.fake.fail = ""

	// berubah diperbarui, yang hilang dinonaktifkan, promosi manual tidak disentuh
	r.exec("INSERT INTO promotions (id, company_id, code, name, type) SELECT gen_random_uuid(), id, 'MANUAL', 'M', 'discount_amount' FROM company_details")
	r.fake.rows["SpecialPrices"] = `[{"ItemCode":"A1","SpecialPriceDataAreas":[{"BPCode":"*1","PriceListNo":2,"RowNumber":0,"SpecialPrice":3900}]}]`
	r.fake.rows["EnhancedDiscountGroups"] = `[]`
	r.delta()
	r.want("SELECT status"+lastRun, "success")
	r.want("SELECT concat_ws(' ', tiers::text, coalesce(ends_at::text,'-'), is_active) FROM promotions WHERE sap_ref='PV|A1|*1|2|0'", `[{"min_qty":1,"price":3900}] - t`)
	r.want("SELECT string_agg(coalesce(sap_ref, code), ' ' ORDER BY sap_ref) FROM promotions WHERE is_active", "PV|A1|*1|2|0 MANUAL")
}
