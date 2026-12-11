package sap_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jfebiyanto/easyPOS-Go/internal/sap"
)

func move(seq, transType int, item string, in, out float64) map[string]any {
	return map[string]any{"TransSeq": seq, "TransType": transType, "CreatedBy": 7, "BASE_REF": "1001", "DocLineNum": 0,
		"ItemCode": item, "LocCode": "WH1", "InQty": in, "OutQty": out, "DocDate": "20261201"}
}

// stockRig: master sudah terimpor, memo dipakai bersama antar sinkronisasi.
func stockRig(t *testing.T) (*rig, func(forceLookback bool) (sap.StockResult, error)) {
	r := newRig(t)
	r.run()
	r.exec("DELETE FROM warehouse_stocks")
	r.exec("UPDATE company_details SET sap_stock_synced_at=NULL")
	r.fake.sqlText, r.fake.sqlGets, r.fake.sqlWrites, r.fake.params = "", 0, 0, nil
	r.imp.Stock = sap.NewStockMemo()
	c, err := sap.New(sap.Config{BaseURL: r.fake.url})
	if err != nil {
		t.Fatal(err)
	}
	return r, func(force bool) (sap.StockResult, error) {
		return sap.SyncStock(r.imp, context.Background(), c, r.seed.Company, force)
	}
}

const (
	ledger  = "SELECT string_agg(sap_trans_seq||':'||type||':'||qty::float8||':'||balance_after::float8, ' ' ORDER BY sap_trans_seq) FROM warehouse_stock_ledgers"
	onHand  = "SELECT on_hand::float8 FROM warehouse_stocks s JOIN products p ON p.id=s.product_id WHERE p.sku='A1'"
	seqList = "SELECT string_agg(sap_trans_seq::text, ' ' ORDER BY sap_trans_seq) FROM warehouse_stock_ledgers"
)

func TestStockSalin(t *testing.T) {
	r, sync := stockRig(t)
	r.exec(`INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand)
SELECT gen_random_uuid(), p.company_id, w.id, p.id, 7 FROM products p, warehouses w WHERE p.sku='A1' AND w.code='WH1'`)
	odd := move(4, 999, "A1", 1, 0)
	odd["CreatedBy"], odd["BASE_REF"], odd["DocDate"] = nil, strings.Repeat("9", 25), "2026-12-02T00:00:00Z"
	r.fake.oivl = []map[string]any{move(1, 310000001, "A1", 10, 0), move(2, 67, "A1", 0, 3), move(3, 20, "A1", 1.5, 0), odd}

	res, err := sync(false)
	if err != nil || res.Fetched != 4 || res.Created != 4 || res.Halted != "" || strings.Join(res.Touched, ",") != "A1" {
		t.Fatalf("%+v %v", res, err)
	}
	r.want(ledger, "1:opening:10:10 2:transfer_out:-3:7 3:purchase:1.5:8.5 4:sap_other:1:9.5")
	r.want(onHand, "9.5")
	r.want("SELECT concat_ws(' ', sap_trans_type, sap_doc_entry, sap_doc_num, sap_doc_line, doc_date) FROM warehouse_stock_ledgers WHERE sap_trans_seq=1", "310000001 7 1001 0 2026-12-01")
	r.want("SELECT concat_ws(' ', coalesce(sap_doc_entry::text,'-'), sap_doc_num, doc_date) FROM warehouse_stock_ledgers WHERE sap_trans_seq=4", "- "+strings.Repeat("9", 20)+" 2026-12-02")

	// per menit: query tidak dicek lagi dan tanpa lookback
	gets, writes := r.fake.sqlGets, r.fake.sqlWrites
	r.fake.params = nil
	if _, err := sync(false); err != nil || r.fake.sqlGets != gets || r.fake.sqlWrites != writes || strings.Join(r.fake.params, " ") != "lastTransSeq=4" {
		t.Fatalf("hemat: %v %d %d %q", err, r.fake.sqlGets, r.fake.sqlWrites, r.fake.params)
	}
}

