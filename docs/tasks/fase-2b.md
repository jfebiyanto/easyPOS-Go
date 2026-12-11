# Fase 2b: Sinkronisasi stok dari SAP B1 (spesifikasi untuk Sonnet)

Status: dikerjakan. Dua pertanyaan product owner di bawah memakai rekomendasinya (ikuti Laravel) sampai ada keputusan lain.

Repo: `D:\Devs\easyPOS-go`, branch `fase-2b`. Satu commit lokal per task (`fase-2b: <ringkasan>`), **jangan push**. Commit hanya bila `go vet ./...` dan `go test ./...` hijau **dengan** Postgres (`EASYPOS_TEST_DATABASE_URL`), plus `npm --prefix web test` dan `npm --prefix web run build` untuk task yang menyentuh `web/`.
Acuan perilaku (baca saja): `D:\Devs\easyPOS\app\Support\Sap\SapStockMutationService.php`, `SapServiceLayer::{ensureSqlQuery,normalizeSql,runSqlQuery}`, `SapImportService::{importStockMutations,importWarehouseStocks}`, `app\Console\Commands\SapSyncStockCommand.php`, `.ai\rules\sap-stock.md`, `app\Models\WarehouseStockLedger.php`, `app\Http\Controllers\Admin\StockController.php` + `resources\views\admin\stock\{index,mutations}.blade.php`, dan tesnya `tests\Feature\SapStockMutationTest.php`. Bila spesifikasi ini dan Laravel berbeda, ikuti spesifikasi ini lalu catat di laporan.
Laporan akhir: `docs/tasks/fase-2b-laporan.md`. Aturan `CLAUDE.md` dan fase 2 tetap berlaku.

## Tujuan
Saldo stok easyPOS per gudang (`warehouse_stocks.on_hand`) sama dengan SAP B1 dan bisa ditelusuri baris per baris. Caranya:
1. **Mutasi** log OIVL disalin ke buku besar `warehouse_stock_ledgers` lewat SQL Query tersimpan `EPOS_STOCK_MUTATION`. `on_hand` = jumlah buku besar.
2. **Saldo OITW** (`Items.ItemWarehouseInfoCollection`) hanya disimpan ke `sap_on_hand`, `committed`, `on_order` untuk rekonsiliasi. **`on_hand` tidak pernah ditimpa dari OITW.**
3. Pekerja latar menyalin mutasi baru **tiap menit** (padanan `sap:sync-stock`), dan setiap run impor/delta master ikut menyalin mutasi lalu merekonsiliasi OITW.
4. Backoffice punya halaman "Saldo Stok" dan riwayat mutasi per produk (baca saja).

## Skema
**Tidak ada migration baru.** Semua kolom sudah ada di `00001_laravel_baseline.sql`:
- `warehouse_stock_ledgers`: `type`, `qty`, `balance_after`, `ref_type`, `ref_id`, `created_by`, `created_at`, `sap_trans_seq`, `sap_trans_type`, `sap_doc_entry`, `sap_doc_num` (20), `sap_doc_line`, `doc_date`; unik `(company_id, sap_trans_seq)`.
- `warehouse_stocks`: `on_hand`, `committed`, `on_order`, `sap_on_hand`, `sap_checked_at`; unik `(warehouse_id, product_id)`. `avg_price` dan `unit_cost` tidak diisi dan tidak ditampilkan (cost hanya di SAP).
- `company_details`: `sap_stock_synced_at`, `sap_stock_sync_error`, `sap_stock_reconciled_at`.
- `sap_sync_runs.trigger` varchar(10): nilai baru `stock` muat.

Bila Sonnet merasa butuh kolom atau indeks baru, berhenti dan tanyakan dulu; jangan mengubah migration lama.

