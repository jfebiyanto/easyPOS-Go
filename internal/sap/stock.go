package sap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/jfebiyanto/easyPOS-Go/internal/platform/database"
)

const (
	stockQueryCode = "EPOS_STOCK_MUTATION"
	stockQueryName = "easyPOS - mutasi stok (OIVL)"
	stockQuerySQL  = `SELECT T0."TransSeq", T0."TransType", T0."CreatedBy", T0."BASE_REF", T0."DocLineNum", ` +
		`T0."ItemCode", T0."LocCode", T0."InQty", T0."OutQty", T0."DocDate" ` +
		`FROM "OIVL" T0 WHERE T0."TransSeq" > :lastTransSeq AND T0."LocType" = 64 ` +
		`AND (T0."InQty" <> 0 OR T0."OutQty" <> 0) ORDER BY T0."TransSeq"`
	stockLookback      = 100 // TransSeq yang dibaca ulang untuk baris terlambat
	stockLookbackEvery = 10 * time.Minute
	stockMaxPages      = 50 // per sinkronisasi; sisanya lanjut berikutnya
	itemFilterChunk    = 20 // ItemCode per $filter OData
	fullReconcileAfter = 24 * time.Hour
	masterRetryAfter   = 10 * time.Minute // jeda run delta yang dipicu mutasi tertahan
)

// Pemetaan mengikuti WarehouseStockLedger::SAP_TRANS_TYPES; 67 bergantung pada arah qty.
var sapTransTypes = map[int64]string{
	13: "sale", 14: "sale_return", 15: "sale", 16: "sale_return",
	18: "purchase", 19: "purchase_return", 20: "purchase", 21: "purchase_return",
	59: "goods_receipt", 60: "goods_issue", 202: "production",
	10000071: "adjustment", 310000001: "opening",
}

// StockMemo: ingatan proses untuk query yang sudah dipastikan dan waktu lookback terakhir per company.
// shortcut: di memori, satu instance server; pindah ke kolom DB bila kelak lebih dari satu instance.
type StockMemo struct {
	queryReady   map[uuid.UUID]bool
	lastLookback map[uuid.UUID]time.Time
}

func NewStockMemo() *StockMemo {
	return &StockMemo{queryReady: map[uuid.UUID]bool{}, lastLookback: map[uuid.UUID]time.Time{}}
}

type StockResult struct {
	Fetched, Created, Skipped int
	Halted                    string
	Touched                   []string // SKU
}

