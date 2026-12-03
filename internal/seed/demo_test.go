package seed_test

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/jfebiyanto/easyPOS-Go/internal/catalog"
	"github.com/jfebiyanto/easyPOS-Go/internal/crud"
	"github.com/jfebiyanto/easyPOS-Go/internal/identity"
	"github.com/jfebiyanto/easyPOS-Go/internal/seed"
	"github.com/jfebiyanto/easyPOS-Go/internal/testutil"
)

var testDate = time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

func TestDemoMenolakDatabaseBerisi(t *testing.T) {
	pool, _, _ := testutil.NewDB(t)
	if err := seed.Demo(context.Background(), pool, &bytes.Buffer{}); err == nil {
		t.Fatal("harus menolak database yang berisi perusahaan lain")
	}
	var n int
	if err := pool.QueryRow(context.Background(), "SELECT count(*) FROM products").Scan(&n); err != nil || n != 0 {
		t.Fatalf("tidak boleh menulis apa pun: %d %v", n, err)
	}
}

func TestDemo(t *testing.T) {
	ctx := context.Background()
	pool, _, _ := testutil.NewDB(t)
	if _, err := pool.Exec(ctx, "TRUNCATE company_details CASCADE"); err != nil {
		t.Fatal(err)
	}
	var first, second bytes.Buffer
	if err := seed.Demo(ctx, pool, &first); err != nil {
		t.Fatal(err)
	}

	want := map[string]int{
		"company_details": 1, "tax_groups": 1, "currencies": 1, "currency_denominations": 11, "warehouses": 2, "stores": 2,
		"users": 3, "units": 3, "uom_groups": 1, "product_groups": 3, "brands": 3, "products": 20, "product_barcodes": 5,
		"price_lists": 1, "price_list_items": 5, "promotions": 2, "customer_groups": 1, "customers": 5, "payment_types": 3,
	}
	check := func() {
		t.Helper()
		for table, n := range want {
			var got int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&got); err != nil || got != n {
				t.Errorf("%s = %d, want %d (%v)", table, got, n, err)
			}
		}
	}
	check()
	var batch, serial int
	if err := pool.QueryRow(ctx, "SELECT count(*) FILTER (WHERE manage_by='batch'), count(*) FILTER (WHERE manage_by='serial') FROM products").Scan(&batch, &serial); err != nil || batch != 2 || serial != 1 {
		t.Fatalf("batch %d serial %d %v", batch, serial, err)
	}

	// password yang dicetak bisa dipakai login
	pw := regexp.MustCompile(`(?m)^user (\S+)\s+password (\S+)$`).FindAllStringSubmatch(first.String(), -1)
	if len(pw) != 3 {
		t.Fatalf("harus mencetak 3 password: %q", first.String())
	}
	for _, m := range pw {
		if _, err := identity.New(pool).Login(ctx, identity.LoginInput{Username: m[1], Password: m[2], Client: "api"}); err != nil {
			t.Fatalf("login %s: %v", m[1], err)
		}
	}

	// harga per Dus dari price list default teresolusi
	var cid, pl, prod, dus uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT p.company_id, i.price_list_id, i.product_id, i.unit_id FROM price_list_items i JOIN products p ON p.id=i.product_id LIMIT 1`).Scan(&cid, &pl, &prod, &dus); err != nil {
		t.Fatal(err)
	}
	e := crud.NewEngine(pool)
	res, err := catalog.Resolve(&crud.Ctx{Ctx: ctx, Q: pool, E: e, A: crud.Actor{CompanyID: cid}}, pl.String(), prod.String(), dus.String(), decimal.NewFromInt(1), testDate)
	if err != nil || res.Source != "price_list_unit" || res.Factor != "12.000" {
		t.Fatalf("resolve Dus: %+v %v", res, err)
	}

	// idempoten: tidak menambah data dan tidak mencetak password lagi
	if err := seed.Demo(ctx, pool, &second); err != nil {
		t.Fatal(err)
	}
	check()
	if strings.Contains(second.String(), "password") {
		t.Fatalf("password tidak boleh dicetak ulang: %q", second.String())
	}
}