## Konstanta (di `internal/sap/stock.go`)
```go
const (
    stockQueryCode = "EPOS_STOCK_MUTATION"
    stockQueryName = "easyPOS - mutasi stok (OIVL)"
    stockQuerySQL  = `SELECT T0."TransSeq", T0."TransType", T0."CreatedBy", T0."BASE_REF", T0."DocLineNum", ` +
        `T0."ItemCode", T0."LocCode", T0."InQty", T0."OutQty", T0."DocDate" ` +
        `FROM "OIVL" T0 WHERE T0."TransSeq" > :lastTransSeq AND T0."LocType" = 64 ` +
        `AND (T0."InQty" <> 0 OR T0."OutQty" <> 0) ORDER BY T0."TransSeq"`
    stockLookback      = 100              // TransSeq yang dibaca ulang untuk baris terlambat
    stockLookbackEvery = 10 * time.Minute
    stockMaxPages      = 50               // per sinkronisasi; sisanya lanjut berikutnya
    itemFilterChunk    = 20               // ItemCode per $filter OData
    fullReconcileAfter = 24 * time.Hour
    masterRetryAfter   = 10 * time.Minute // jeda run delta yang dipicu mutasi tertahan
)
```
Teks SQL harus sama persis dengan Laravel (OINM ditolak Service Layer; jangan diganti).

Pemetaan `TransType` → `warehouse_stock_ledgers.type` (salin dari `WarehouseStockLedger::SAP_TRANS_TYPES`):
13 `sale`, 14 `sale_return`, 15 `sale`, 16 `sale_return`, 18 `purchase`, 19 `purchase_return`, 20 `purchase`, 21 `purchase_return`, 59 `goods_receipt`, 60 `goods_issue`, 67 `transfer_out` bila qty < 0 selain itu `transfer_in`, 202 `production`, 10000071 `adjustment`, 310000001 `opening`, lainnya `sap_other`.

---

## T2b.1 Klien: SQL Query tersimpan
**File:** `internal/sap/client.go`, `internal/sap/client_test.go`.

Tambah dua method pada `Client`:

1. `EnsureSQLQuery(ctx, code, name, sql string) error`
   - `GET SQLQueries('<code>')` (pakai `Find`; nil = 404).
   - 404 → `POST SQLQueries` body `{"SqlCode":code,"SqlName":name,"SqlText":sql}`.
   - Ada dan `normalizeSQL(SqlText) != normalizeSQL(sql)` → `PATCH SQLQueries('<code>')` body `{"SqlText":sql}`.
   - Sama → tidak ada request lain.
   - Error lain: kembalikan dengan pesan `Gagal menyiapkan SQL Query <code> di SAP B1: ...` (tanpa isi respons mentah; `errorMessage` sudah memotong).
   - `normalizeSQL`: buang semua `"`, trim, rapatkan whitespace menjadi satu spasi, huruf kecil. Alasan: SAP menulis ulang teks query; tanpa ini query di-PATCH tiap menit dan eksekusi pertama sesudah PATCH bisa macet.

2. `RunSQLQuery(ctx, code string, params string) (rows []map[string]any, hasMore bool, err error)`
   - `POST SQLQueries('<code>')/List` body `{"ParamList": params}` (mis. `"lastTransSeq=120"`). **GET ditolak SAP (error 704).**
   - Hanya halaman pertama yang dibaca; `hasMore` = respons punya `odata.nextLink` atau `@odata.nextLink`. `nextLink` **tidak** diikuti; pemanggil mengulang dengan cursor baru.
   - 404 → kembalikan error yang cocok dengan `errNotFound` (pemanggil membuat ulang query).
   - Angka tetap `json.Number` (decoder `do` sudah `UseNumber`).
   - Timeout tetap 60 detik dari klien; **jangan diperpanjang** (query OIVL kadang tertahan beberapa menit di SAP; sinkronisasi menit berikutnya mencoba lagi).

**Tes** (`httptest` seperti `TestClient`):
- Ensure: 404 → satu POST dengan tiga field; teks beda → satu PATCH; teks yang diformat ulang SAP (`SELECT T0."TransSeq" ... FROM OIVL T0 ...` dengan kutip/spasi/huruf berbeda) → tanpa PATCH.
- Run: method POST, path `.../SQLQueries('EPOS_STOCK_MUTATION')/List`, body `ParamList` benar; `hasMore` true bila ada nextLink; 404 → `errors.Is(err, errNotFound)`.

