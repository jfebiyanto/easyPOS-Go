package sap_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// writeSAP: server tiruan yang menyimpan satu item dan mencatat penulisan.
type writeSAP struct {
	writes []string
	reject bool
	down   bool
}

func (f *writeSAP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path[strings.LastIndex(r.URL.Path, "/v1/")+4:]
	reply := func(code int, body string) { w.WriteHeader(code); _, _ = w.Write([]byte(body)) }
	switch {
	case path == "Login" || path == "Logout":
		reply(200, `{}`)
	case f.down:
		reply(502, `{}`)
	case r.Method == http.MethodGet && path == "Items('A1')":
		reply(200, `{"ItemCode":"A1","ItemName":"Air","ItemsGroupCode":100,"Manufacturer":-1,"SalesUnit":"PCS","InventoryItem":"tYES","Valid":"tYES","Frozen":"tNO","ManageBatchNumbers":"tNO","ManageSerialNumbers":"tNO"}`)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "Items("):
		reply(404, `{}`)
	case r.Method == http.MethodGet:
		reply(200, `{"value":[]}`)
	default:
		b, _ := io.ReadAll(r.Body)
		f.writes = append(f.writes, r.Method+" "+path+" "+string(b))
		if f.reject {
			reply(400, `{"error":{"message":{"value":"sudah ada transaksi"}}}`)
			return
		}
		out, _ := json.Marshal(map[string]any{"Number": 205, "Code": 7, "AbsEntry": 3})
		reply(201, string(out))
	}
}

func TestPush(t *testing.T) {
	r := newRig(t)
	f := &writeSAP{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	r.exec("UPDATE company_details SET sap_endpoint_url=$1, sap_initial_imported_at=now()", srv.URL+"/b1s/v1")
	unit, group, item, fresh := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	r.exec("INSERT INTO units (id, company_id, code, name) VALUES ($1,$2,'PCS','Pcs')", unit, r.seed.Company)
	r.exec("INSERT INTO product_groups (id, company_id, code, name, sap_push_op, sap_push_status) VALUES ($1,$2,'BARU','Grup Baru','create','pending')", group, r.seed.Company)
	r.exec(`INSERT INTO products (id, company_id, product_group_id, unit_id, sku, name, sap_push_op, sap_push_status)
VALUES ($1,$2,$3,$4,'N1','Produk Baru','create','pending')`, fresh, r.seed.Company, group, unit)
	push := func() {
		t.Helper()
		f.writes = nil
		if err := r.imp.Push(context.Background()); err != nil {
			t.Log(err)
		}
	}

	f.down = true
	push()
	r.want("SELECT sap_push_status FROM product_groups", "pending")

	// baru: grup dulu (kode diganti nomor SAP), lalu produk memakai nomor itu
	f.down = false
	push()
	r.want("SELECT code||' '||sap_push_status FROM product_groups", "205 synced")
	r.want("SELECT sap_push_status FROM products WHERE sku='N1'", "synced")
	if len(f.writes) != 2 || !strings.HasPrefix(f.writes[0], "POST ItemGroups") || !strings.Contains(f.writes[1], `"ItemsGroupCode":205`) || !strings.Contains(f.writes[1], `"ItemCode":"N1"`) {
		t.Fatalf("tulis: %q", f.writes)
	}

	// ubah: hanya field yang berbeda dari SAP
	r.exec("UPDATE product_groups SET code='100'")
	r.exec(`INSERT INTO products (id, company_id, product_group_id, unit_id, sku, name, sap_push_op, sap_push_status)
VALUES ($1,$2,$3,$4,'A1','Air Mineral','update','pending')`, item, r.seed.Company, group, unit)
	push()
	if len(f.writes) != 1 || f.writes[0] != `PATCH Items('A1') {"ItemName":"Air Mineral"}` {
		t.Fatalf("patch: %q", f.writes)
	}

	// ditolak SAP: nilai kembali mengikuti SAP
	f.reject = true
	r.exec("UPDATE products SET track_stock=false, sap_push_status='pending' WHERE sku='A1'")
	push()
	r.want("SELECT name||' '||track_stock||' '||sap_push_status FROM products WHERE sku='A1'", "Air true failed")
	r.want("SELECT sap_push_error LIKE 'Ditolak SAP%sudah ada transaksi%' FROM products WHERE sku='A1'", "true")
}
