package httpapi_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func (e *env) one(q string, dest, arg any) {
	e.t.Helper()
	if err := e.pool.QueryRow(context.Background(), q, arg).Scan(dest); err != nil {
		e.t.Fatal(err)
	}
}

func TestCustomerGroups(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	mk := func(code string, over m) string {
		b := m{"code": code, "name": "Grup " + code}
		for k, v := range over {
			b[k] = v
		}
		return data(t, e.want(e.do("POST", "/api/customer-groups", owner, false, b), 201))["id"].(string)
	}
	get := func(id string) m {
		return data(t, e.want(e.do("GET", "/api/customer-groups/"+id, owner, false, nil), 200))
	}
	a, b := mk("A", m{"is_default": true}), mk("B", m{"is_default": true})
	if get(a)["is_default"] != false || get(b)["is_default"] != true || get(b)["source"] != "manual" {
		t.Fatal("default harus tunggal: B menggantikan A")
	}
	for field, body := range map[string]m{
		"code":       {"code": "A", "name": "dobel"},
		"name":       {"code": "Z"},
		"is_default": {"code": "Z", "name": "z", "is_default": true, "is_active": false},
	} {
		if r := e.do("POST", "/api/customer-groups", owner, false, body); r.Code != 422 || !errField(r, field) {
			t.Fatalf("%s: %d %v", field, r.Code, r.Body)
		}
	}

	e.want(e.do("DELETE", "/api/customer-groups/"+b, owner, false, nil), 409) // default
	cust := data(t, e.want(e.do("POST", "/api/customers", owner, false, m{"name": "Andi", "customer_group_id": a}), 201))["id"].(string)
	e.want(e.do("DELETE", "/api/customer-groups/"+a, owner, false, nil), 409) // dipakai
	e.want(e.do("DELETE", "/api/customers/"+cust, owner, false, nil), 204)

	// grup SAP: nama terkunci, penanda default tetap bisa diubah
	e.sql("UPDATE customer_groups SET source='sap' WHERE id=$1", a)
	e.want(e.do("PUT", "/api/customer-groups/"+a, owner, false, m{"name": "ubah"}), 409)
	e.want(e.do("PUT", "/api/customer-groups/"+a, owner, false, m{"code": "A", "name": "Grup A", "is_default": true, "is_active": true}), 200)
	e.want(e.do("PUT", "/api/customer-groups/"+b, owner, false, m{"is_default": true}), 200)
	e.want(e.do("DELETE", "/api/customer-groups/"+a, owner, false, nil), 409)
	e.sql("UPDATE customer_groups SET source='manual'")
	e.want(e.do("DELETE", "/api/customer-groups/"+a, owner, false, nil), 204)
}