func TestStockTerlambatDanQueryTerhapus(t *testing.T) {
	r, sync := stockRig(t)
	r.fake.oivl = []map[string]any{move(5, 59, "A1", 2, 0), move(5, 59, "A1", 2, 0)}
	if res, err := sync(false); err != nil || res.Created != 1 || res.Skipped != 1 {
		t.Fatalf("dobel di satu respons: %+v %v", res, err)
	}
	r.fake.oivl = []map[string]any{move(3, 60, "A1", 0, 1), move(5, 59, "A1", 2, 0)}
	if res, err := sync(true); err != nil || res.Created != 1 || res.Skipped != 1 {
		t.Fatalf("terlambat: %+v %v", res, err)
	}
	r.want(seqList, "3 5")
	r.want(onHand, "1")

	writes := r.fake.sqlWrites
	r.fake.sqlText, r.fake.listFail = "", 404
	if _, err := sync(false); err == nil || err.Error() != "SQL Query EPOS_STOCK_MUTATION tidak ditemukan di SAP B1." || r.fake.sqlWrites != writes+1 {
		t.Fatalf("404 terus: %v %d", err, r.fake.sqlWrites-writes)
	}
	// 404 sekali: query dibuat ulang lalu berhasil
	r.fake.sqlText = ""
	r.fake.oivl = append(r.fake.oivl, move(6, 59, "A1", 4, 0))
	r.fake.params = nil
	r.fake.onList = func() {
		if len(r.fake.params) > 1 {
			r.fake.listFail = 0
		}
	}
	if res, err := sync(false); err != nil || res.Created != 1 || r.fake.sqlWrites != writes+2 {
		t.Fatalf("404 sekali: %+v %v %d", res, err, r.fake.sqlWrites-writes)
	}
}

func TestStockPaging(t *testing.T) {
	r, sync := stockRig(t)
	r.fake.sqlText, r.fake.pageSize = "SELECT 1", 2
	for seq := 1; seq <= 5; seq++ {
		r.fake.oivl = append(r.fake.oivl, move(seq, 59, "A1", 1, 0))
	}
	if res, err := sync(false); err != nil || res.Created != 5 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := strings.Join(r.fake.params, " "); got != "lastTransSeq=0 lastTransSeq=2 lastTransSeq=4" || r.fake.sqlWrites != 1 {
		t.Errorf("params %q, tulis query %d", got, r.fake.sqlWrites)
	}
}

func TestStockTertahan(t *testing.T) {
	r, sync := stockRig(t)
	r.fake.oivl = []map[string]any{move(1, 59, "A1", 1, 0), move(2, 59, "ZZ", 1, 0), move(3, 59, "A1", 1, 0)}
	res, err := sync(false)
	if err != nil || res.Halted != "Mutasi stok SAP TransSeq 2 menunggu master data: item ZZ belum ada di easyPOS" {
		t.Fatalf("%+v %v", res, err)
	}
	r.want(seqList, "1")
	r.exec("UPDATE products SET sku='ZZ' WHERE sku='A2'")
	if res, err := sync(false); err != nil || res.Created != 2 || res.Halted != "" {
		t.Fatalf("lanjut: %+v %v", res, err)
	}
	r.want(seqList, "1 2 3")
}

// TransSeq yang disalin proses lain sesudah known dimuat: indeks unik menahan, saldo ikut di-rollback.
func TestStockBentrokUnik(t *testing.T) {
	r, sync := stockRig(t)
	r.fake.oivl = []map[string]any{move(1, 59, "A1", 2, 0)}
	if _, err := sync(false); err != nil {
		t.Fatal(err)
	}
	r.fake.oivl = append(r.fake.oivl, move(2, 59, "A1", 5, 0))
	r.fake.onList = func() {
		r.exec(`INSERT INTO warehouse_stock_ledgers (id, company_id, warehouse_id, product_id, type, qty, created_at, sap_trans_seq)
SELECT gen_random_uuid(), company_id, warehouse_id, product_id, type, qty, created_at, 2 FROM warehouse_stock_ledgers WHERE sap_trans_seq=1`)
	}
	if res, err := sync(false); err != nil || res.Skipped != 1 || res.Created != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	r.want(onHand, "2")
	r.want(seqList, "1 2")
}

// Sesudah pernah sinkron, saldo tidak dienolkan lagi walau belum ada baris SAP.
func TestStockTanpaReset(t *testing.T) {
	r, sync := stockRig(t)
	r.exec("UPDATE company_details SET sap_stock_synced_at=now() at time zone 'utc'")
	r.exec(`INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand)
SELECT gen_random_uuid(), p.company_id, w.id, p.id, 7 FROM products p, warehouses w WHERE p.sku='A1' AND w.code='WH1'`)
	r.fake.oivl = []map[string]any{move(1, 59, "A1", 2, 0)}
	if _, err := sync(false); err != nil {
		t.Fatal(err)
	}
	r.want(onHand, "9")
}

