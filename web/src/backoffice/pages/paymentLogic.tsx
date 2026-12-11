import type { CustomCtx, FieldDef, Values } from '../../shared/ui/crudLogic'
import type { ReactNode } from 'react'

export const toggleId = (ids: string[], id: string): string[] => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id])

/** Field formulir tipe pembayaran; bagian yang perlu data server (gerai, gambar) disuntikkan. */
export function paymentTypeFields(stores: (c: CustomCtx) => ReactNode, qrImage: (c: CustomCtx) => ReactNode): FieldDef[] {
  const isQr = (v: Values) => v.is_qr_payment === true
  return [
    { name: 'code', label: 'Kode', type: 'text', required: true, maxLength: 30, hint: 'Mis. CASH, QRIS, EDC.' },
    { name: 'order_number', label: 'Urutan', type: 'number', required: true, default: 1, hint: 'Urutan tampil di kasir.' },
    { name: 'kind', label: 'Jenis', type: 'select', options: [{ value: 'cash', label: 'Tunai' }, { value: 'custom', label: 'Lainnya' }], hint: 'Kosong = otomatis (kode CASH = Tunai).' },
    { name: 'count_type', label: 'Hitung kas', type: 'select', required: true, default: 'summary', options: [{ value: 'summary', label: 'Ringkas (total)' }, { value: 'detail', label: 'Rinci (per pecahan)' }] },
    { name: 'credit_card_id', label: 'Kartu kredit', type: 'select', ref: { path: '/api/credit-cards', label: (r) => `${r.code} · ${r.name}` }, showWhen: (v) => v.kind !== 'cash', hint: 'Wajib selama integrasi SAP aktif.' },
    { name: 'description', label: 'Deskripsi', type: 'textarea', maxLength: 500 },
    { name: 'store_ids', label: 'Gerai', type: 'custom', default: [], render: stores },
    { name: 'is_qr_payment', label: 'Pembayaran QR', type: 'switch' },
    { name: 'qr_image', label: 'Gambar QR', type: 'custom', noPayload: true, showWhen: isQr, render: qrImage },
    { name: 'is_active', label: 'Aktif', type: 'switch', default: true },
  ]
}
