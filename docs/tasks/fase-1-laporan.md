# Laporan Fase 1: Master data

Branch lokal: `fase-1` (tidak di-push).

## 1. Hasil definisi selesai
| Pemeriksaan | Hasil (3 Des 2026) |
|---|---|
| `go vet ./...` | lulus |
| `go test ./...` dengan `EASYPOS_TEST_DATABASE_URL` | lulus (httpapi, identity, numbering, storage, pricing, promotion, seed, settings, uom) |
| `npm --prefix web run build` | lulus |
| `npm --prefix web test` | lulus, 86 tes |
| `migrate up` DB kosong lalu `seed-demo` | lulus (00001-00004); jalan kedua tidak menambah data |
| Lookup barcode Dus | factor 12.000 |
| Resolve harga per Dus | `price_list_unit` |
| store_manager | GET 200 dan POST 403 (produk, price list, tipe pembayaran, gerai, pelanggan, promosi); profil perusahaan dan settings 403 |
| Uji manual di browser, light dan dark | **belum dilakukan** |

## 2. Endpoint dan route key
CRUD standar: `GET /api/{res}`, `GET/PUT/DELETE /api/{res}/{id}`, `POST /api/{res}` dengan key `{key}.{index,store,update,destroy}` (`.show` untuk detail gerai, UoM group, price list, pelanggan).

| Resource | Key |
|---|---|
| tax-groups, currencies, warehouses, stores, users | `admin.<nama>` |
| units, uom-groups, brands, products, price-lists | `admin.<nama>` |
| product-groups | `admin.groups` |
| promotions, customer-groups, customers, credit-cards, payment-types | `admin.<nama>` |

| Endpoint khusus | Key |
|---|---|
| `GET/PUT /api/company` | `admin.company.edit` / `.update` |
| `POST /api/currencies/{id}/denominations`, `DELETE .../{denId}` | `admin.currencies.denominations.store` / `.destroy` |
| `POST /api/users/{id}/reset-password` | `admin.users.reset-password` |
| `GET /api/products/lookup` | `admin.products.index` |
| `POST/DELETE /api/products/{id}/image` | `admin.products.update` |
| `GET/POST /api/price-lists/{id}/items`, `PUT/DELETE .../{itemId}` | `admin.price-lists.show`, `.items.store/update/destroy` |
| `GET /api/price-lists/{id}/resolve` | `admin.price-lists.show` |
| `GET/PUT /api/promotion-hierarchy` | `admin.promotion-hierarchy.edit` / `.update` |
| `POST/DELETE /api/payment-types/{id}/qr-image` | `admin.payment-types.update` |

## 3. Keputusan di luar spesifikasi dan beda dengan Laravel
- Promosi `source=sap` menolak ubah/hapus dengan 409 (Laravel: 403).
- `customer_scope`, `customer_ref`, `price_list_code`, `brand_id`, `product_group_id` pada promosi hanya baca. Kolom tiers belum ditampilkan.
- `starts_at`/`ends_at` disimpan UTC (Laravel menyimpan isian apa adanya); UI mengonversi dengan zona waktu browser.
- Kode pelanggan tidak dibuat otomatis: diisi manual atau dari impor SAP (fase 2).
- Pelanggan: hanya nama yang wajib (Laravel mewajibkan telepon atau kode); telepon unik per company.
- Pelanggan default gerai harus aktif dan non-member; pelanggan default dan retail SAP dipaksa non-member.
- Data pelanggan `source=sap`: field milik SAP dan hapus ditolak 409; `is_member` dan `is_default` grup tetap bisa diubah.
- Tipe pembayaran QR disimpan nonaktif dulu, gambar diunggah, baru diaktifkan.
- SAP aktif: kartu kredit tambah/ubah/hapus ditolak 409.
- NPWP harus 16 digit; email divalidasi di UI dan server.
- Tambahan di luar spesifikasi: kunci idle sesi (`security.idle_lock_minutes`), logo dan palet oranye (menggantikan navy di spesifikasi), sidebar bisa dikecilkan.
- `seed-demo`: perusahaan "PT Demo easyPOS", menolak database yang berisi perusahaan lain. QRIS dibuat nonaktif (tanpa gambar QR palsu). Menjalankan ulang melengkapi baris yang hilang, termasuk baris demo yang sengaja dihapus.

## 4. Belum selesai
- Uji manual browser (light dan dark).
- Perubahan daftar gerai pada tipe pembayaran belum tercatat di properties audit.
- Aturan pelanggan saat SAP aktif (kode kosong, hanya grup SAP): fase 2.
- Mesin perhitungan promosi: fase 4.
- Fase 2 (SAP B1) belum punya spesifikasi di `docs/tasks/`.

## 5. Uji manual singkat
1. Buat database kosong, arahkan `EASYPOS_DATABASE_URL` ke sana.
2. `.\scripts\dev.ps1 migrate up`, lalu `.\scripts\dev.ps1 seed-demo` (catat password yang tercetak, hanya sekali).
3. `npm --prefix web run build`, `.\scripts\dev.ps1 serve`, buka `/backoffice/` sebagai `owner`.
4. Cek di tema terang dan gelap: UoM Group `DUS-PCS` (1 Dus = 12 Pcs), produk `DEMO-001` dengan barcode Dus, Daftar Harga `UMUM`.
5. Masuk sebagai `manager`: master data hanya baca.