const (
	balances    = "SELECT concat_ws(' ', on_hand::float8, sap_on_hand::float8, committed::float8, on_order::float8) FROM warehouse_stocks"
	stockStatus = "SELECT concat_ws(' ', status, summary->'stock_mutation'->>'status', summary->'warehouse_stock'->>'status')" + lastRun
	reconciled  = "SELECT sap_stock_reconciled_at FROM company_details"
)

func TestRunStok(t *testing.T) {
	r := newRig(t)
	r.fake.oivl = []map[string]any{move(1, 59, "A1", 4, 0)}
	r.run()
	r.want(stockStatus, "success done done")
	r.want(balances, "4 10 2 3") // on_hand dari mutasi, bukan InStock
	r.want("SELECT sap_stock_reconciled_at IS NOT NULL AND sap_stock_synced_at IS NOT NULL AND sap_stock_sync_error IS NULL FROM company_details", "true")
	r.want("SELECT concat_ws(' ', summary->'warehouse_stock'->>'fetched', summary->'warehouse_stock'->>'created', summary->'warehouse_stock'->>'updated', summary->'warehouse_stock'->>'skipped')"+lastRun, "3 0 1 2")

	// delta tanpa mutasi baru: Items hanya untuk master, penanda tetap
	r.exec("UPDATE company_details SET sap_stock_reconciled_at=sap_stock_reconciled_at - interval '1 hour'")
	mark := r.one(reconciled)
	r.exec("UPDATE warehouse_stock_ledgers SET created_at=created_at - interval '1 minute'")
	r.fake.filter = map[string][]string{}
	r.delta()
	r.want(stockStatus, "success done done")
	if got := r.fake.filter["Items"]; len(got) != 2 {
		t.Errorf("tanpa mutasi: %q", got)
	}

	// delta dengan mutasi: hanya SKU yang bermutasi
	r.fake.oivl = append(r.fake.oivl, move(2, 59, "A1", 1, 0))
	r.fake.filter = map[string][]string{}
	r.delta()
	if got := r.fake.filter["Items"]; len(got) != 3 || got[2] != "ItemCode eq 'A1'" {
		t.Errorf("delta: %q", got)
	}
	r.want(balances, "5 10 2 3")
	r.want(reconciled, mark)

	// lewat 24 jam: penuh lagi
	r.exec("UPDATE company_details SET sap_stock_reconciled_at=sap_stock_reconciled_at - interval '25 hours'")
	r.fake.filter = map[string][]string{}
	r.delta()
	if got := r.fake.filter["Items"]; len(got) != 3 || got[2] != "" {
		t.Errorf("penuh: %q", got)
	}
	r.want("SELECT sap_stock_reconciled_at > (now() at time zone 'utc') - interval '1 minute' FROM company_details", "true")

	// List gagal: run tetap sukses, saldo SAP tetap direkonsiliasi
	r.exec(`INSERT INTO warehouse_stock_ledgers (id, company_id, warehouse_id, product_id, type, qty, created_at, sap_trans_seq)
SELECT gen_random_uuid(), company_id, warehouse_id, product_id, type, qty, now() at time zone 'utc', 99 FROM warehouse_stock_ledgers WHERE sap_trans_seq=1`)
	r.fake.listFail, r.fake.logins, r.fake.filter = 500, 0, map[string][]string{}
	r.delta()
	r.want(stockStatus, "success failed done")
	if got := r.fake.filter["Items"]; r.fake.logins != 2 || len(got) != 3 || got[2] != "ItemCode eq 'A1'" {
		t.Errorf("List 500: login %d, Items %q", r.fake.logins, got)
	}
	r.want("SELECT sap_stock_sync_error LIKE '%HTTP 500%' FROM company_details", "true")
}

func TestRunStokTertahan(t *testing.T) {
	r := newRig(t)
	r.fake.oivl = []map[string]any{move(1, 59, "ZZ", 1, 0)}
	r.run()
	r.want(stockStatus, "success failed done")
	r.want("SELECT sap_stock_sync_error FROM company_details", "Mutasi stok SAP TransSeq 1 menunggu master data: item ZZ belum ada di easyPOS")
	r.want("SELECT sap_stock_synced_at IS NOT NULL FROM company_details", "true")
}

