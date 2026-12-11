// Package stock: halaman baca Saldo Stok dan riwayat mutasi per produk.
package stock

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/identity"
	"github.com/jfebiyanto/easyPOS-Go/internal/platform/httpx"
)

type ref struct {
	ID   uuid.UUID `json:"id"`
	Code string    `json:"code"`
	Name string    `json:"name"`
}

// scope: gerai dan gudang yang sedang dilihat. Stores hanya diisi untuk Owner (pemilih gerai).
type scope struct {
	Store     *ref   `json:"store"`
	Warehouse *ref   `json:"warehouse"`
	Stores    []ref  `json:"stores,omitempty"`
	Timezone  string `json:"timezone"`
}

func (s scope) warehouseID() uuid.UUID {
	if s.Warehouse == nil {
		return uuid.Nil
	}
	return s.Warehouse.ID
}

type meta struct {
	Page     int `json:"page"`
	PerPage  int `json:"per_page"`
	Total    int `json:"total"`
	LastPage int `json:"last_page"`
}

func paging(r *http.Request, per int) meta {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	return meta{Page: min(max(page, 1), 1_000_000), PerPage: per, LastPage: 1}
}

func (m *meta) count(total int) { m.Total, m.LastPage = total, max(1, (total+m.PerPage-1)/m.PerPage) }

func (m meta) offset() int { return (m.Page - 1) * m.PerPage }

func Mount(b *crud.Binder, r chi.Router) {
	r.With(b.Route("admin.stock.index")).Get("/stock", handle(b, list))
	r.With(b.Route("admin.stock.mutations")).Get("/stock/{product}/mutations", handle(b, mutations))
}

func handle(b *crud.Binder, f func(*crud.Ctx, *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := f(b.Ctx(r), r)
		if err != nil {
			crud.WriteErr(w, err)
			return
		}
		httpx.JSON(w, 200, out)
	}
}

