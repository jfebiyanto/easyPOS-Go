# Laporan fase 2b: sinkronisasi stok dari SAP B1

Branch `fase-2b` (lokal, tidak di-push). Spesifikasi: `docs/tasks/fase-2b.md`.

## Selesai
| Task | Isi |
|---|---|
| T2b.1 | Klien Service Layer: SQL Query tersimpan `EPOS_STOCK_MUTATION` |
| T2b.2 | Mutasi OIVL disalin ke buku besar; `on_hand` = jumlah buku besar |
| T2b.3 | Saldo OITW hanya untuk rekonsiliasi; langkah stok di run impor/delta |
| T2b.4 | Sinkron stok per menit (ikut saklar sinkronisasi otomatis); status di halaman Impor Data |
| T2b.5 | Halaman Saldo Stok dan mutasi (Owner semua gerai, Store Manager gerainya) |

Tidak ada migration baru.

## Prasyarat fase 3 (penting)
Baris OIVL belum ditautkan ke dokumen yang diposting easyPOS (penjualan, retur, transfer, penyesuaian). Penautan wajib dibuat bersamaan dengan posting dokumen, kalau tidak stok terhitung dua kali.

## Beda dari Laravel atau spesifikasi
- Memo query dan lookback di memori proses; tanpa lock karena satu goroutine pekerja.
- Rekonsiliasi delta memakai `>=` (Laravel `>`), agar mutasi pada detik yang sama tidak terlewat.
- `doc_date` juga menerima `YYYY-MM-DD` (Laravel hanya 8 digit).
- Respons SQL Query tanpa daftar `value` dianggap error (Laravel: kosong).
- Pesan "menunggu master data" tanpa titik di akhir.
- Tiap company dibatasi 45 detik per putaran agar tidak menahan run master.
- Rute `/api/stock` (bukan `/api/admin/stock`), mengikuti konvensi proyek.
- Halaman stok dipaginasi 50 dengan pencarian; bagian gudang in-transit belum ditampilkan.

## Verifikasi
`go vet`, `go test ./...` dengan Postgres, `npm --prefix web test`, `npm --prefix web run build` hijau.
Browser (data buatan): Saldo Stok dan mutasi di tema terang dan gelap, tanpa masalah kontras. Status sinkron di halaman Impor Data hanya diuji lewat tes render.

Belum diverifikasi terhadap SAP asli (Januar):
- `b1s_sqltable.conf` mengizinkan tabel `OIVL`, dan user SAP boleh membuat/mengubah `SQLQueries`.
- Impor/delta menghasilkan `stock_mutation` `done` dan selisih 0 untuk beberapa item.
- Goods Receipt baru di SAP muncul di mutasi dalam sekitar 1 menit.

## Batas yang diketahui
- Satu instance server.
- Password SAP yang salah dicoba ulang tiap menit (sama dengan Laravel); bisa mengunci user SAP bila SAP membatasi gagal login.
- Batas 45 detik dan kegagalan tulis DB di sinkron per menit belum punya tes.

## Ditunda
Penyesuaian, transfer, dan review stok; stok penjualan POS; cost/harga item.
