# Fase 2 SAP B1 Master Data Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Owner mengisi koneksi SAP B1 di Backoffice lalu menarik master data.

**Architecture:** Paket `internal/sap` (klien Service Layer, konfigurasi, importer, pekerja latar belakang di dalam `serve`). `sap_sync_runs` menjadi antrean.

**Tech Stack:** Go stdlib (`net/http`, `crypto/aes`), chi, pgx, React + TanStack Query.

**Spec:** `docs/tasks/fase-2.md`

## Global Constraints
- Branch `fase-2`; commit per task `fase-2: <ringkasan>`; jangan push.
- Password SAP: AES-256-GCM, key `EASYPOS_SECRET_KEY` (32 byte base64); tidak pernah keluar lewat API, log, audit.
- Alamat: http/https; link-local, unspecified, multicast ditolak saat koneksi dibuka.
- Angka SAP dibaca `json.Number` lalu `decimal`. UI Indonesia, tanpa hijau, light + dark.

## Review Focus
- `EASYPOS_SECRET_KEY` diganti sesudah password tersimpan: pesan minta isi ulang, bukan 500. (Task 1)
- URL ditempel berakhiran `/Login` atau `/`: dinormalkan, tidak dianggap berganti host. (Task 1)
- SAP mengembalikan HTML (proxy/404), bukan JSON: pesan pendek tanpa isi mentah. (Task 1)
- Dua klik "Impor" bersamaan: hanya satu run aktif. (Task 2)
- Baris SAP dengan kode kosong atau barcode bentrok: dilewati atau barcode dikosongkan, run lanjut. (Task 2)

---

### Task 1: Konfigurasi SAP dan klien Service Layer (T2.1)

**Files:** Create `internal/platform/secret/{secret,secret_test}.go`, `internal/sap/{client,client_test,config}.go`, `internal/httpapi/sap_test.go`, `web/src/backoffice/pages/{sap.tsx,sapLogic.ts,sapLogic.test.ts}`. Modify `internal/platform/config/config.go`, `internal/httpapi/router.go`, `cmd/easypos/main.go`, `internal/identity/access.go`, `web/src/backoffice/{menu.ts,App.tsx}`, `.env.example`.

**Interfaces (Produces):**
- `secret.ParseKey(b64 string) ([]byte, error)` (kosong = nil, nil), `secret.Seal(key []byte, plain string) (string, error)`, `secret.Open(key []byte, sealed string) (string, error)`
- `sap.Config{BaseURL, DB, User, Password string; AllowSelfSigned bool}`, `sap.NormalizeURL(raw string) (string, error)`, `sap.New(cfg Config) (*Client, error)`
- `(*Client)`: `Login(ctx)`, `Logout(ctx)`, `Each(ctx, resource string, q url.Values, fn func(map[string]any) error) error`, `Find(ctx, path string, q url.Values) (map[string]any, error)` (404 = nil, nil), `Create(ctx, path string, body any) (map[string]any, error)`, `Update(ctx, path string, body any) error`
- `sap.LoadConfig(c *crud.Ctx, key []byte) (Config, error)` untuk importer
- `sap.Mount(b *crud.Binder, r chi.Router, key []byte)`: `GET|PUT /api/sap/config` (`admin.company.update-sap`), `POST /api/sap/test` (`admin.company.test-sap`)

- [x] Tes `secret`: bolak-balik; key salah gagal; panjang key salah ditolak.
- [x] Tes klien: login + cookie, paging `nextLink` relatif, `nextLink` host lain ditolak, redirect host lain ditolak, pesan dari `error.message.value`, respons HTML, alamat `169.254.169.254` ditolak.
- [x] Tes API: 403 manager/kasir; tanpa key ditolak; ciphertext di DB; password absen dari respons dan audit; ganti URL tanpa password 422; uji koneksi ok/gagal; terkunci: database tetap, wajib password akun, 5x salah = 429, tes login ulang.
- [x] Implementasi, `go test` hijau.
- [x] Halaman "SAP B1 > Konfigurasi" + tes logika; `npm test` dan build hijau.
- [x] Commit.

### Task 2: Impor awal (T2.2)

**Files:** `internal/sap/{import,entities,worker,runs}.go` + tes dengan server tiruan; halaman "Impor Data".
**Interfaces:** `Importer.Run(ctx, runID uuid.UUID) error`; `StartWorker(ctx, pool, key, log)`; `GET /api/sap/runs`, `POST /api/sap/runs {mode}`, `POST /api/sap/runs/cancel` (`admin.sap-import.*`).
Pemetaan: `SapImportService` + T2.2. Satu run aktif dijamin indeks unik parsial (migration baru).

- [x] Tes per objek, ulang setelah gagal, batal, dua start bersamaan, restart server. Implementasi. UI. Commit.

### Task 3: Sinkronisasi berkala (T2.3)
- [x] Tes: delta tanpa perubahan tidak menulis; watermark hanya saat sukses; interval; pelanggan manual tidak ditimpa. Implementasi di worker + `PUT /api/sap/sync-settings`. Commit.
- Catatan dari task 2: delta memakai `upsert`; `manage_by` jangan diubah bila produk punya batch/serial/stok; harga price list perlu jalur update; run delta ikut `mode` di `POST /api/sap/runs`.

### Task 4: Diskon SAP (T2.4)
- [x] Tes: tingkat harga, relasi grup, tanggal zona waktu, baris tak didukung, nonaktif saat hilang. Implementasi + halaman Promosi. Commit.

### Task 5: Pelanggan ke SAP (T2.5) dan penutup
- [x] Tes: series retail, idempoten `U_SOL_TRKY`, PATCH, gagal + kirim ulang, aturan grup SAP dan default retail. Implementasi + UI. `docs/tasks/fase-2-laporan.md`, CLAUDE.md. Commit.

Detail langkah task 2 sampai 5 dipertajam setelah smoke test koneksi task 1 terhadap SAP asli.
