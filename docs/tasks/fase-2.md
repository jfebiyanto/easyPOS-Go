# Fase 2: Integrasi SAP B1, master data (spesifikasi untuk Sonnet)

Status: **disetujui 2026-12-03**.

Repo: `D:\Devs\easyPOS-go`. Buat branch `fase-2` dari `fase-1`. Commit lokal per task (`fase-2: <ringkasan>`), **jangan push**.
Acuan perilaku: Laravel di `D:\Devs\easyPOS` (baca saja), terutama `app/Support/Sap/{SapServiceLayer,SapImportService,SapSyncDispatcher,SapCustomerSync}.php`, `CompanyController::{updateSap,testSap}`, `SapImportController`, `.ai/rules/sap-stock.md`, dan PRD bagian C4 dan C7. Bila spesifikasi ini dan Laravel berbeda, ikuti spesifikasi ini lalu catat di laporan.
Laporan akhir: `docs/tasks/fase-2-laporan.md`. Aturan umum fase 1 tetap berlaku.

## Tujuan
Owner memasukkan URL dan kredensial SAP B1 lewat menu Backoffice, menguji koneksi, lalu menarik master data. Saat deployment tidak ada yang perlu diubah di kode.

## Di luar cakupan
- **Fase 2b (stok):** mutasi OIVL, saldo OITW, SQL Query `EPOS_STOCK_MUTATION`, `sap:sync-stock`. Kolom stok dan watermark stok tidak disentuh.
- Posting penjualan, retur, transfer, dan penyesuaian ke SAP, serta Integration Monitor: setelah POS (fase 3).
- Mesin hitung promosi: fase 4.

## Pendekatan untuk pekerjaan latar belakang
| Pilihan | Untung / rugi |
|---|---|
| **A. Penjadwal di dalam `easypos serve` (dipilih)** | Satu binary, deployment cukup `serve`. Hanya aman untuk satu instance. |
| B. Perintah `easypos sap-sync` lewat cron / Task Scheduler | Sederhana, tetapi deployment harus menyiapkan penjadwal OS dan tombol "Jalankan sekarang" tetap butuh pekerja. |
| C. Pustaka antrean berbasis Postgres | Tahan banyak instance, tetapi dependensi dan skema baru untuk beban yang kecil. |

Satu goroutine bangun tiap menit dan saat dipicu tombol. `sap_sync_runs` menjadi antreannya. Saat `serve` mulai, run berstatus `running` ditandai gagal ("terhenti karena server dimulai ulang"). `shortcut:` satu instance server; pakai advisory lock Postgres bila kelak lebih dari satu.

## T2.1 Konfigurasi SAP dan klien Service Layer
**Menu** Backoffice "SAP B1 > Konfigurasi" (Owner saja; route key `admin.company.update-sap`, `admin.company.test-sap`).

Field: Aktifkan integrasi, URL Service Layer (mis. `https://host:50000/b1s/v1`; akhiran `/Login` dibuang), Database (CompanyDB), Username, Password, Izinkan sertifikat self-signed. Kolom sudah ada di `company_details`.

- **Password SAP** disimpan terenkripsi AES-256-GCM (pustaka standar) dengan env baru `EASYPOS_SECRET_KEY` (32 byte, base64). Tanpa key: server tetap jalan, menyimpan password SAP ditolak dengan pesan yang menyebut nama env. Tambahkan ke `.env.example`; `scripts/dev.ps1` tidak membuat atau menimpa key. Password tidak pernah dikirim balik oleh API, tidak masuk log atau audit. Field kosong = tidak berubah.
- **Uji koneksi** memakai nilai form tanpa menyimpan (password kosong = yang tersimpan), batas 5 per menit.
- **Penjagaan alamat** (beda dari Laravel): alamat publik dan LAN privat diizinkan karena server SAP sering di LAN/VPN dan hanya Owner yang bisa mengisi. Selalu ditolak: skema selain http/https, link-local (`169.254.0.0/16`, `fe80::/10`), unspecified, multicast. Periksa IP saat koneksi dibuka (`net.Dialer.Control`), bukan hanya saat simpan. Redirect tidak diikuti ke host lain. Pesan error tidak memuat isi respons mentah.
- Password tidak boleh dikirim ke host baru tanpa diketik ulang: bila URL berubah, password wajib diisi lagi (berlaku untuk simpan dan uji koneksi).
- **Setelah impor awal** (FR-C4-11 s.d. 16): Database terkunci permanen; perubahan lain lewat tombol "Ubah Koneksi SAP", tes login diulang di server, wajib password akun easyPOS (salah dibatasi 5 per menit); mematikan atau menyalakan integrasi wajib konfirmasi dengan peringatan; semua dicatat di activity log tanpa nilai password.

**Klien** `internal/sap`: login cookie `B1SESSION`, logout, GET dengan paging `odata.nextLink` (`Prefer: odata.maxpagesize=200`), find, POST, PATCH, timeout 60 detik, pesan error dari `error.message.value`. `nextLink` ke host lain ditolak. Angka dibaca sebagai `json.Number` lalu `decimal`.

## T2.2 Impor awal
**Menu** "SAP B1 > Impor Data" (muncul bila integrasi aktif dan konfigurasi lengkap; route key `admin.sap-import.*`).

Urutan: Tax Group (OVTG), Warehouse (OWHS), Credit Card (OCRC), Item Group (OITB), Manufacturer (OMRC → brand), Satuan (OUOM), Customer Group (OCRG), Customer (OCRD), Produk (OITM), Price List (OPLN), Price List Detail (ITM1).