**Selesai:** dua method + tes hijau. Commit `fase-2b: klien SQL Query Service Layer`.

---

## T2b.2 Salin mutasi OIVL ke buku besar
**File baru:** `internal/sap/stock.go`, `internal/sap/stock_test.go`. **Diubah:** `internal/sap/import.go` (field baru di `Importer`), `internal/sap/import_test.go` (fake SAP).

### API
```go
// StockMemo: ingatan proses untuk query yang sudah dipastikan dan waktu lookback terakhir per company.
// shortcut: di memori, satu instance server; pindah ke kolom DB bila kelak lebih dari satu instance.
type StockMemo struct {
    queryReady   map[uuid.UUID]bool
    lastLookback map[uuid.UUID]time.Time
}
func NewStockMemo() *StockMemo

type StockResult struct{ Fetched, Created, Skipped int; Halted string; Touched []string /* SKU */ }

// Importer mendapat field baru: Stock *StockMemo (nil diperlakukan sebagai memo kosong baru).
func (im Importer) syncStock(ctx context.Context, c *Client, company uuid.UUID, forceLookback bool) (StockResult, error)
```
Hanya dipanggil dari goroutine pekerja (T2b.4) dan dari run master (T2b.3), keduanya berurutan di goroutine yang sama, jadi **tidak perlu lock**; indeks unik menjadi jaring pengaman.

### Alur `syncStock`
1. **Pastikan query**: bila `!memo.queryReady[company]` → `c.EnsureSQLQuery(...)`, lalu set true.
2. **Reset saldo sekali**: bila `sap_stock_synced_at IS NULL` dan tidak ada ledger company dengan `sap_trans_seq IS NOT NULL` → `UPDATE warehouse_stocks SET on_hand=0, updated_at=now WHERE company_id=$1`. Saldo lalu dibangun ulang dari seluruh riwayat OIVL.
3. **Cursor**: `cursor = coalesce(max(sap_trans_seq),0)` ledger company. `lookback = forceLookback || memo.lastLookback[company]` kosong atau lebih tua dari `stockLookbackEvery` (bila lookback dipakai, set `lastLookback = now`). `from = lookback ? max(0, cursor-100) : cursor`.
4. **Known**: muat set `sap_trans_seq > from` milik company (untuk melewati baris yang sudah ada).
5. **Halaman** (maks 50): `RunSQLQuery(code, "lastTransSeq=<from>")`.
   - 404 (query terhapus di SAP) → set `queryReady=false`, `EnsureSQLQuery` lagi, ulangi sekali; 404 lagi → error `SQL Query EPOS_STOCK_MUTATION tidak ditemukan di SAP B1.`
   - Per baris: `Fetched++`; TransSeq sudah di known → `Skipped++`, lanjut.
   - **Master belum ada**: `LocCode` tidak cocok `warehouses.code` atau `ItemCode` tidak cocok `products.sku` (company yang sama; kosong = tidak ada) → set `Halted = "Mutasi stok SAP TransSeq <n> menunggu master data: warehouse <kode> belum ada di easyPOS"` (atau `item <kode> ...`) dan **berhenti**. Baris itu tidak dilewati, karena kalau dilewati saldo jadi bolong. Baris sebelumnya tetap tersimpan.
   - Selain itu `apply(row)` → `Created++` (atau `Skipped++` bila melanggar unik), tambahkan ke known, catat SKU ke `Touched` (unik).
   - Berhenti bila `!hasMore` atau halaman kosong; jika tidak, `from = TransSeq baris terakhir`.
6. Kembalikan hasil. Penulisan `sap_stock_synced_at`/`sap_stock_sync_error` dilakukan pemanggil (lihat T2b.3/T2b.4).