func TestRunStokDeltaBanyakSKU(t *testing.T) {
	r := newRig(t)
	var items []string
	var moves []map[string]any
	for i := 1; i <= 25; i++ {
		sku := fmt.Sprintf("S%02d", i)
		items = append(items, `{"ItemCode":"`+sku+`","ItemName":"`+sku+`","SalesUnit":"PCS","ItemWarehouseInfoCollection":[{"WarehouseCode":"WH1","InStock":1}]}`)
		moves = append(moves, move(i, 59, sku, 1, 0))
	}
	r.fake.rows = map[string]string{"Items": "[" + strings.Join(items, ",") + "]"}
	r.run()
	r.fake.oivl, r.fake.filter = moves, map[string][]string{}
	r.delta()
	r.want(stockStatus, "success done done")
	got := r.fake.filter["Items"]
	if len(got) != 4 || strings.Count(got[2], "ItemCode eq") != 20 || strings.Count(got[3], "ItemCode eq") != 5 {
		t.Errorf("filter: %q", got)
	}
	// fake mengabaikan $filter: tiap panggilan menjawab 25 item
	r.want("SELECT concat_ws(' ', summary->'warehouse_stock'->>'fetched', summary->'warehouse_stock'->>'unchanged')"+lastRun, "50 50")
}

func TestRunStokBatal(t *testing.T) {
	r := newRig(t)
	r.fake.onList = func() { r.exec("UPDATE sap_sync_runs SET status='cancelled'") }
	r.run()
	r.want(stockStatus, "cancelled pending pending")
	r.want(reconciled, "<null>")
}

func TestStockRefreshTouched(t *testing.T) {
	r, sync := stockRig(t)
	c, err := sap.New(sap.Config{BaseURL: r.fake.url})
	if err != nil {
		t.Fatal(err)
	}
	r.fake.oivl = []map[string]any{move(1, 59, "A1", 4, 0)}
	res, err := sync(false)
	if err != nil {
		t.Fatal(err)
	}
	r.fake.filter = map[string][]string{}
	sap.RefreshTouched(r.imp, context.Background(), c, r.seed.Company, res.Touched)
	r.want(balances, "4 10 2 3")
	if got := strings.Join(r.fake.filter["Items"], "|"); got != "ItemCode eq 'A1'" {
		t.Errorf("filter: %q", got)
	}
	r.fake.fail = "Items"
	sap.RefreshTouched(r.imp, context.Background(), c, r.seed.Company, res.Touched)
	if !strings.Contains(r.log.String(), "rekonsiliasi item bermutasi gagal") {
		t.Error("kegagalan harus dicatat")
	}
}

func TestStockTick(t *testing.T) {
	r := newRig(t)
	r.imp.Stock = sap.NewStockMemo()
	tick := func() {
		t.Helper()
		if err := r.imp.StockTick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	noList := func(why string) {
		t.Helper()
		r.fake.params = nil
		tick()
		if len(r.fake.params) != 0 {
			t.Errorf("%s: %q", why, r.fake.params)
		}
	}
	noList("sebelum impor awal")
	r.run()
	r.exec("UPDATE company_details SET sap_auto_sync=false")
	noList("auto sync mati")
	r.exec("UPDATE company_details SET sap_auto_sync=true")
	queued := r.queue()
	noList("ada run antre")
	r.exec("DELETE FROM sap_sync_runs WHERE id=$1", queued)

	// tertahan: satu run delta, tidak diulang dalam 10 menit
	r.exec("UPDATE sap_sync_runs SET created_at=created_at - interval '11 minutes'")
	r.fake.oivl = []map[string]any{move(1, 59, "ZZ", 1, 0)}
	const stockRuns = "SELECT string_agg(mode||' '||status, ',') FROM sap_sync_runs WHERE trigger='stock'"
	r.exec("UPDATE company_details SET sap_stock_synced_at=NULL")
	tick()
	r.want("SELECT sap_stock_synced_at IS NOT NULL FROM company_details", "true")
	r.want(stockRuns, "delta queued")
	r.want("SELECT sap_stock_sync_error LIKE '%item ZZ%' FROM company_details", "true")
	r.exec("UPDATE sap_sync_runs SET status='failed' WHERE trigger='stock'")
	tick()
	r.want(stockRuns, "delta failed")
	r.exec("UPDATE products SET sku='ZZ' WHERE sku='A2'")
	tick()
	r.want("SELECT sap_stock_sync_error IS NULL FROM company_details", "true")

	before := r.one("SELECT sap_stock_synced_at FROM company_details")
	r.fake.fail = "Login"
	tick()
	r.want("SELECT coalesce(sap_stock_sync_error,'') <> '' FROM company_details", "true")
	r.want("SELECT sap_stock_synced_at FROM company_details", before)
}
