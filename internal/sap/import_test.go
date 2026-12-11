package sap_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jfebiyanto/easyPOS-Go/internal/platform/secret"
	"github.com/jfebiyanto/easyPOS-Go/internal/sap"
	"github.com/jfebiyanto/easyPOS-Go/internal/testutil"
)

var fixtures = map[string]string{
	"VatGroups": `[{"Code":"PPN12","Name":"PPN 12%","Category":"bovcOutputTax","Inactive":"tNO","VatGroups_Lines":[
		{"Effectivefrom":"2020-01-01T00:00:00Z","Rate":11},{"Effectivefrom":"2025-01-01T00:00:00Z","Rate":12},{"Effectivefrom":"2999-01-01T00:00:00Z","Rate":99}]},
		{"Code":"VATIN","Name":"Masukan","Category":"bovcInputTax"}]`,
	"Warehouses": `[{"WarehouseCode":"WH1","WarehouseName":"Gudang Retail","U_SOL_RETAIL":"Y","U_SOL_PRFC":"PC1","U_SOL_CASH_ACC":"1101"},
		{"WarehouseCode":"TR","WarehouseName":"Transit","U_SOL_RETAIL":"Y","U_SOL_ITWH":"Y"},{"WarehouseCode":""}]`,
	"CreditCards":           `[{"CreditCardCode":1,"CreditCardName":"QRIS","GLAccount":"1102"}]`,
	"ItemGroups":            `[{"Number":100,"GroupName":"Minuman"}]`,
	"Manufacturers":         `[{"Code":5,"ManufacturerName":"Merek A"}]`,
	"UnitOfMeasurements":    `[{"Code":"PCS","Name":"Pcs"}]`,
	"BusinessPartnerGroups": `[{"Code":10,"Name":"Umum SAP"}]`,
	"BusinessPartners": `[{"CardCode":"C1","CardName":"Ritel","GroupCode":10,"Cellular":"0811","U_SOL_RETAIL":"Y","Valid":"tYES","Frozen":"tNO","UpdateDate":"2026-11-01T00:00:00Z","UpdateTime":"10:00:00"},
		{"CardCode":"C2","CardName":"Bentrok","GroupCode":10,"Cellular":"","Phone1":"0811","EmailAddress":"","UpdateDate":"2026-11-02T00:00:00Z","UpdateTime":"09:30"}]`,
	"Items": `[{"ItemCode":"A1","ItemName":"Air","ItemsGroupCode":100,"Manufacturer":5,"SalesUnit":"PCS","BarCode":"899","InventoryItem":"tYES","ManageBatchNumbers":"tYES","UpdateDate":"2026-11-03T00:00:00Z","UpdateTime":"08:00:00",
		"ItemPrices":[{"PriceList":3,"Price":9000},{"PriceList":2,"Price":5000.5},{"PriceList":1,"Price":100}],
		"ItemWarehouseInfoCollection":[{"WarehouseCode":"WH1","InStock":10,"Committed":2,"Ordered":3}]},
		{"ItemCode":"A2","ItemName":"Jasa","ItemsGroupCode":999,"Manufacturer":-1,"InventoryUOM":"JAM","BarCode":"899","InventoryItem":"tNO","Frozen":"tYES","ItemPrices":[{"PriceList":2,"Price":0}]},
		{"ItemCode":""}]`,
	"SpecialPrices": `[]`, "EnhancedDiscountGroups": `[]`,
	"PriceLists": `[{"PriceListNo":1,"PriceListName":"Beli"},{"PriceListNo":3,"PriceListName":"Retail B","U_SOL_RETAIL":"Y"},{"PriceListNo":2,"PriceListName":"Retail A","U_SOL_RETAIL":"Y"}]`,
}

type importSAP struct {
	mu     sync.Mutex
	fail   string            // resource yang dijawab 500
	before func(string)      // dipanggil sebelum menjawab resource
	rows   map[string]string // pengganti fixture
	filter map[string][]string
	logins int
	url    string

	// SQL Query mutasi stok
	sqlText            string // kosong = query belum ada
	sqlGets, sqlWrites int
	oivl               []map[string]any
	pageSize, listFail int
	params             []string
	onList             func() // sebelum menjawab List
}