### `apply(row)`: satu transaksi per baris
- `qty = (InQty − OutQty)` sebagai `decimal`, dibulatkan 3 desimal. Baca dengan helper `num()`.
- `INSERT INTO warehouse_stocks (id uuidv7, company_id, warehouse_id, product_id, on_hand, created_at, updated_at) VALUES (..., qty, now, now) ON CONFLICT (warehouse_id, product_id) DO UPDATE SET on_hand = warehouse_stocks.on_hand + EXCLUDED.on_hand, updated_at = EXCLUDED.updated_at RETURNING on_hand` → `balance_after`.
- `INSERT INTO warehouse_stock_ledgers`: `id` UUIDv7, `type` dari pemetaan, `qty`, `balance_after`, `created_by` NULL, `created_at` = now UTC, `ref_type/ref_id` NULL, `sap_trans_seq` = TransSeq, `sap_trans_type` = TransType, `sap_doc_entry` = CreatedBy (NULL bila tidak ada), `sap_doc_num` = BASE_REF dipotong 20 rune (`cut`), `sap_doc_line` = DocLineNum, `doc_date` = DocDate bila berformat `YYYYMMDD` atau berawalan `YYYY-MM-DD` (pakai `day()` untuk yang kedua), selain itu NULL.
- Pelanggaran unik `(company_id, sap_trans_seq)` (pgconn 23505) → rollback transaksi baris itu, hitung `Skipped`, lanjut.
- Gangguan DB lain → kembalikan error.
- Tidak ada pemetaan ke dokumen easyPOS (`linkToEasyPosSale/Transfer/Adjustment` di Laravel) karena easyPOS-Go belum memposting dokumen ke SAP. Lihat "Di luar cakupan".

### Fake SAP (perluas `importSAP` di `import_test.go`)
Tangani sebelum percabangan generik berdasarkan segmen terakhir path:
- `GET SQLQueries('EPOS_STOCK_MUTATION')` → `{"SqlCode":..., "SqlText": f.sqlText}` atau 404 bila `f.sqlText == ""`.
- `POST SQLQueries` / `PATCH SQLQueries('...')` → simpan `SqlText`, catat hitungan `f.sqlWrites`.
- `POST .../List` → catat `ParamList` di `f.params`, kembalikan baris `f.oivl` dengan `TransSeq > N`, maks `f.pageSize` (default 200) baris, plus `"odata.nextLink":"x"` bila masih ada sisa. `f.listFail` (status) untuk simulasi 404/500.
Tambahkan `ItemWarehouseInfoCollection` ke item `A1` di fixture `Items` (field tambahan aman untuk tes lain).

### Tes (`stock_test.go`, memakai `newRig` + impor awal dulu agar master ada)
1. **Salin dan bangun ulang**: `warehouse_stocks` A1/WH1 berisi `on_hand=7` tanpa baris SAP → setelah sync on_hand = jumlah mutasi (bukan 7+…); `balance_after` berurutan; TransType 67 qty negatif → `transfer_out`; `sap_doc_num`, `doc_date`, `sap_doc_entry` terisi; qty pecahan `1.5` tepat (decimal).
2. **Per menit hemat**: sync kedua dengan memo yang sama → tidak ada GET/POST/PATCH `SQLQueries`, `ParamList` = `lastTransSeq=<cursor>` (tanpa lookback karena < 10 menit).
3. **Baris terlambat**: tambah baris TransSeq lebih kecil dari cursor, `forceLookback=true` → baris baru tersalin, baris lama `Skipped`, tidak ada dobel.
4. **Query terhapus**: List 404 sekali → POST SQLQueries lalu berhasil; 404 terus → error dengan pesan di atas.
5. **Paging**: `pageSize=2`, 5 baris → tiga panggilan List dengan `lastTransSeq` = TransSeq terakhir halaman sebelumnya; query lama berteks beda → tepat satu PATCH.
6. **Tertahan**: baris ke-2 punya ItemCode `ZZ` yang tidak ada → baris 1 tersimpan, baris 3 tidak, `Halted` menyebut TransSeq dan `item ZZ`. Sync berikutnya setelah item ada melanjutkan dari baris 2.
7. **Dobel di satu respons**: TransSeq sama dua kali → satu baris ledger.