Pemetaan field, filter, pemotongan panjang, dan aturan bentrok mengikuti `SapImportService` baris demi baris, termasuk:
- Warehouse: semua diimpor; `U_SOL_RETAIL`, `U_SOL_PRFC`, `U_SOL_CASH_ACC`, `U_SOL_QRIS_ACC`, `U_SOL_EDC_ACC`, `U_SOL_WHTR`, `U_SOL_ITWH`; in-transit selalu non-retail.
- Customer: `U_SOL_RETAIL = 'Y'` → `is_retail`, non-member. Telepon dan barcode yang bentrok dilewati, barisnya tetap diimpor.
- Price List: hanya yang `U_SOL_RETAIL = 'Y'`. `base_price` = harga > 0 pada price list retail bernomor terkecil.
- Produk tanpa item group masuk `SAP-DEFAULT`; satuan yang belum ada dibuat.
- Tambahan atas Laravel: `ManageBatchNumbers` / `ManageSerialNumbers` → `manage_by` (janji spesifikasi fase 1). Tidak diubah bila produk sudah punya batch, serial, atau stok.
- Data dari SAP ditandai `source = sap` bila kolomnya ada, dan hanya-baca.

Mode `initial` hanya sekali; bila terhenti boleh diulang dan baris yang ada dilewati. Bila database sudah berisi produk atau pelanggan, UI memperingatkan sebelum mulai (data demo sebaiknya dikosongkan).

Progres per objek (diambil, baru, diubah, tetap, dilewati), riwayat 5 run, batal, run macet > 3 jam dianggap tidak aktif, hanya satu run aktif (jaga di database, bukan hanya di memori). Baris gagal dihitung "dilewati" **dan alasannya dicatat di log server** (kode baris + error). Objek gagal menghentikan run; objek sesudahnya tetap "Menunggu".

## T2.3 Sinkronisasi berkala
Delta: cocokkan berdasarkan kode SAP, baris tak berubah tidak ditulis. Items dan BusinessPartners memakai `UpdateDate` + `UpdateTime` dari jam SAP (`sap_sync_watermarks`); watermark disimpan hanya bila run sukses. Interval default 30 menit (1–10080), bisa dimatikan; hanya setelah impor awal. Pelanggan `source = manual` tidak ditimpa.

## T2.4 Diskon SAP
`SpecialPrices` → promosi `volume_price`; `EnhancedDiscountGroups` → `discount_percent`. `source = sap`, `sap_ref` unik, hanya-baca; yang hilang di SAP dinonaktifkan pada delta. Tanggal dihitung di zona waktu company lalu disimpan UTC, akhir hari 23:59:59 tanpa mikrodetik. Baris Variable, properti item, dan BP `*2` dst. dilewati. Pastikan halaman Promosi menampilkan kedua tipe ini.

## T2.5 Pelanggan manual ke SAP
Mengikuti `SapCustomerSync` dan FR-C7-01 s.d. 10: BusinessPartner baru lewat series dengan `U_SOL_RETAIL = 'Y'` (otomatis, tidak dikunci), `U_SOL_RETAIL = 'N'` pada BP, idempoten lewat `U_SOL_TRKY`, perubahan dikirim dengan PATCH, status `pending`/`synced`/`failed` dengan tombol kirim ulang. Dikirim oleh pekerja latar belakang yang sama; `failed` tidak diulang otomatis.

Aturan saat integrasi aktif: form pelanggan hanya menawarkan grup dari SAP; default pelanggan gerai hanya `is_retail`; kartu kredit hanya-baca (sudah ada).

## T2.6 Kirim master data ke SAP (keputusan 2026-12-04, mengubah "data SAP hanya-baca")
Berlaku saat integrasi aktif, untuk produk, grup produk, merek, dan satuan.
- Kode (SKU, kode grup, merek, satuan) tidak bisa diubah pengguna.
- Data baru dan perubahan diantrekan (`sap_push_status` pending/synced/failed) dan dikirim pekerja latar setelah impor awal; menyimpan ulang baris gagal mengirimnya lagi. Baris yang belum terkirim tidak ditimpa sinkronisasi.
- Grup produk dan merek baru: kode diganti nomor dari SAP.
- Dikirim: nama; produk juga grup, merek, barcode, aktif, satuan, satuan jual, kelola per, lacak stok (hanya yang berbeda dari SAP). Deskripsi, gambar, dan barcode per satuan tetap lokal.
- Mengikuti SAP: perubahan yang ditolak SAP dikembalikan ke nilai SAP.
- Harga (harga dasar dan daftar harga) hanya diubah di SAP.

## Tes dan selesai
- Server Service Layer tiruan (`httptest`) dengan fixture per objek: login, paging, impor awal, ulang setelah gagal, delta tanpa perubahan, batal, watermark, diskon hilang, push pelanggan idempoten.
- Keamanan: store_manager dan kasir 403; password tidak muncul di respons, log, audit; alamat link-local ditolak; ganti URL tanpa password ditolak.
- Frontend: tes form konfigurasi dan tampilan progres; light dan dark.
- `go vet`, `go test ./...` dengan DB, `npm --prefix web test`, `npm --prefix web run build` hijau.
- **Smoke test SAP sungguhan** oleh Januar: isi konfigurasi, uji koneksi, impor awal di database kosong. Sebelum itu, nama field SAP belum terbukti di Go. Tes pelanggan ke SAP (menulis data) hanya di database SAP dev.

## Prasyarat di SAP
UDF `U_SOL_RETAIL` (warehouse, price list, BP, series BP), `U_SOL_PRFC`, `U_SOL_CASH_ACC`, `U_SOL_QRIS_ACC`, `U_SOL_EDC_ACC`, `U_SOL_WHTR`, `U_SOL_ITWH`, `U_SOL_FRST` dan `U_SOL_TRKY` (BP).