func newImportSAP(t *testing.T) *importSAP {
	f := &importSAP{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if name == "Login" || name == "Logout" {
			if name == "Login" {
				f.logins++
				if f.fail == "Login" {
					w.WriteHeader(500)
					return
				}
			}
			_, _ = w.Write([]byte(`{}`))
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.before != nil {
			f.before(name)
		}
		if strings.Contains(r.URL.Path, "/SQLQueries") {
			f.sqlQuery(w, r, name)
			return
		}
		if name == f.fail {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"message":{"value":"SAP sibuk"}}}`))
			return
		}
		if f.filter != nil {
			f.filter[name] = append(f.filter[name], r.URL.Query().Get("$filter"))
		}
		rows, ok := f.rows[name]
		if !ok {
			rows, ok = fixtures[name]
		}
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": json.RawMessage(rows)})
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL + "/b1s/v1"
	return f
}

func (f *importSAP) sqlQuery(w http.ResponseWriter, r *http.Request, name string) {
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	switch {
	case name == "List":
		f.params = append(f.params, in["ParamList"])
		if f.onList != nil {
			f.onList()
		}
		if f.listFail != 0 {
			w.WriteHeader(f.listFail)
			return
		}
		from, _ := strconv.Atoi(strings.TrimPrefix(in["ParamList"], "lastTransSeq="))
		rows := []map[string]any{}
		for _, row := range f.oivl {
			if row["TransSeq"].(int) > from {
				rows = append(rows, row)
			}
		}
		slices.SortStableFunc(rows, func(a, b map[string]any) int { return a["TransSeq"].(int) - b["TransSeq"].(int) })
		out := map[string]any{"value": rows}
		if size := cmp.Or(f.pageSize, 200); len(rows) > size {
			out["value"], out["odata.nextLink"] = rows[:size], "x"
		}
		_ = json.NewEncoder(w).Encode(out)
	case r.Method == http.MethodGet:
		f.sqlGets++
		if f.sqlText == "" {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"SqlCode": "EPOS_STOCK_MUTATION", "SqlText": f.sqlText})
	default:
		f.sqlWrites++
		f.sqlText = in["SqlText"]
		_, _ = w.Write([]byte(`{}`))
	}
}

type rig struct {
	t    *testing.T
	pool *pgxpool.Pool
	seed testutil.Seed
	key  []byte
	log  *bytes.Buffer
	imp  sap.Importer
	fake *importSAP
}

func newRig(t *testing.T) *rig {
	pool, _, seed := testutil.NewDB(t)
	r := &rig{t: t, pool: pool, seed: seed, key: []byte(strings.Repeat("k", 32)), log: &bytes.Buffer{}, fake: newImportSAP(t)}
	sealed, err := secret.Seal(r.key, "pw")
	if err != nil {
		t.Fatal(err)
	}
	r.exec("UPDATE company_details SET sap_enabled=true, sap_endpoint_url=$1, sap_db_name='DB', sap_username='u', sap_password=$2", r.fake.url, sealed)
	r.imp = sap.Importer{Pool: pool, Key: r.key, Log: slog.New(slog.NewTextHandler(r.log, nil))}
	return r
}

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(context.Background(), q, args...); err != nil {
		r.t.Fatal(err)
	}
}

// one mengembalikan satu nilai teks hasil query.
func (r *rig) one(q string, args ...any) string {
	r.t.Helper()
	var s string
	if err := r.pool.QueryRow(context.Background(), "SELECT coalesce(("+q+")::text,'<null>')", args...).Scan(&s); err != nil {
		r.t.Fatalf("%s: %v", q, err)
	}
	return s
}

func (r *rig) want(q, expected string) {
	r.t.Helper()
	if got := r.one(q); got != expected {
		r.t.Errorf("%s = %q, want %q", q, got, expected)
	}
}

func (r *rig) queue() uuid.UUID {
	r.t.Helper()
	id, _ := uuid.NewV7()
	now := time.Now().UTC()
	r.exec(`INSERT INTO sap_sync_runs (id, company_id, mode, trigger, status, created_at, updated_at) VALUES ($1,$2,'initial','manual','queued',$3,$3)`, id, r.seed.Company, now)
	return id
}

func (r *rig) run() uuid.UUID {
	r.t.Helper()
	id := r.queue()
	r.exec("UPDATE sap_sync_runs SET status='running' WHERE id=$1", id)
	if err := r.imp.Run(context.Background(), id); err != nil {
		r.t.Log(err)
	}
	return id
}

func TestImportInitial(t *testing.T) {
	r := newRig(t)
	// Tax Group manual berkode sama diambil alih SAP, tarif company ikut
	r.exec(`INSERT INTO tax_groups (id, company_id, code, name, rate) VALUES ($1,$2,'PPN12','Manual',5)`, uuid.New(), r.seed.Company)
	r.exec("UPDATE company_details SET tax_group_id=(SELECT id FROM tax_groups)")
	r.run()
	r.want("SELECT status||' '||coalesce(error,'') FROM sap_sync_runs", "success ")
	r.want("SELECT ppn_rate::float8 FROM company_details", "12")
	r.want("SELECT summary->'tax_group'->>'updated' FROM sap_sync_runs", "1")
	r.want("SELECT code||' '||rate::float8||' '||source||' '||effective_from FROM tax_groups", "PPN12 12 sap 2025-01-01")
	r.want("SELECT string_agg(code||':'||is_retail||':'||is_transit||':'||coalesce(cash_account,'-'), ' ' ORDER BY code) FROM warehouses", "TR:false:true:- WH1:true:false:1101")
	r.want("SELECT code||' '||gl_account FROM credit_cards", "1 1102")
	r.want("SELECT source FROM customer_groups WHERE code='10'", "sap")
	// telepon bentrok: baris tetap masuk tanpa telepon; retail selalu non-member
	r.want("SELECT string_agg(code||':'||coalesce(phone,'-')||':'||is_retail||':'||is_member||':'||source, ' ' ORDER BY code) FROM customers", "C1:0811:true:false:sap C2:-:false:true:sap")
	r.want(`SELECT string_agg(p.sku||':'||g.code||':'||u.code||':'||coalesce(b.code,'-')||':'||coalesce(p.barcode,'-')||':'||p.manage_by||':'||p.track_stock||':'||p.is_active||':'||p.base_price::float8, ' ' ORDER BY p.sku)
FROM products p JOIN product_groups g ON g.id=p.product_group_id JOIN units u ON u.id=p.unit_id LEFT JOIN brands b ON b.id=p.brand_id`,
		"A1:100:PCS:5:899:batch:true:true:5000.5 A2:SAP-DEFAULT:JAM:-:-:none:false:false:0")
	r.want("SELECT string_agg(code, ' ' ORDER BY code) FROM price_lists", "2 3")
	r.want("SELECT string_agg(l.code||':'||i.price::float8, ' ' ORDER BY l.code) FROM price_list_items i JOIN price_lists l ON l.id=i.price_list_id", "2:5000.5 3:9000")
	r.want("SELECT sap_initial_imported_at IS NOT NULL AND sap_last_synced_at IS NOT NULL FROM company_details", "true")
	r.want("SELECT sap_sync_watermarks->>'items' FROM company_details", "2026-11-03 08:00:00")
	r.want("SELECT sap_sync_watermarks->>'business_partners' FROM company_details", "2026-11-02 09:30:00")
	r.want("SELECT concat_ws(' ', summary->'item_master'->>'status', summary->'item_master'->>'fetched', summary->'item_master'->>'created', summary->'item_master'->>'skipped') FROM sap_sync_runs", "done 3 2 1")
	if log := r.log.String(); !strings.Contains(log, "kode kosong") || !strings.Contains(log, "barcode") {
		t.Errorf("alasan harus dicatat: %s", log)
	}
}

func TestImportUlangSetelahGagal(t *testing.T) {
	r := newRig(t)
	r.fake.fail = "Items"
	first := r.run()
	r.want("SELECT status FROM sap_sync_runs", "failed")
	r.want("SELECT error LIKE '%SAP sibuk%' FROM sap_sync_runs", "true")
	r.want("SELECT concat_ws(' ', summary->'customer'->>'status', summary->'item_master'->>'status', summary->'price_list'->>'status') FROM sap_sync_runs", "done failed pending")
	r.want("SELECT sap_initial_imported_at IS NULL AND sap_sync_watermarks IS NULL FROM company_details", "true")

	r.fake.fail = ""
	r.exec("UPDATE sap_sync_runs SET created_at=created_at - interval '1 minute' WHERE id=$1", first)
	second := r.run()
	r.want("SELECT status FROM sap_sync_runs ORDER BY created_at DESC LIMIT 1", "success")
	if got := r.one("SELECT concat_ws(' ', summary->'warehouse'->>'created', summary->'warehouse'->>'skipped', summary->'item_master'->>'created') FROM sap_sync_runs WHERE id=$1", second); got != "0 3 2" {
		t.Errorf("ulang: %s", got)
	}
	r.want("SELECT count(*) FROM warehouses", "2")
	r.want("SELECT g.code FROM products p JOIN product_groups g ON g.id=p.product_group_id WHERE sku='A1'", "100")
}

func TestImportBatal(t *testing.T) {
	r := newRig(t)
	r.fake.before = func(name string) {
		if name == "ItemGroups" {
			r.exec("UPDATE sap_sync_runs SET status='cancelled', error='Dibatalkan.'")
		}
	}
	r.run()
	r.want("SELECT status||' '||error FROM sap_sync_runs", "cancelled Dibatalkan.")
	r.want("SELECT count(*) FROM products", "0")
	r.want("SELECT sap_initial_imported_at IS NULL FROM company_details", "true")
}

func TestWorker(t *testing.T) {
	r := newRig(t)
	stale := r.queue()
	r.exec("UPDATE sap_sync_runs SET status='running' WHERE id=$1", stale)
	ctx, cancel := context.WithCancel(context.Background())
	w := sap.StartWorker(ctx, r.pool, r.key, r.imp.Log)
	defer func() { cancel(); w.Wait() }()
	wait := func(q, expected string) {
		t.Helper()
		for range 200 {
			if r.one(q) == expected {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		r.want(q, expected)
	}
	wait("SELECT status||' '||error FROM sap_sync_runs", "failed terhenti karena server dimulai ulang")
	id := r.queue()
	w.Wake()
	wait("SELECT status FROM sap_sync_runs WHERE id='"+id.String()+"'", "success")
}

func (r *rig) delta() {
	r.t.Helper()
	r.exec("UPDATE sap_sync_runs SET created_at=created_at - interval '1 minute'")
	id := r.queue()
	r.exec("UPDATE sap_sync_runs SET status='running', mode='delta' WHERE id=$1", id)
	if err := r.imp.Run(context.Background(), id); err != nil {
		r.t.Log(err)
	}
}

const lastRun = " FROM sap_sync_runs ORDER BY created_at DESC LIMIT 1"

func TestDelta(t *testing.T) {
	r := newRig(t)
	r.run()
	stamp := r.one("SELECT string_agg(updated_at::text, ',' ORDER BY id) FROM products")
	r.exec("UPDATE products SET updated_at='2000-01-01'")
	r.exec("UPDATE price_list_items SET updated_at='2000-01-01'")
	r.fake.filter = map[string][]string{}
	r.delta()
	r.want("SELECT status"+lastRun, "success")
	// tanpa perubahan di SAP tidak ada yang ditulis
	r.want("SELECT string_agg(concat_ws(':', key, value->>'created', value->>'updated'), ' ' ORDER BY key) FILTER (WHERE value->>'created'<>'0' OR value->>'updated'<>'0') FROM (SELECT summary"+lastRun+") s, json_each(s.summary)", "<null>")
	r.want("SELECT count(*) FROM products WHERE updated_at<>'2000-01-01'", "0")
	if stamp == "" {
		t.Fatal("produk tidak terimpor")
	}
	want := "UpdateDate gt '2026-11-03' or (UpdateDate eq '2026-11-03' and UpdateTime ge '08:00:00')"
	if got := r.fake.filter["Items"]; len(got) != 2 || got[0] != want || got[1] != want {
		t.Errorf("filter Items: %q", got)
	}
	if got := r.fake.filter["BusinessPartners"]; len(got) != 1 || !strings.HasPrefix(got[0], "CardType eq 'cCustomer' and (UpdateDate gt '2026-11-02'") {
		t.Errorf("filter BusinessPartners: %q", got)
	}

	// perubahan: harga, nama; pelanggan manual tidak ditimpa; manage_by terkunci bila sudah ada batch
	r.exec("UPDATE customers SET source='manual', name='Lokal' WHERE code='C1'")
	r.exec("INSERT INTO product_batches (id, company_id, product_id, batch_number) SELECT $1, company_id, id, 'B1' FROM products WHERE sku='A1'", uuid.New())
	r.fake.rows = map[string]string{"Items": `[{"ItemCode":"A1","ItemName":"Air Baru","ItemsGroupCode":100,"SalesUnit":"PCS","ManageSerialNumbers":"tYES","UpdateDate":"2026-11-05T00:00:00Z","UpdateTime":"07:00:00",
		"ItemPrices":[{"PriceList":2,"Price":6000},{"PriceList":3,"Price":9000}]}]`}
	r.delta()
	r.want("SELECT name||' '||manage_by||' '||base_price::float8 FROM products WHERE sku='A1'", "Air Baru batch 6000")
	r.want("SELECT string_agg(l.code||':'||i.price::float8, ' ' ORDER BY l.code) FROM price_list_items i JOIN price_lists l ON l.id=i.price_list_id", "2:6000 3:9000")
	r.want("SELECT name||' '||source FROM customers WHERE code='C1'", "Lokal manual")
	r.want("SELECT sap_sync_watermarks->>'items' FROM company_details", "2026-11-05 07:00:00")

	// run gagal tidak memajukan penanda
	r.fake.rows["Items"] = `[{"ItemCode":"A1","ItemName":"X","UpdateDate":"2026-11-09T00:00:00Z"}]`
	r.fake.fail = "PriceLists"
	r.delta()
	r.want("SELECT status"+lastRun, "failed")
	r.want("SELECT sap_sync_watermarks->>'items' FROM company_details", "2026-11-05 07:00:00")
}

func TestSchedule(t *testing.T) {
	r := newRig(t)
	check := func(label, expected string) {
		t.Helper()
		if err := sap.Schedule(context.Background(), r.pool); err != nil {
			t.Fatal(err)
		}
		if got := r.one("SELECT count(*) FROM sap_sync_runs WHERE mode='delta'"); got != expected {
			t.Errorf("%s: %s run, want %s", label, got, expected)
		}
	}
	check("belum impor awal", "0")
	r.exec("UPDATE company_details SET sap_initial_imported_at=now() at time zone 'utc', sap_last_synced_at=now() at time zone 'utc', sap_sync_interval_minutes=30")
	check("interval belum lewat", "0")
	r.exec("UPDATE company_details SET sap_last_synced_at=sap_last_synced_at - interval '31 minutes', sap_auto_sync=false")
	check("otomatis dimatikan", "0")
	r.exec("UPDATE company_details SET sap_auto_sync=true")
	check("jatuh tempo", "1")
	check("masih antre", "1")
	r.exec("UPDATE sap_sync_runs SET status='failed'")
	check("gagal tidak diulang sebelum interval", "1")
	r.exec("UPDATE sap_sync_runs SET created_at=created_at - interval '31 minutes'")
	check("diulang setelah interval", "2")
}