**Selesai:** tes hijau. Commit `fase-2b: salin mutasi stok OIVL`.

---

## T2b.3 Saldo SAP (OITW) dan langkah stok di run master
**File:** `internal/sap/stock.go`, `internal/sap/import.go`, `internal/sap/stock_test.go`.

### `storeBalances(ctx, company, productID uuid.UUID, warehouses map[string]uuid.UUID, infos []map[string]any, checkedAt time.Time) (outcome string, err error)`
Untuk setiap info di `ItemWarehouseInfoCollection` dengan `WarehouseCode` yang dikenal (yang tidak dikenal dilewati):
upsert `warehouse_stocks` (baris baru: `on_hand` 0) dengan `committed = Committed`, `on_order = Ordered`, `sap_on_hand = InStock`, `sap_checked_at = checkedAt`. **`on_hand` tidak disentuh.** Hasil per item: `created` bila ada baris baru, selain itu `updated` bila salah satu dari tiga nilai berubah, selain itu `unchanged`; tanpa gudang yang cocok → `skipped`.

### Rekonsiliasi segera setelah sync per menit
`refreshTouched(ctx, c, company, skus)`: per 20 SKU, `c.Each("Items", {$select: "ItemCode,ItemWarehouseInfoCollection", $filter: "ItemCode eq 'A' or ItemCode eq 'B' ..."})` (kutip lewat `quote()`), lalu `storeBalances`. Error hanya di-log (`Warn`), tidak menggagalkan sync, karena run master berikutnya merekonsiliasi lagi.

### Dua objek baru di run master
Tambahkan di akhir `objects` (`import.go`): `{"stock_mutation", "Mutasi Stok", "OIVL"}` lalu `{"warehouse_stock", "Saldo Stok SAP (rekonsiliasi)", "OITW"}`. Keduanya dijalankan di `importAll` **setelah** loop `steps()`, berurutan.

**`stock_mutation`** (`s.stockStep()`):
- `checkCancelled`, status `running`, `save`.
- `syncStock(ctx, s.client, s.company, forceLookback=true)`.
- Error (mis. timeout List) → status `failed`, tulis `sap_stock_sync_error` (dipotong 500 rune), lalu **ganti sesi**: `Logout` lalu `Login` ulang pada klien yang sama. Bila login ulang gagal, kembalikan error (run gagal). Selain itu **run tidak gagal**.
- Sukses → progres `fetched/created/skipped` (updated/unchanged 0); status `failed` bila `Halted` tidak kosong, selain itu `done`. Tulis `sap_stock_synced_at = now`, `sap_stock_sync_error = Halted` (NULL bila kosong).

**`warehouse_stock`**:
- Penuh bila run `initial`, `sap_last_synced_at` NULL, `sap_stock_reconciled_at` NULL, atau lebih tua dari 24 jam: satu `s.each` atas `Items` dengan `$select=ItemCode,ItemWarehouseInfoCollection` tanpa filter.
- Selain itu delta: SKU yang punya ledger sesudah saldo SAP-nya terakhir dicek:
  ```sql
  SELECT DISTINCT p.sku FROM warehouse_stock_ledgers l JOIN products p ON p.id=l.product_id
  LEFT JOIN warehouse_stocks w ON w.warehouse_id=l.warehouse_id AND w.product_id=l.product_id
  WHERE l.company_id=$1 AND (w.sap_checked_at IS NULL OR l.created_at > w.sap_checked_at)
  ```
  Panggil `s.each` sekali per 20 SKU (objek yang sama; hitungan bertambah). Tanpa SKU → status `done`, tanpa request ke SAP.