// syncStock menyalin mutasi OIVL ke buku besar. Tanpa lock: hanya dipanggil dari goroutine pekerja.
func (im Importer) syncStock(ctx context.Context, c *Client, company uuid.UUID, forceLookback bool) (res StockResult, err error) {
	memo := im.Stock
	if memo == nil {
		memo = NewStockMemo()
	}
	ensure := func() error {
		err := c.EnsureSQLQuery(ctx, stockQueryCode, stockQueryName, stockQuerySQL)
		memo.queryReady[company] = err == nil
		return err
	}
	if !memo.queryReady[company] {
		if err := ensure(); err != nil {
			return res, err
		}
	}

	// sinkronisasi pertama: saldo dibangun ulang dari seluruh riwayat OIVL
	if _, err := im.Pool.Exec(ctx, `UPDATE warehouse_stocks SET on_hand=0, updated_at=$2 WHERE company_id=$1
AND EXISTS(SELECT 1 FROM company_details WHERE id=$1 AND sap_stock_synced_at IS NULL)
AND NOT EXISTS(SELECT 1 FROM warehouse_stock_ledgers WHERE company_id=$1 AND sap_trans_seq IS NOT NULL)`, company, time.Now().UTC()); err != nil {
		return res, err
	}

	var from int64
	if err := im.Pool.QueryRow(ctx, "SELECT coalesce(max(sap_trans_seq),0) FROM warehouse_stock_ledgers WHERE company_id=$1", company).Scan(&from); err != nil {
		return res, err
	}
	if forceLookback || time.Since(memo.lastLookback[company]) >= stockLookbackEvery {
		memo.lastLookback[company] = time.Now()
		from = max(0, from-stockLookback)
	}
	rows, err := im.Pool.Query(ctx, "SELECT sap_trans_seq FROM warehouse_stock_ledgers WHERE company_id=$1 AND sap_trans_seq>$2", company, from)
	if err != nil {
		return res, err
	}
	seqs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return res, err
	}
	known := map[int64]bool{}
	for _, seq := range seqs {
		known[seq] = true
	}

	s := &session{Importer: im, ctx: ctx, company: company}
	ids := map[[2]string]uuid.UUID{}
	find := func(table, key, code string) (uuid.UUID, error) {
		k := [2]string{table, code}
		if id, ok := ids[k]; ok || code == "" {
			return id, nil
		}
		id, err := s.lookup(table, key, code)
		if err == nil {
			ids[k] = id
		}
		return id, err
	}

	for range stockMaxPages {
		params := fmt.Sprintf("lastTransSeq=%d", from)
		page, hasMore, err := c.RunSQLQuery(ctx, stockQueryCode, params)
		if errors.Is(err, errNotFound) { // query terhapus di SAP
			memo.queryReady[company] = false
			if err := ensure(); err != nil {
				return res, err
			}
			page, hasMore, err = c.RunSQLQuery(ctx, stockQueryCode, params)
			if errors.Is(err, errNotFound) {
				return res, fmt.Errorf("SQL Query %s tidak ditemukan di SAP B1.", stockQueryCode)
			}
		}
		if err != nil {
			return res, err
		}
		for _, row := range page {
			res.Fetched++
			seq := num(row["TransSeq"]).IntPart()
			if known[seq] {
				res.Skipped++
				continue
			}
			code, sku := str(row["LocCode"]), str(row["ItemCode"])
			warehouse, err := find("warehouses", "code", code)
			if err != nil {
				return res, err
			}
			product, err := find("products", "sku", sku)
			if err != nil {
				return res, err
			}
			// baris tidak boleh dilewati: saldo jadi bolong
			missing := ""
			if warehouse == uuid.Nil {
				missing = "warehouse " + code
			} else if product == uuid.Nil {
				missing = "item " + sku
			}
			if missing != "" {
				res.Halted = fmt.Sprintf("Mutasi stok SAP TransSeq %d menunggu master data: %s belum ada di easyPOS", seq, missing)
				return res, nil
			}
			ok, err := im.applyMutation(ctx, company, warehouse, product, row)
			if err != nil {
				return res, err
			}
			if ok {
				res.Created++
			} else {
				res.Skipped++
			}
			known[seq] = true
			if !slices.Contains(res.Touched, sku) {
				res.Touched = append(res.Touched, sku)
			}
		}
		if !hasMore || len(page) == 0 {
			break
		}
		from = num(page[len(page)-1]["TransSeq"]).IntPart()
	}
	return res, nil
}

// applyMutation menulis satu baris OIVL; false bila TransSeq sudah tersalin.
func (im Importer) applyMutation(ctx context.Context, company, warehouse, product uuid.UUID, row map[string]any) (bool, error) {
	stockID, err := uuid.NewV7()
	if err != nil {
		return false, err
	}
	ledgerID, err := uuid.NewV7()
	if err != nil {
		return false, err
	}
	qty := num(row["InQty"]).Sub(num(row["OutQty"])).Round(3)
	transType := num(row["TransType"]).IntPart()
	kind := or(sapTransTypes[transType], "sap_other")
	if transType == 67 {
		kind = "transfer_in"
		if qty.IsNegative() {
			kind = "transfer_out"
		}
	}
	docDate := day(row["DocDate"])
	if t, err := time.Parse("20060102", str(row["DocDate"])); err == nil {
		docDate = t.Format(time.DateOnly)
	}
	now := time.Now().UTC()
	err = database.InTx(ctx, im.Pool, func(tx pgx.Tx) error {
		var balance decimal.Decimal
		if err := tx.QueryRow(ctx, `INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$6) ON CONFLICT (warehouse_id, product_id)
DO UPDATE SET on_hand=warehouse_stocks.on_hand+EXCLUDED.on_hand, updated_at=EXCLUDED.updated_at RETURNING on_hand`,
			stockID, company, warehouse, product, qty, now).Scan(&balance); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO warehouse_stock_ledgers (id, company_id, warehouse_id, product_id, type, qty, balance_after, created_at,
sap_trans_seq, sap_trans_type, sap_doc_entry, sap_doc_num, sap_doc_line, doc_date) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
			ledgerID, company, warehouse, product, kind, qty, balance, now, num(row["TransSeq"]).IntPart(), transType,
			opt(str(row["CreatedBy"])), opt(cut(row["BASE_REF"], 20)), opt(str(row["DocLineNum"])), opt(docDate))
		return err
	})
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return false, nil
	}
	return err == nil, err
}
