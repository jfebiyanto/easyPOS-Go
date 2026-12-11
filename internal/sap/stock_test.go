package sap_test

import (
	"context"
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