- Handler baris: SKU → product id (lewat `s.lookup`/cache yang ada); tidak dikenal → `skipped`; lalu `storeBalances`.
- Bila penuh dan run sukses, `finish()` juga menulis `sap_stock_reconciled_at = started` (simpan flag di `session`). Run gagal tidak menulisnya.

### Tes
1. Impor awal dengan OIVL dan OITW: ringkasan run punya `stock_mutation` dan `warehouse_stock` `done`; `sap_on_hand/committed/on_order` terisi; `on_hand` = jumlah mutasi, **bukan** `InStock`; `sap_stock_reconciled_at` terisi.
2. List 500 saat run delta → run tetap `success`, `stock_mutation` `failed`, `sap_stock_sync_error` terisi, `warehouse_stock` tetap jalan.
3. Delta < 24 jam: `fake.filter["Items"]` untuk OITW hanya memuat SKU yang bermutasi; tanpa mutasi baru → tidak ada panggilan Items untuk OITW; `sap_stock_reconciled_at` tidak berubah.
4. Delta dengan `sap_stock_reconciled_at` 25 jam lalu → rekonsiliasi penuh dan penanda diperbarui.
5. `refreshTouched`: setelah sync, `sap_on_hand` item yang bermutasi diperbarui; error Items tidak menggagalkan sync.
6. Batal saat langkah stok → status `pending` seperti objek lain.

**Selesai:** tes lama dan baru hijau. Commit `fase-2b: rekonsiliasi saldo OITW di run SAP`.

---

## T2b.4 Sinkronisasi stok per menit di pekerja
**File:** `internal/sap/worker.go`, `internal/sap/stock.go`, `internal/sap/runs.go`, `web/src/backoffice/pages/sapImport.tsx`, `sapImportLogic.ts`, tesnya.

### Pekerja
`StartWorker` membuat `NewStockMemo()` dan memasangnya di `Importer`. Dalam loop, **setelah** antrean run dan `safePush`, panggil `im.safeStock(ctx)` (dengan `recover` seperti `safePush`). Ticker 1 menit yang ada sudah cukup.

`(im Importer) StockTick(ctx) error`, diekspor untuk tes:
- Company yang memenuhi: `sap_enabled`, konfigurasi lengkap (sama dengan `Schedule`), `sap_auto_sync`, `sap_initial_imported_at IS NOT NULL`, dan **tidak ada** `sap_sync_runs` `queued`/`running` (run master sudah menyalin mutasi).
- Per company: `LoadConfig` → `New` → `Login` → `syncStock(forceLookback=false)` → `refreshTouched` → `Logout` (selalu, dengan context 10 detik tanpa cancel seperti `Run`).
- Sukses: `sap_stock_synced_at = now`, `sap_stock_sync_error = Halted` atau NULL.
- Error (login gagal, query timeout, dll.): `sap_stock_sync_error` = pesan (≤ 500 rune), `sap_stock_synced_at` tidak berubah, log `Error`, lanjut ke company berikutnya. Tidak ada retry di dalam tick; menit berikutnya mencoba lagi.
- **Tertahan (`Halted`)**: antrekan run delta `trigger='stock'` bila tidak ada `sap_sync_runs` company itu yang `created_at` > now − 10 menit (status apa pun). Pakai `INSERT ... ON CONFLICT DO NOTHING` seperti `Schedule` (indeks `sap_sync_runs_active` menahan balapan). Lalu `Wake` tidak perlu karena loop berikutnya mengambilnya.

### Tampilan
`GET /api/admin/sap/runs` menambah `stock_synced_at` dan `stock_sync_error`. Halaman Impor Data menampilkan "Sinkronisasi stok terakhir: <waktu zona company>" dan, bila ada error, kotak peringatan berisi pesannya (token `--warn`/`--danger`, bukan hijau; light dan dark). Label objek baru datang dari server, jadi tidak perlu diubah di frontend.

