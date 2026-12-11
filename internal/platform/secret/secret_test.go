package secret_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/jfebiyanto/easyPOS-Go/internal/platform/secret"
)

func TestSealOpen(t *testing.T) {
	key, err := secret.ParseKey(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secret.Seal(key, "rahasia SAP")
	if err != nil || strings.Contains(sealed, "rahasia") {
		t.Fatalf("seal: %q %v", sealed, err)
	}
	if got, err := secret.Open(key, sealed); err != nil || got != "rahasia SAP" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := secret.Open([]byte(strings.Repeat("x", 32)), sealed); err == nil {
		t.Fatal("key lain harus gagal")
	}
	if _, err := secret.Seal(nil, "a"); err == nil {
		t.Fatal("tanpa key harus gagal")
	}
	if k, err := secret.ParseKey(""); k != nil || err != nil {
		t.Fatal("kosong = tanpa key")
	}
	if _, err := secret.ParseKey("cGVuZGVr"); err == nil {
		t.Fatal("key pendek harus ditolak")
	}
}