func TestCustomers(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	grp := data(t, e.want(e.do("POST", "/api/customer-groups", owner, false, m{"code": "UMUM", "name": "Umum", "is_default": true}), 201))["id"].(string)

	d := data(t, e.want(e.do("POST", "/api/customers", owner, false, m{"name": "Budi", "customer_group_id": nil, "source": "sap"}), 201))
	id := d["id"].(string)
	if d["customer_group_id"] != grp || d["customer_group"].(m)["code"] != "UMUM" || d["code"] != "CR000001" || d["is_member"] != true || d["source"] != "manual" {
		t.Fatalf("default: %v", d)
	}
	var joined bool
	e.one("SELECT joined_at IS NOT NULL FROM customers WHERE id=$1", &joined, id)
	if !joined {
		t.Fatal("joined_at harus terisi")
	}
	// kode otomatis berurutan, melewati yang sudah diisi manual, dan tidak terbuang saat validasi gagal
	code := func(body m) any {
		return data(t, e.want(e.do("POST", "/api/customers", owner, false, body), 201))["code"]
	}
	if got := code(m{"name": "Manual", "code": "CR000002"}); got != "CR000002" {
		t.Fatalf("kode manual: %v", got)
	}
	e.want(e.do("POST", "/api/customers", owner, false, m{"name": "x", "email": "salah"}), 422)
	if got := code(m{"name": "Cici", "code": ""}); got != "CR000003" { // tanpa telepon boleh lebih dari satu
		t.Fatalf("kode otomatis: %v", got)
	}
	e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"code": "C1", "phone": "0811", "email": "budi@contoh.co.id"}), 200)

	for field, body := range map[string]m{
		"name":              {"phone": "1"},
		"code":              {"name": "x", "code": "C1"},
		"phone":             {"name": "x", "phone": "0811"},
		"email":             {"name": "x", "email": "salah"},
		"customer_group_id": {"name": "x", "customer_group_id": uuid.NewString()},
	} {
		if r := e.do("POST", "/api/customers", owner, false, body); r.Code != 422 || !errField(r, field) {
			t.Fatalf("%s: %d %v", field, r.Code, r.Body)
		}
	}
	if list := e.want(e.do("GET", "/api/customers?q=0811&customer_group_id="+grp, owner, false, nil), 200); len(list.Body["data"].([]any)) != 1 {
		t.Fatalf("cari telepon: %v", list.Body)
	}

	// pelanggan default gerai harus non-member dan aktif, lalu tidak bisa dijadikan member
	store := "/api/stores/" + e.seed.StoreA.String()
	e.sql("INSERT INTO currencies (id, company_id, code, symbol, created_at, updated_at) VALUES ($1,$2,'IDR','Rp',now(),now())", uuid.NewString(), e.seed.Company)
	body := func(cust string) m {
		return m{"pic_name": "PIC", "currency": "IDR", "default_customer_id": cust}
	}
	if r := e.do("PUT", store, owner, false, body(id)); r.Code != 422 || !errField(r, "default_customer_id") {
		t.Fatalf("member ditolak: %d %v", r.Code, r.Body)
	}
	e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"is_member": false}), 200)
	e.want(e.do("PUT", store, owner, false, body(id)), 200)
	if got := data(t, e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"is_member": true}), 200)); got["is_member"] != false {
		t.Fatalf("default gerai harus tetap non-member: %v", got)
	}
	e.want(e.do("DELETE", "/api/customers/"+id, owner, false, nil), 409)
	e.sql("UPDATE stores SET default_customer_id=NULL")

	// pelanggan SAP: hanya penanda member yang bisa diubah
	e.sql("UPDATE customers SET source='sap' WHERE id=$1", id)
	e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"name": "ubah"}), 409)
	e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"name": "Budi", "is_member": true}), 200)
	e.want(e.do("DELETE", "/api/customers/"+id, owner, false, nil), 409)
	e.sql("UPDATE customers SET source='manual'")
	e.want(e.do("DELETE", "/api/customers/"+id, owner, false, nil), 204)
}

func TestPartnerAksesDanIsolasi(t *testing.T) {
	e := setup(t)
	owner, manager, cashier := e.bearer("owner"), e.bearer("manager"), e.bearer("cashier")
	other, _ := e.otherCompany()
	for path, table := range map[string]string{"customer-groups": "customer_groups", "customers": "customers"} {
		p := "/api/" + path
		e.want(e.do("GET", p, manager, false, nil), 200)
		e.want(e.do("POST", p, manager, false, m{}), 403)
		e.want(e.do("GET", p, cashier, false, nil), 403)
		e.want(e.do("GET", p, "", false, nil), 401)

		foreign := uuid.NewString()
		e.sql("INSERT INTO "+table+" (id, company_id, code, name, created_at, updated_at) VALUES ($1,$2,'F','Asing',now(),now())", foreign, other)
		e.want(e.do("GET", p+"/"+foreign, owner, false, nil), 404)
		e.want(e.do("PUT", p+"/"+foreign, owner, false, m{"name": "x"}), 404)
		e.want(e.do("DELETE", p+"/"+foreign, owner, false, nil), 404)
	}
}