### Tes
1. `StockTick` sebelum impor awal, saat `sap_auto_sync=false`, atau saat ada run `queued` → tidak ada request List.
2. Tertahan → satu run `delta` `trigger='stock'` `queued`; tick kedua dalam 10 menit tidak menambah run.
3. Login gagal (fake 500 di Login) → `sap_stock_sync_error` terisi, `sap_stock_synced_at` tetap.
4. `TestWorker` yang ada tetap hijau. Tes frontend: info sinkron stok dan peringatan error tampil (`sapImportLogic.test.ts` atau tes komponen yang ada).

**Selesai:** commit `fase-2b: sinkronisasi stok per menit`.

---

## T2b.5 Halaman Saldo Stok dan Mutasi (baca saja)
**File baru:** `internal/stock/stock.go` (handler, `Mount(b *crud.Binder, r chi.Router)` meniru `sap.Mount`), `internal/stock/stock_test.go`, `web/src/backoffice/pages/stock.tsx`, `web/src/backoffice/pages/stockLogic.ts` + `.test.ts`. **Diubah:** router di `internal/httpapi` (pasang `stock.Mount`), `internal/identity/access.go` (`MenuRoutes` + `admin.stock.index`), `web/src/backoffice/menu.ts` (item pertama grup Stok: "Saldo Stok", path `/stock`, key `admin.stock.index`), routing di `web/src/backoffice/App.tsx`.

Ini bukan resource CRUD (gabungan baca), jadi handler manual kecil memakai `b.Ctx(r)`, `httpx.JSON`, `crud.WriteErr`.

### Akses dan gerai
- Route key `admin.stock.index` (daftar) dan `admin.stock.mutations` (riwayat). Hanya GET. Owner dan store_manager boleh; kasir 403 (sudah oleh `Allows`).
- **Gerai**: Owner memilih lewat `?store_id=`; default = gerai user bila ada, selain itu gerai pertama urut `code`. store_manager **selalu** gerai miliknya; `store_id` lain diabaikan. Gudang = `stores.warehouse_id`; tanpa gudang → `data: []` dan `warehouse: null`, UI menampilkan "Gerai ini belum terhubung ke gudang."

### `GET /api/admin/stock?store_id=&q=&page=`
Produk company dengan `track_stock = true`, cari `sku`/`name` (ILIKE), urut `sku`, 50 per halaman (bentuk meta paging sama dengan daftar crud). Kolom per baris: `product_id`, `sku`, `name`, `unit` (kode satuan dasar), `on_hand`, `committed`, `on_order` (0 bila tidak ada baris `warehouse_stocks`), `sap_on_hand` (null bila belum pernah dicek), `sap_checked_at`, `difference` = `on_hand − sap_on_hand` (decimal, 3 desimal; null bila `sap_on_hand` null). Angka dikirim sebagai string decimal. Respons juga memuat `store` dan `warehouse` (id, kode, nama) serta daftar gerai untuk pemilih (Owner saja).

### `GET /api/admin/stock/{product}/mutations?store_id=&page=`
Produk harus milik company (lain → 404). Header: `on_hand`, `sap_on_hand`, `sap_checked_at`. Baris ledger gudang gerai untuk produk itu, urut `sap_trans_seq DESC NULLS FIRST, created_at DESC`, 20 per halaman: `doc_date`, `created_at`, `type`, `qty`, `balance_after`, `sap_trans_type`, `sap_doc_num`.

