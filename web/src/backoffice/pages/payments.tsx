import { QrCode } from 'lucide-react'
import type { Me } from '../../shared/api'
import { useOptions } from '../../shared/ui/controls'
import { ActiveBadge, CrudPage, type CrudConfig } from '../../shared/ui/CrudPage'
import type { CustomCtx, Row } from '../../shared/ui/crudLogic'
import { ImageUpload } from '../../shared/ui/ImageUpload'
import { paymentTypeFields, toggleId } from './paymentLogic'

/* ---------- Kartu Kredit ---------- */
const creditCards: CrudConfig = {
  title: 'Kartu Kredit', noun: 'kartu kredit', path: '/api/credit-cards', permKey: 'admin.credit-cards.index',
  columns: [{ key: 'code', label: 'Kode' }, { key: 'name', label: 'Nama' }, { key: 'gl_account', label: 'Akun GL', render: (r) => r.gl_account ?? '—' }],
  fields: [
    { name: 'code', label: 'Kode', type: 'text', required: true, maxLength: 20 },
    { name: 'name', label: 'Nama', type: 'text', required: true, maxLength: 150 },
    { name: 'gl_account', label: 'Akun GL', type: 'text', maxLength: 25 },
  ],
  noStatusFilter: true,
}
export const CreditCardsPage = ({ me }: { me: Me }) => <CrudPage me={me} cfg={creditCards} />

/* ---------- Tipe Pembayaran ---------- */
function StoresField({ values, set, errors, disabled }: CustomCtx) {
  const opts = useOptions({ path: '/api/stores', label: (r) => `${r.code} · ${r.name}` })
  const ids = (values.store_ids as string[]) ?? []
  return (
    <fieldset className="mb-4" disabled={disabled}>
      <legend className="mb-1 text-sm font-medium">Dipakai di gerai <span aria-hidden="true" className="text-danger">*</span></legend>
      <div className="grid gap-1 rounded-xl border border-border bg-surface-2 p-3 sm:grid-cols-2">
        {opts.length === 0 && <p className="text-sm text-muted">Belum ada gerai.</p>}
        {opts.map((o) => (
          <label key={o.value} className="flex items-center gap-2 text-sm">
            <input type="checkbox" className="accent-primary" checked={ids.includes(o.value)} onChange={() => set(toggleId(ids, o.value))} />
            {o.label}
          </label>
        ))}
      </div>
      {errors.store_ids && <p role="alert" className="mt-1 text-xs text-danger">{errors.store_ids}</p>}
    </fieldset>
  )
}

function QrImageField({ record, disabled, refresh }: CustomCtx) {
  if (!record?.is_qr_payment) return <p className="mb-4 text-sm text-muted">Simpan dulu sebagai pembayaran QR yang nonaktif, buka lagi, unggah gambar QR, lalu aktifkan.</p>
  return (
    <div className="mb-4">
      <p className="mb-1 text-sm font-medium">Gambar QR</p>
      <ImageUpload endpoint={`/api/payment-types/${record.id}/qr-image`} url={record.qr_image_url} alt={`QR ${record.code}`} icon={QrCode} disabled={disabled} refresh={refresh} />
    </div>
  )
}

const paymentTypes: CrudConfig = {
  title: 'Tipe Pembayaran', noun: 'tipe pembayaran', path: '/api/payment-types', permKey: 'admin.payment-types.index',
  searchHint: 'Cari kode atau deskripsi',
  columns: [
    { key: 'order_number', label: 'Urutan' }, { key: 'code', label: 'Kode' },
    { key: 'kind', label: 'Jenis', render: (r) => <>{r.kind === 'cash' ? 'Tunai' : 'Lainnya'}{r.is_qr_payment && ' · QR'}</> },
    { key: 'credit_card', label: 'Kartu kredit', render: (r) => r.credit_card?.name ?? '—' },
    { key: 'stores', label: 'Gerai', render: (r) => (r.stores as Row[] | undefined)?.map((s) => s.code).join(', ') || '—' },
    { key: 'is_active', label: 'Status', render: (r) => <ActiveBadge active={r.is_active} /> },
  ],
  fields: paymentTypeFields((c) => <StoresField {...c} />, (c) => <QrImageField {...c} />),
  wide: true,
}
export const PaymentTypesPage = ({ me }: { me: Me }) => <CrudPage me={me} cfg={paymentTypes} />
