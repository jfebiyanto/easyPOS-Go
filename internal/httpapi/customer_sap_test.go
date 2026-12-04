package httpapi_test

import "testing"

func TestPelangganSAPAktif(t *testing.T) {
	e := setup(t)
	owner := e.bearer("owner")
	manual := data(t, e.want(e.do("POST", "/api/customer-groups", owner, false, m{"code": "LOKAL", "name": "Lokal", "is_default": true}), 201))["id"].(string)
	sapGroup := data(t, e.want(e.do("POST", "/api/customer-groups", owner, false, m{"code": "102", "name": "Retail"}), 201))["id"].(string)
	e.sql("UPDATE customer_groups SET source='sap' WHERE id=$1", sapGroup)
	old := data(t, e.want(e.do("POST", "/api/customers", owner, false, m{"name": "Lama", "is_member": false}), 201))
	if old["sap_sync_status"] != nil {
		t.Fatalf("antrean saat SAP mati: %v", old)
	}
	oldID := old["id"].(string)

	e.sql("UPDATE company_details SET sap_enabled=true, sap_endpoint_url='http://sap', sap_db_name='d', sap_username='u', sap_password='x'")
	// grup manual ditolak dan tidak dipakai sebagai default
	if r := e.do("POST", "/api/customers", owner, false, m{"name": "A", "customer_group_id": manual}); r.Code != 422 || !errField(r, "customer_group_id") {
		t.Fatalf("grup manual: %d %v", r.Code, r.Body)
	}
	c := data(t, e.want(e.do("POST", "/api/customers", owner, false, m{"name": "Baru", "is_member": false}), 201))
	if c["customer_group_id"] != nil || c["sap_sync_status"] != "pending" {
		t.Fatalf("baru: %v", c)
	}
	if list := e.want(e.do("GET", "/api/customer-groups?source=sap", owner, false, nil), 200).Body["data"].([]any); len(list) != 1 {
		t.Fatalf("filter grup: %v", list)
	}
	// pelanggan lama (grup manual) tetap bisa disimpan; menyimpan ulang mengantrekannya
	if d := data(t, e.want(e.do("PUT", "/api/customers/"+oldID, owner, false, m{"name": "Lama"}), 200)); d["sap_sync_status"] != "pending" {
		t.Fatalf("simpan ulang: %v", d)
	}
	// sudah sampai di SAP: kode terkunci, field lokal tidak diantrekan, perubahan nama diantrekan
	id := c["id"].(string)
	e.sql("UPDATE customers SET code='CE1', sap_sync_status='synced', sap_synced_at=now() WHERE id=$1", id)
	if r := e.do("PUT", "/api/customers/"+id, owner, false, m{"code": "LAIN"}); r.Code != 422 || !errField(r, "code") {
		t.Fatalf("kode: %d %v", r.Code, r.Body)
	}
	if d := data(t, e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"code": "CE1", "is_member": false}), 200)); d["sap_sync_status"] != "synced" {
		t.Fatalf("field lokal: %v", d)
	}
	if d := data(t, e.want(e.do("PUT", "/api/customers/"+id, owner, false, m{"name": "Baru 2"}), 200)); d["sap_sync_status"] != "pending" {
		t.Fatalf("ubah: %v", d)
	}

	// default pelanggan gerai hanya pelanggan retail
	store := e.want(e.do("GET", "/api/stores", owner, false, nil), 200).Body["data"].([]any)[0].(map[string]any)["id"].(string)
	if r := e.do("PUT", "/api/stores/"+store, owner, false, m{"pic_name": "PIC", "default_customer_id": id}); r.Code != 422 || !errField(r, "default_customer_id") {
		t.Fatalf("bukan retail: %d %v", r.Code, r.Body)
	}
	e.sql("UPDATE customers SET is_retail=true WHERE id=$1", id)
	e.want(e.do("PUT", "/api/stores/"+store, owner, false, m{"pic_name": "PIC", "default_customer_id": id}), 200)
	if list := e.want(e.do("GET", "/api/customers?is_retail=true", owner, false, nil), 200).Body["data"].([]any); len(list) != 1 {
		t.Fatalf("filter retail: %v", list)
	}
}