### UI
- Tabel: SKU, Nama, Satuan, Saldo, Committed, On Order, Saldo SAP ("-" bila null), Selisih (tanda `+` bila positif, kosong bila null, warna `--warn` bila ≠ 0, title "Saldo easyPOS berbeda dari saldo SAP B1 saat pengecekan terakhir"). Saldo negatif memakai warna `--danger`. Baris menuju halaman mutasi.
- Mutasi: Tanggal (`doc_date`, atau `created_at` di zona company), Tipe (label Indonesia), Dokumen SAP (`<nama TransType> <DocNum>` atau "-"), Qty, Saldo.
- `stockLogic.ts`: label tipe — `opening` Saldo awal, `sale` Penjualan, `sale_return` Retur penjualan, `adjustment` Penyesuaian, `transfer_out` Transfer keluar, `transfer_in` Transfer masuk, `purchase` Pembelian, `purchase_return` Retur pembelian, `goods_receipt` Penerimaan barang, `goods_issue` Pengeluaran barang, `production` Produksi, `sap_other` Lainnya (SAP). Nama dokumen SAP mengikuti `WarehouseStockLedger` Laravel: 13 A/R Invoice, 14 A/R Credit Memo, 15 Delivery, 16 Return, 18 A/P Invoice, 19 A/P Credit Memo, 20 Goods Receipt PO, 21 Goods Return, 59 Goods Receipt, 60 Goods Issue, 67 Inventory Transfer, 202 Production Order, 10000071 Inventory Posting, 310000001 Inventory Opening Balance; lainnya `TransType <n>`. Format selisih.
- Light dan dark, tanpa hijau, semua request lewat `shared/api.ts`.

### Tes
- Go: owner melihat gerai default dan bisa memilih gerai lain; store_manager dengan `store_id` gerai lain tetap mendapat gerainya; kasir 403; produk `track_stock=false` tidak muncul; `difference` null bila `sap_on_hand` null dan benar bila ada; produk company lain → 404; urutan mutasi.
- Frontend: label tipe, label dokumen, format selisih (`+0.5`, `-2`, kosong).

**Selesai:** commit `fase-2b: halaman saldo dan mutasi stok`.

---

## T2b.6 Laporan
`docs/tasks/fase-2b-laporan.md` (format seperti `fase-2-laporan.md`: Selesai, Beda dari Laravel, Verifikasi, Batas, Ditunda). Perbarui baris status di `CLAUDE.md` ("fase 2b ... selesai"). Commit `fase-2b: laporan`.

Beda dari Laravel yang sudah diketahui (cantumkan): memo query/lookback di memori proses, bukan cache; tanpa lock karena satu goroutine pekerja; halaman stok dipaginasi 50 dengan pencarian (Laravel memuat semua); bagian gudang in-transit belum ditampilkan.

---

## Di luar cakupan
- **Menautkan baris OIVL ke dokumen yang diposting easyPOS** (penjualan 13, retur 14, transfer 67, penyesuaian 59/60 lewat `CreatedBy` = DocEntry). Wajib ditambahkan di `syncStock` (sebelum `apply`) **bersamaan** dengan task posting dokumen itu di fase 3. Tanpa itu, mutasi dokumen easyPOS terhitung dua kali. Catat ini di laporan sebagai prasyarat fase 3.
- Penyesuaian, transfer, dan review stok (menu sudah ada, halaman `ComingSoon`); stok penjualan POS (`SaleStock`); buku `stock_ledger` lama dan halaman `admin.stock.ledger`.
- Bagian gudang in-transit (`?transit=1`) di halaman stok: menyusul bersama transfer.
- Cost/harga item (`avg_price`, `unit_cost`, `AvgStdPrice`): hanya di SAP.
- Advisory lock untuk lebih dari satu instance server.

## Prasyarat di SAP (dicek Januar)
- `b1s_sqltable.conf` Service Layer mengizinkan tabel `OIVL`, dan user SAP boleh membuat/mengubah `SQLQueries`.
- Smoke test di SAP sungguhan: impor/delta menghasilkan `stock_mutation` `done`, saldo halaman Saldo Stok sama dengan SAP (selisih 0) untuk beberapa item, posting satu Goods Receipt di SAP lalu muncul di mutasi dalam ±1 menit.

## Pertanyaan untuk product owner
1. **Sinkron stok per menit ikut saklar "sinkronisasi otomatis"?** Laravel: ya. Bila `sap_auto_sync` dimatikan, stok hanya terbarui saat run manual. **Rekomendasi: ikuti Laravel.**
2. **Siapa yang melihat halaman Saldo Stok?** Laravel: Owner (semua gerai) dan Store Manager (gerainya). Kasir tidak. **Rekomendasi: ikuti Laravel.**
