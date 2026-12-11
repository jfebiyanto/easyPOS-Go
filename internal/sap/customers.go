package sap

import (
	"fmt"
	"strconv"
	"time"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
)

// Pelanggan yang dibuat di easyPOS dikirim sebagai BusinessPartner (port SapCustomerSync, FR-C7-01 s.d. 10).

// customerPushed: field pelanggan yang punya padanan di SAP.
var customerPushed = []string{"name", "phone", "email", "address", "customer_group_id"}

const noSeries = "Numbering series Business Partner Customer retail (UDF U_SOL_RETAIL = 'Y', otomatis, tidak dikunci) belum ada di SAP B1."

// MarkCustomer mengantrekan pelanggan manual bila integrasi aktif. Menyimpan ulang pelanggan yang
// gagal atau belum pernah sampai di SAP mengantrekannya (kembali).
func MarkCustomer(c *crud.Ctx, id string, merged, old crud.Record) error {
	changed := old == nil
	for _, f := range customerPushed {
		changed = changed || fmt.Sprint(old[f]) != fmt.Sprint(merged[f])
	}
	if active, err := Active(c.Ctx, c.Q, c.A.CompanyID); err != nil || !active {
		return err
	}
	_, err := c.Q.Exec(c.Ctx, `UPDATE customers SET sap_sync_status='pending', sap_sync_error=NULL
WHERE id=$1::uuid AND source='manual' AND ($2 OR sap_synced_at IS NULL OR sap_sync_status='failed')`, id, changed)
	return err
}

func (s *session) sendCustomer(p pending) error {
	var phone, email, address, group string
	err := s.Pool.QueryRow(s.ctx, `SELECT coalesce(c.phone,''), coalesce(c.email,''), coalesce(c.address,''), coalesce(g.code,'')
FROM customers c LEFT JOIN customer_groups g ON g.id=c.customer_group_id AND g.source='sap' WHERE c.id=$1`, p.id).Scan(&phone, &email, &address, &group)
	if err != nil {
		return err
	}
	body := map[string]any{"CardName": cut(p.name, 100), "Cellular": phone, "EmailAddress": email, "Address": cut(address, 100)}
	if n, err := strconv.Atoi(group); err == nil {
		body["GroupCode"] = n
	}
	cardCode := p.code
	if p.op == "create" {
		// cari dulu lewat penanda easyPOS agar pengiriman ulang tidak membuat BP kedua
		row, err := s.first("BusinessPartners", "U_SOL_TRKY eq "+quote(p.id.String()))
		if err != nil {
			return err
		}
		if cardCode = str(row["CardCode"]); cardCode == "" {
			if cardCode, err = s.createPartner(p, body); err != nil {
				return err
			}
			return s.linkCustomer(p, cardCode)
		}
	}
	if err := s.client.Update(s.ctx, "BusinessPartners("+pathKey(cardCode)+")", body); err != nil {
		return err
	}
	return s.linkCustomer(p, cardCode)
}

func (s *session) createPartner(p pending, body map[string]any) (string, error) {
	res, err := s.client.Create(s.ctx, "SeriesService_GetDocumentSeries",
		map[string]any{"DocumentTypeParams": map[string]string{"Document": "2", "DocumentSubType": "C"}})
	if err != nil {
		return "", err
	}
	var series any
	for _, row := range list(res["value"]) {
		if str(row["U_SOL_RETAIL"]) == "Y" && str(row["IsManual"]) == "tNO" && str(row["Locked"]) != "tYES" {
			series = row["Series"]
			break
		}
	}
	if series == nil {
		return "", refused(noSeries)
	}
	for k, v := range body {
		if v == "" {
			delete(body, k)
		}
	}
	body["CardType"], body["Series"] = "cCustomer", series
	body["U_SOL_RETAIL"], body["U_SOL_FRST"], body["U_SOL_TRKY"] = "N", "Y", p.id.String()
	created, err := s.client.Create(s.ctx, "BusinessPartners", body)
	if err != nil {
		return "", err
	}
	if code := str(created["CardCode"]); code != "" {
		return code, nil
	}
	return "", refused("SAP tidak mengembalikan CardCode.")
}

// linkCustomer menyimpan CardCode sebagai kode pelanggan; setelah ini perubahan dikirim sebagai PATCH.
func (s *session) linkCustomer(p pending, cardCode string) error {
	var taken bool
	if err := s.Pool.QueryRow(s.ctx, "SELECT EXISTS(SELECT 1 FROM customers WHERE company_id=$1 AND code=$2 AND id<>$3)", s.company, cardCode, p.id).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return refused("CardCode " + cardCode + " dari SAP sudah dipakai pelanggan lain di easyPOS.")
	}
	_, err := s.Pool.Exec(s.ctx, "UPDATE customers SET code=$2, sap_synced_at=$3 WHERE id=$1", p.id, cardCode, time.Now().UTC())
	return err
}