// loadScope: Owner boleh memilih gerai (?store_id=), default gerai aktifnya lalu urutan kode.
// Peran lain selalu gerai miliknya.
func loadScope(c *crud.Ctx, r *http.Request) (s scope, err error) {
	if err = c.Q.QueryRow(c.Ctx, "SELECT timezone FROM company_details WHERE id=$1", c.A.CompanyID).Scan(&s.Timezone); err != nil {
		return s, err
	}
	rows, err := c.Q.Query(c.Ctx, `SELECT s.id, s.code, s.name, w.id, w.code, w.name FROM stores s
LEFT JOIN warehouses w ON w.id=s.warehouse_id AND w.company_id=s.company_id
WHERE s.company_id=$1 AND s.is_active ORDER BY s.code`, c.A.CompanyID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	owner := c.A.Role == identity.RoleOwner
	want := c.A.StoreID
	if id, err := uuid.Parse(r.URL.Query().Get("store_id")); err == nil && owner {
		want = id
	}
	var active *ref // gerai aktif, cadangan bila store_id tidak dikenal
	var activeWh *ref
	for rows.Next() {
		var st ref
		var wid *uuid.UUID
		var wcode, wname *string
		if err := rows.Scan(&st.ID, &st.Code, &st.Name, &wid, &wcode, &wname); err != nil {
			return s, err
		}
		var wh *ref
		if wid != nil {
			wh = &ref{*wid, *wcode, *wname}
		}
		if st.ID == want {
			s.Store, s.Warehouse = &st, wh
		}
		if owner {
			s.Stores = append(s.Stores, st)
			if active == nil || st.ID == c.A.StoreID {
				active, activeWh = &st, wh
			}
		}
	}
	if s.Store == nil {
		s.Store, s.Warehouse = active, activeWh
	}
	return s, rows.Err()
}

type item struct {
	ProductID    uuid.UUID  `json:"product_id"`
	SKU          string     `json:"sku"`
	Name         string     `json:"name"`
	Unit         string     `json:"unit"`
	OnHand       string     `json:"on_hand"`
	Committed    string     `json:"committed"`
	OnOrder      string     `json:"on_order"`
	SapOnHand    *string    `json:"sap_on_hand"`
	SapCheckedAt *time.Time `json:"sap_checked_at"`
	Difference   *string    `json:"difference"`
}

func list(c *crud.Ctx, r *http.Request) (any, error) {
	s, err := loadScope(c, r)
	if err != nil {
		return nil, err
	}
	m, data := paging(r, 50), []item{}
	out := func() any {
		return struct {
			scope
			Data []item `json:"data"`
			Meta meta   `json:"meta"`
		}{s, data, m}
	}
	if s.Warehouse == nil {
		return out(), nil
	}
	const from = ` FROM products p LEFT JOIN units u ON u.id=p.unit_id
LEFT JOIN warehouse_stocks w ON w.product_id=p.id AND w.warehouse_id=$3
WHERE p.company_id=$1 AND p.track_stock AND (strpos(lower(p.sku), lower($2))>0 OR strpos(lower(p.name), lower($2))>0 OR $2='')`
	args := []any{c.A.CompanyID, strings.TrimSpace(r.URL.Query().Get("q")), s.Warehouse.ID}
	var total int
	if err := c.Q.QueryRow(c.Ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		return nil, err
	}
	m.count(total)
	rows, err := c.Q.Query(c.Ctx, `SELECT p.id, p.sku, p.name, coalesce(u.code,''), coalesce(w.on_hand,0)::numeric(15,3)::text,
coalesce(w.committed,0)::numeric(15,3)::text, coalesce(w.on_order,0)::numeric(15,3)::text, w.sap_on_hand::text, w.sap_checked_at,
(w.on_hand-w.sap_on_hand)::text`+from+" ORDER BY p.sku, p.id LIMIT $4 OFFSET $5", append(args, m.PerPage, m.offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var i item
		if err := rows.Scan(&i.ProductID, &i.SKU, &i.Name, &i.Unit, &i.OnHand, &i.Committed, &i.OnOrder, &i.SapOnHand, &i.SapCheckedAt, &i.Difference); err != nil {
			return nil, err
		}
		data = append(data, i)
	}
	return out(), rows.Err()
}

type mutation struct {
	DocDate      *string    `json:"doc_date"`
	CreatedAt    *time.Time `json:"created_at"`
	Type         string     `json:"type"`
	Qty          string     `json:"qty"`
	BalanceAfter string     `json:"balance_after"`
	SapTransType *int       `json:"sap_trans_type"`
	SapDocNum    *string    `json:"sap_doc_num"`
}

type header struct {
	SKU          string     `json:"sku"`
	Name         string     `json:"name"`
	OnHand       string     `json:"on_hand"`
	SapOnHand    *string    `json:"sap_on_hand"`
	SapCheckedAt *time.Time `json:"sap_checked_at"`
}

func mutations(c *crud.Ctx, r *http.Request) (any, error) {
	product, err := uuid.Parse(chi.URLParam(r, "product"))
	if err != nil {
		return nil, crud.NotFound()
	}
	s, err := loadScope(c, r)
	if err != nil {
		return nil, err
	}
	var h header
	err = c.Q.QueryRow(c.Ctx, `SELECT p.sku, p.name, coalesce(w.on_hand,0)::numeric(15,3)::text, w.sap_on_hand::text, w.sap_checked_at
FROM products p LEFT JOIN warehouse_stocks w ON w.product_id=p.id AND w.warehouse_id=$3 WHERE p.id=$1 AND p.company_id=$2`,
		product, c.A.CompanyID, s.warehouseID()).Scan(&h.SKU, &h.Name, &h.OnHand, &h.SapOnHand, &h.SapCheckedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, crud.NotFound()
	}
	if err != nil {
		return nil, err
	}
	m, data := paging(r, 20), []mutation{}
	const from = " FROM warehouse_stock_ledgers WHERE company_id=$1 AND warehouse_id=$2 AND product_id=$3"
	args := []any{c.A.CompanyID, s.warehouseID(), product}
	var total int
	if err := c.Q.QueryRow(c.Ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		return nil, err
	}
	m.count(total)
	rows, err := c.Q.Query(c.Ctx, "SELECT doc_date::text, created_at, type, qty::text, balance_after::text, sap_trans_type, sap_doc_num"+from+
		" ORDER BY sap_trans_seq DESC NULLS FIRST, created_at DESC, id DESC LIMIT $4 OFFSET $5", append(args, m.PerPage, m.offset())...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var v mutation
		if err := rows.Scan(&v.DocDate, &v.CreatedAt, &v.Type, &v.Qty, &v.BalanceAfter, &v.SapTransType, &v.SapDocNum); err != nil {
			return nil, err
		}
		data = append(data, v)
	}
	return struct {
		scope
		Product header     `json:"product"`
		Data    []mutation `json:"data"`
		Meta    meta       `json:"meta"`
	}{s, h, data, m}, rows.Err()
}
