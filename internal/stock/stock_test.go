package stock_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/jfebiyanto/easyPOS-Go/internal/httpapi"
	"github.com/jfebiyanto/easyPOS-Go/internal/identity"
	"github.com/jfebiyanto/easyPOS-Go/internal/testutil"
)

type obj = map[string]any

func TestStock(t *testing.T) {
	pool, _, seed := testutil.NewDB(t)
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{Pool: pool, Identity: identity.New(pool), Loc: time.UTC, LoginLimit: 1000, StorageDir: t.TempDir()}))
	t.Cleanup(srv.Close)

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	whA, unit, group, p1, p2, p3, other, foreign := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec("INSERT INTO warehouses (id, company_id, code, name) VALUES ($1,$2,'WH1','Gudang 1')", whA, seed.Company)
	exec("UPDATE stores SET warehouse_id=$1 WHERE id=$2", whA, seed.StoreA)
	exec("INSERT INTO units (id, company_id, code, name) VALUES ($1,$2,'PCS','Pcs')", unit, seed.Company)
	exec("INSERT INTO product_groups (id, company_id, code, name) VALUES ($1,$2,'G','Grup')", group, seed.Company)
	exec("INSERT INTO company_details (id, name) VALUES ($1,'PT Lain')", other)
	product := func(id, company uuid.UUID, sku string, track bool) {
		exec("INSERT INTO products (id, company_id, product_group_id, unit_id, sku, name, track_stock) VALUES ($1,$2,$3,$4,$5,$5,$6)", id, company, group, unit, sku, track)
	}
	product(p1, seed.Company, "A1", true)
	product(p2, seed.Company, "B2", true)
	product(p3, seed.Company, "JASA", false)
	product(foreign, other, "X9", true)
	exec("INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand, sap_on_hand, sap_checked_at) VALUES ($1,$2,$3,$4,2.5,2,now())",
		uuid.New(), seed.Company, whA, p1)
	// Gerai B punya gudang dan data sendiri untuk p1; gerai C tanpa gudang.
	whB, storeC := uuid.New(), uuid.New()
	exec("INSERT INTO warehouses (id, company_id, code, name) VALUES ($1,$2,'WH2','Gudang 2')", whB, seed.Company)
	exec("UPDATE stores SET warehouse_id=$1 WHERE id=$2", whB, seed.StoreB)
	exec("INSERT INTO stores (id, company_id, code, name) VALUES ($1,$2,'CCC','Gerai C')", storeC, seed.Company)
	exec("INSERT INTO warehouse_stocks (id, company_id, warehouse_id, product_id, on_hand) VALUES ($1,$2,$3,$4,99)", uuid.New(), seed.Company, whB, p1)
	exec(`INSERT INTO warehouse_stock_ledgers (id, company_id, warehouse_id, product_id, type, qty, balance_after, created_at, sap_trans_seq, sap_doc_num)
VALUES ($1,$2,$3,$4,'sale',-1,99,now(),10,'gerai-b')`, uuid.New(), seed.Company, whB, p1)
	// gerai aktif owner (B) sengaja bukan yang pertama menurut kode
	exec("UPDATE users SET store_id=$1 WHERE id=$2", seed.StoreB, seed.Owner)
	// urutan: tanpa TransSeq dulu, lalu TransSeq menurun
	for _, l := range []struct {
		seq any
		num string
	}{{1, "lama"}, {nil, "lokal"}, {2, "baru"}} {
		exec(`INSERT INTO warehouse_stock_ledgers (id, company_id, warehouse_id, product_id, type, qty, balance_after, created_at, sap_trans_seq, sap_doc_num, doc_date)
VALUES ($1,$2,$3,$4,'sale',-1,1,now(),$5,$6,'2026-01-02')`, uuid.New(), seed.Company, whA, p1, l.seq, l.num)
	}

	get := func(token, path string, code int) obj {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body := obj{}
		_ = json.NewDecoder(res.Body).Decode(&body)
		if res.StatusCode != code {
			t.Fatalf("%s: %d, want %d: %v", path, res.StatusCode, code, body)
		}
		return body
	}
	login := func(user string) string {
		t.Helper()
		res, err := http.Post(srv.URL+"/api/auth/login", "application/json",
			strings.NewReader(fmt.Sprintf(`{"username":%q,"password":%q,"client":"api"}`, user, testutil.Password)))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body := obj{}
		_ = json.NewDecoder(res.Body).Decode(&body)
		return body["token"].(string)
	}
	owner, manager, cashier := login("owner"), login("manager"), login("cashier")
	code := func(b obj) any { return b["store"].(obj)["code"] }

	b := get(owner, "/api/stock", 200)
	if code(b) != "BBB" || b["data"].([]any)[0].(obj)["on_hand"] != "99.000" {
		t.Fatalf("default owner = gerai aktif: %v", b)
	}
	b = get(owner, "/api/stock?store_id="+seed.StoreA.String(), 200)
	rows := b["data"].([]any)
	if code(b) != "AAA" || len(b["stores"].([]any)) != 3 || len(rows) != 2 || b["meta"].(obj)["total"] != 2.0 {
		t.Fatalf("gerai A / track_stock: %v", b)
	}
	a, none := rows[0].(obj), rows[1].(obj)
	if a["on_hand"] != "2.500" || a["difference"] != "0.500" || a["unit"] != "PCS" || a["sap_on_hand"] != "2.000" {
		t.Fatalf("baris A1: %v", a)
	}
	if none["difference"] != nil || none["sap_on_hand"] != nil || none["on_hand"] != "0.000" {
		t.Fatalf("baris tanpa saldo: %v", none)
	}
	if rows := get(owner, "/api/stock?q=b2", 200)["data"].([]any); len(rows) != 1 {
		t.Fatalf("cari: %v", rows)
	}
	b = get(owner, "/api/stock?store_id="+storeC.String(), 200)
	if code(b) != "CCC" || b["warehouse"] != nil || len(b["data"].([]any)) != 0 {
		t.Fatalf("gerai tanpa gudang: %v", b)
	}
	b = get(manager, "/api/stock?store_id="+seed.StoreB.String(), 200)
	if code(b) != "AAA" || b["stores"] != nil {
		t.Fatalf("manager harus tetap gerainya: %v", b)
	}
	get(cashier, "/api/stock", 403)
	get(cashier, "/api/stock/"+p1.String()+"/mutations", 403)

	nums := func(b obj) string {
		var out []string
		for _, r := range b["data"].([]any) {
			out = append(out, r.(obj)["sap_doc_num"].(string))
		}
		return strings.Join(out, ",")
	}
	b = get(owner, "/api/stock/"+p1.String()+"/mutations?store_id="+seed.StoreB.String(), 200)
	if code(b) != "BBB" || nums(b) != "gerai-b" || b["product"].(obj)["on_hand"] != "99.000" {
		t.Fatalf("owner memilih gerai B: %v", b)
	}
	b = get(manager, "/api/stock/"+p1.String()+"/mutations?store_id="+seed.StoreB.String(), 200)
	if code(b) != "AAA" || nums(b) != "lokal,baru,lama" || b["product"].(obj)["on_hand"] != "2.500" || b["data"].([]any)[0].(obj)["doc_date"] != "2026-01-02" {
		t.Fatalf("mutasi: %v", b)
	}
	get(owner, "/api/stock/"+foreign.String()+"/mutations", 404)
	get(owner, "/api/stock/bukan-uuid/mutations", 404)
}
