package sap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/database"
)

const (
	stockQueryCode = "EPOS_STOCK_MUTATION"
	stockQueryName = "easyPOS - mutasi stok (OIVL)"
	stockQuerySQL  = `SELECT T0."TransSeq", T0."TransType", T0."CreatedBy", T0."BASE_REF", T0."DocLineNum", ` +
		`T0."ItemCode", T0."LocCode", T0."InQty", T0."OutQty", T0."DocDate" ` +
		`FROM "OIVL" T0 WHERE T0."TransSeq" > :lastTransSeq AND T0."LocType" = 64 ` +
		`AND (T0."InQty" <> 0 OR T0."OutQty" <> 0) ORDER BY T0."TransSeq"`
	stockLookback       = 100 // TransSeq yang dibaca ulang untuk baris terlambat
	stockLookbackEvery  = 10 * time.Minute
	stockMaxPages       = 50 // per sinkronisasi; sisanya lanjut berikutnya
	itemFilterChunk     = 20 // ItemCode per $filter OData
	fullReconcileAfter  = 24 * time.Hour
	masterRetryAfter    = 10 * time.Minute // jeda run delta yang dipicu mutasi tertahan
	stockCompanyTimeout = 45 * time.Second // per company dalam satu tick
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

// storeBalances menyimpan saldo OITW satu item untuk rekonsiliasi; on_hand tidak disentuh.
func (im Importer) storeBalances(ctx context.Context, company, productID uuid.UUID, warehouses map[string]uuid.UUID, infos []map[string]any, checkedAt time.Time) (outcome string, err error) {
	outcome = skipped
	for _, info := range infos {
		warehouse, ok := warehouses[str(info["WarehouseCode"])]
		if !ok {
			continue
		}
		id, err := uuid.NewV7()
		if err != nil {
			return "", err
		}
		var got string
		// CTE old membaca nilai sebelum upsert
		if err := im.Pool.QueryRow(ctx, `WITH old AS (SELECT committed, on_order, sap_on_hand FROM warehouse_stocks WHERE warehouse_id=$3 AND product_id=$4)
INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand, committed, on_order, sap_on_hand, sap_checked_at, created_at, updated_at)
VALUES ($1,$2,$3,$4,0,$5,$6,$7,$8,$8,$8) ON CONFLICT (warehouse_id, product_id)
DO UPDATE SET committed=EXCLUDED.committed, on_order=EXCLUDED.on_order, sap_on_hand=EXCLUDED.sap_on_hand, sap_checked_at=EXCLUDED.sap_checked_at, updated_at=EXCLUDED.updated_at
RETURNING (SELECT CASE WHEN count(*)=0 THEN 'created' WHEN bool_or((committed, on_order, sap_on_hand) IS DISTINCT FROM ($5,$6,$7)) THEN 'updated' ELSE 'unchanged' END FROM old)`,
			id, company, warehouse, productID, num(info["Committed"]).Round(3), num(info["Ordered"]).Round(3), num(info["InStock"]).Round(3), checkedAt).Scan(&got); err != nil {
			return "", err
		}
		if got == created || got == updated && outcome != created || outcome == skipped {
			outcome = got
		}
	}
	return outcome, nil
}

// balanceRows: penangan baris Items (ItemCode, ItemWarehouseInfoCollection).
func (s *session) balanceRows() (func(map[string]any) (string, error), error) {
	rows, err := s.Pool.Query(s.ctx, "SELECT code, id FROM warehouses WHERE company_id=$1", s.company)
	if err != nil {
		return nil, err
	}
	warehouses := map[string]uuid.UUID{}
	var code string
	var id uuid.UUID
	if _, err := pgx.ForEachRow(rows, []any{&code, &id}, func() error { warehouses[code] = id; return nil }); err != nil {
		return nil, err
	}
	checkedAt := time.Now().UTC()
	return func(row map[string]any) (string, error) {
		sku := cut(row["ItemCode"], 40)
		if sku == "" {
			return skipped, nil
		}
		product, err := s.lookup("products", "sku", sku)
		if err != nil || product == uuid.Nil {
			return skipped, err
		}
		return s.storeBalances(s.ctx, s.company, product, warehouses, list(row["ItemWarehouseInfoCollection"]), checkedAt)
	}, nil
}

const balanceFields = "ItemCode,ItemWarehouseInfoCollection"

// itemQueries memecah SKU menjadi query Items per itemFilterChunk.
func itemQueries(skus []string) (out []url.Values) {
	for chunk := range slices.Chunk(skus, itemFilterChunk) {
		terms := make([]string, len(chunk))
		for i, sku := range chunk {
			terms[i] = "ItemCode eq " + quote(sku)
		}
		q := sel(balanceFields)
		q.Set("$filter", strings.Join(terms, " or "))
		out = append(out, q)
	}
	return out
}

// refreshTouched merekonsiliasi item yang baru bermutasi; gagal hanya dicatat, run master mengulanginya.
func (im Importer) refreshTouched(ctx context.Context, c *Client, company uuid.UUID, skus []string) {
	if len(skus) == 0 {
		return
	}
	row, err := (&session{Importer: im, ctx: ctx, company: company}).balanceRows()
	for _, q := range itemQueries(skus) {
		if err != nil {
			break
		}
		err = c.Each(ctx, "Items", q, func(r map[string]any) error {
			_, err := row(r)
			return err
		})
	}
	if err != nil {
		im.Log.Warn("sap stok: rekonsiliasi item bermutasi gagal", "company", company, "error", err)
	}
}

// stockStep menyalin mutasi di run master; gagalnya tidak menggagalkan run.
func (s *session) stockStep() error {
	if err := s.checkCancelled(); err != nil {
		return err
	}
	p := s.summary["stock_mutation"]
	p.Status = "running"
	if err := s.save(s.ctx); err != nil {
		return err
	}
	res, syncErr := s.syncStock(s.ctx, s.client, s.company, true)
	if err := s.checkCancelled(); err != nil {
		p.Status = "pending"
		return err
	}
	p.Fetched, p.Created, p.Skipped = res.Fetched, res.Created, res.Skipped
	p.Status = "done"
	if syncErr != nil || res.Halted != "" {
		p.Status = "failed"
	}
	if syncErr != nil {
		s.Log.Error("sap stok: salin mutasi gagal", "company", s.company, "error", syncErr)
		if _, err := s.Pool.Exec(s.ctx, "UPDATE company_details SET sap_stock_sync_error=$2 WHERE id=$1", s.company, cut(syncErr.Error(), 500)); err != nil {
			return err
		}
		// sesi bisa ikut macet sesudah query gagal: ganti sesi sebelum langkah berikutnya
		s.client.Logout(s.ctx)
		if err := s.client.Login(s.ctx); err != nil {
			return err
		}
	} else if _, err := s.Pool.Exec(s.ctx, "UPDATE company_details SET sap_stock_synced_at=$2, sap_stock_sync_error=$3 WHERE id=$1",
		s.company, time.Now().UTC(), opt(res.Halted)); err != nil {
		return err
	}
	return s.save(s.ctx)
}

// balanceStep merekonsiliasi saldo OITW: penuh sekali sehari, selain itu hanya item yang bermutasi.
func (s *session) balanceStep() error {
	var last *time.Time
	if err := s.Pool.QueryRow(s.ctx, "SELECT sap_stock_reconciled_at FROM company_details WHERE id=$1", s.company).Scan(&last); err != nil {
		return err
	}
	full := s.initial || s.lastSync == nil || last == nil || time.Since(*last) > fullReconcileAfter
	queries := []url.Values{sel(balanceFields)}
	if !full {
		rows, err := s.Pool.Query(s.ctx, `SELECT DISTINCT p.sku FROM warehouse_stock_ledgers l JOIN products p ON p.id=l.product_id
LEFT JOIN warehouse_stocks w ON w.warehouse_id=l.warehouse_id AND w.product_id=l.product_id
WHERE l.company_id=$1 AND (w.sap_checked_at IS NULL OR l.created_at >= w.sap_checked_at)`, s.company)
		if err != nil {
			return err
		}
		skus, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		queries = itemQueries(skus)
	}
	if len(queries) == 0 {
		if err := s.checkCancelled(); err != nil {
			return err
		}
		s.summary["warehouse_stock"].Status = "done"
		return s.save(s.ctx)
	}
	row, err := s.balanceRows()
	if err != nil {
		return err
	}
	for _, q := range queries {
		if err := s.each(step{object: "warehouse_stock", resource: "Items", query: q, row: row}); err != nil {
			return err
		}
	}
	s.reconciled = full
	return nil
}

// StockTick menyalin mutasi baru tiap company yang sudah impor awal; company dengan run master antre atau
// berjalan dilewati karena run itu menyalin mutasi sendiri.
func (im Importer) StockTick(ctx context.Context) error {
	rows, err := im.Pool.Query(ctx, `SELECT c.id FROM company_details c WHERE c.sap_enabled AND c.sap_auto_sync AND c.sap_initial_imported_at IS NOT NULL
AND coalesce(c.sap_endpoint_url,'')<>'' AND coalesce(c.sap_db_name,'')<>'' AND coalesce(c.sap_username,'')<>'' AND coalesce(c.sap_password,'')<>''
AND NOT EXISTS(SELECT 1 FROM sap_sync_runs r WHERE r.company_id=c.id AND r.status IN ('queued','running'))`)
	if err != nil {
		return err
	}
	companies, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, company := range companies {
		// satu SAP yang lambat tidak boleh menahan company lain
		limited, cancel := context.WithTimeout(ctx, stockCompanyTimeout)
		res, err := im.stockCompany(limited, company)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			im.Log.Error("sap stok: sinkronisasi gagal", "company", company, "error", err)
			_, err = im.Pool.Exec(ctx, "UPDATE company_details SET sap_stock_sync_error=$2 WHERE id=$1", company, cut(err.Error(), 500))
		} else {
			_, err = im.Pool.Exec(ctx, "UPDATE company_details SET sap_stock_synced_at=$2, sap_stock_sync_error=$3 WHERE id=$1",
				company, time.Now().UTC(), opt(res.Halted))
		}
		if err == nil && res.Halted != "" {
			err = im.queueForMaster(ctx, company)
		}
		if err != nil {
			im.Log.Error("sap stok: menyimpan status gagal", "company", company, "error", err)
		}
	}
	return nil
}

