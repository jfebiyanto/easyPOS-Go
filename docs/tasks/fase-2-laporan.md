# Laporan fase 2: integrasi SAP B1, master data

Branch `fase-2`. Spesifikasi: `docs/tasks/fase-2.md`.

## Selesai
| Task | Isi |
|---|---|
| T2.1 | Konfigurasi dan klien Service Layer; password terenkripsi AES-256-GCM |
| T2.2 | Impor awal (antrean `sap_sync_runs`, pekerja di dalam `serve`) |
| T2.3 | Sinkronisasi delta dan jadwal |
| T2.4 | Diskon SAP menjadi promosi `volume_price` dan `discount_percent` |
| T2.5 | Pelanggan easyPOS dikirim sebagai BusinessPartner |
| T2.6 | Produk, grup produk, merek, satuan dikirim ke SAP; harga hanya dari SAP |

Tambahan atas permintaan: penomoran `stock_counting` digabung ke `stock_adjustment`; kode SKU/grup/merek/satuan tidak bisa diubah; menu Merek dan Grup Produk tanpa kode, urut nama.

## Beda dari Laravel atau spesifikasi
- Alamat SAP: LAN dan publik diizinkan; link-local, unspecified, multicast ditolak.
- Kirim ke SAP: gangguan koneksi tetap `pending` dan dicoba lagi; hanya penolakan SAP yang menjadi `failed`.
- Kirim ulang dilakukan dengan menyimpan ulang baris (tidak ada tombol terpisah). Pelanggan manual yang dibuat sebelum T2.5 diantrekan dengan cara yang sama.
- BP yang sudah ditemukan lewat `U_SOL_TRKY` diperbarui (PATCH) dengan nilai easyPOS terbaru.
- Delta tidak mengimpor BP yang `U_SOL_TRKY`-nya milik pelanggan yang masih menunggu CardCode.
- Status aktif pelanggan tidak dikirim ke SAP (mengikuti Laravel).
- Tingkat harga diskon periode & volume termasuk baris qty 1; area tanpa sasaran yang didukung dihitung "dilewati".

## Verifikasi
`go vet`, `go test ./...` dengan Postgres, `npm --prefix web test`, `npm --prefix web run build` hijau.

Terhadap SAP asli (Januar): koneksi, impor awal, kirim produk baru dan ubahan, impor diskon berhasil.
Belum diverifikasi terhadap SAP asli: kirim pelanggan (series BP, `U_SOL_TRKY`, `U_SOL_FRST`), kirim satuan/grup/merek, perubahan yang ditolak SAP.

## Batas yang diketahui
- Satu instance server (pekerja tanpa advisory lock).
- Barcode produk yang dikosongkan tidak dikirim ke SAP.
- Gudang, grup pajak, dan grup pelanggan yang dibuat di easyPOS tidak dikirim.
- Diskon baru tersimpan; perhitungannya di fase 4.

## Ditunda
Fase 2b (stok), posting transaksi ke SAP (setelah POS, fase 3).