func (im Importer) stockCompany(ctx context.Context, company uuid.UUID) (StockResult, error) {
	cfg, err := LoadConfig(&crud.Ctx{Ctx: ctx, Q: im.Pool, A: crud.Actor{CompanyID: company}}, im.Key)
	if err != nil {
		var ae *crud.APIError
		if errors.As(err, &ae) {
			err = errors.New(reenter)
		}
		return StockResult{}, err
	}
	c, err := New(cfg)
	if err != nil {
		return StockResult{}, err
	}
	defer func() {
		out, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		c.Logout(out)
	}()
	if err := c.Login(ctx); err != nil {
		return StockResult{}, err
	}
	res, err := im.syncStock(ctx, c, company, false)
	if err != nil {
		return StockResult{}, err
	}
	im.refreshTouched(ctx, c, company, res.Touched)
	return res, nil
}

// queueForMaster mengantrekan run delta agar master yang kurang ikut ditarik.
func (im Importer) queueForMaster(ctx context.Context, company uuid.UUID) error {
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = im.Pool.Exec(ctx, `INSERT INTO sap_sync_runs (id, company_id, mode, trigger, status, created_at, updated_at)
SELECT $1,$2,'delta','stock','queued',$3,$3 WHERE NOT EXISTS(SELECT 1 FROM sap_sync_runs WHERE company_id=$2 AND created_at > $4)
ON CONFLICT DO NOTHING`, id, company, now, now.Add(-masterRetryAfter))
	return err
}
