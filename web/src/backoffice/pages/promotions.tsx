import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, GripVertical } from 'lucide-react'
import { api, type Me } from '../../shared/api'
import { ActiveBadge, CrudPage, type CrudConfig } from '../../shared/ui/CrudPage'
import type { CustomCtx, FieldDef, Row, Values } from '../../shared/ui/crudLogic'
import { useToast } from '../../shared/ui/overlays'
import { ProductPicker } from './pricelists'
import { allTypes, isSapType, manualTypes, move, ruleSummary, scopeText, typeLabel } from './promotionLogic'

/* ---------- Promosi ---------- */
function ProductField({ ctx, name, label, hint }: { ctx: CustomCtx; name: string; label: string; hint: string }) {
  const id = String(ctx.values[name] ?? '')
  const res = useQuery({ queryKey: ['product', id], queryFn: () => api<{ data: Row }>(`/api/products/${id}`), enabled: !!id, staleTime: 30_000 })
  // Data SAP yang terkunci bisa bertipe lain; tampilkan apa adanya.
  const picked: Row | null = id ? (res.data?.data ?? { id, sku: '…', name: 'Memuat' }) : null
  const err = ctx.errors[name]
  return (
    <div className="mb-4">
      <p className="mb-1 text-sm font-medium">{label}</p>
      <ProductPicker value={picked} disabled={ctx.disabled} onPick={(p) => ctx.set(p?.id ?? '')} />
      <p role={err ? 'alert' : undefined} className={`mt-1 text-xs ${err ? 'text-danger' : 'text-muted'}`}>{err || hint}</p>
    </div>
  )
}

const productField = (name: string, label: string, hint: string, showWhen?: (v: Values) => boolean): FieldDef => ({
  name, label, type: 'custom', default: '', showWhen,
  render: (c) => <ProductField ctx={c} name={name} label={label} hint={hint} />,
})

const isBuyXGetY = (v: Values) => v.type === 'buy_x_get_y'
const manual = (v: Values) => !isSapType(v.type)
const manualPrice = (v: Values) => manual(v) && !isBuyXGetY(v)

/** Tipe dan aturan promosi SAP ditampilkan sebagai teks: tipenya tidak bisa dipilih di sini. */
function SapRule({ record }: CustomCtx) {
  if (!record || !isSapType(record.type)) return null
  return (
    <div className="mb-4 rounded-xl bg-warn-soft px-3 py-2 text-sm text-warn">
      <p className="font-medium">{typeLabel(record.type)} dari SAP B1</p>
      <p>{ruleSummary(record)}</p>
      <p>{scopeText(record)}</p>
    </div>
  )
}

export const promotionFields: FieldDef[] = [
  { name: 'code', label: 'Kode', type: 'text', required: true, maxLength: 30 },
  { name: 'name', label: 'Nama', type: 'text', required: true, maxLength: 150 },
  { name: 'sap_rule', label: 'Aturan SAP', type: 'custom', noPayload: true, render: (c) => <SapRule {...c} /> },
  { name: 'type', label: 'Tipe', type: 'select', required: true, options: manualTypes, default: 'discount_amount', showWhen: manual },
  { name: 'value', label: 'Nilai (Rp)', type: 'money', showWhen: manualPrice, hint: 'Potongan per item, atau harga khusus per item.' },
  productField('product_id', 'Produk', 'Wajib untuk Harga Khusus dan Beli X Gratis Y. Kosong = semua produk.'),
  { name: 'min_qty', label: 'Min qty', type: 'number', default: 1, showWhen: manualPrice },
  { name: 'buy_qty', label: 'Beli (X)', type: 'number', required: true, showWhen: isBuyXGetY },
  { name: 'get_qty', label: 'Gratis (Y)', type: 'number', required: true, showWhen: isBuyXGetY, hint: 'Jumlah bonus tiap kelipatan X.' },
  productField('get_product_id', 'Produk bonus', 'Kosong = sama dengan produk yang dibeli.', isBuyXGetY),
  { name: 'max_applications', label: 'Maks. kelipatan', type: 'number', showWhen: isBuyXGetY, hint: 'Kosong = tanpa batas.' },
  { name: 'starts_at', label: 'Mulai', type: 'datetime', hint: 'Kosong = tanpa batas.' },
  { name: 'ends_at', label: 'Berakhir', type: 'datetime', hint: 'Kosong = tanpa batas.' },
  { name: 'description', label: 'Deskripsi', type: 'textarea', maxLength: 500 },
  { name: 'is_active', label: 'Aktif', type: 'switch', default: true },
]

const day = (s: string | null, empty: string) => (s ? new Date(`${s}Z`).toLocaleDateString('id-ID') : empty)

const promotions: CrudConfig = {
  title: 'Promosi', noun: 'promosi', path: '/api/promotions', permKey: 'admin.promotions.index',
  columns: [
    { key: 'code', label: 'Kode' }, { key: 'name', label: 'Nama' },
    { key: 'type', label: 'Tipe', render: (r) => <>{typeLabel(r.type)}{r.source === 'sap' && <span className="ml-1 rounded-full bg-warn-soft px-2 py-0.5 text-xs text-warn">SAP</span>}</> },
    { key: 'rule', label: 'Aturan', render: (r) => <>{ruleSummary(r)}<div className="text-xs text-muted">{scopeText(r)}</div></> },
    { key: 'starts_at', label: 'Periode', render: (r) => `${day(r.starts_at, '—')} s.d. ${day(r.ends_at, '∞')}` },
    { key: 'is_active', label: 'Status', render: (r) => <ActiveBadge active={r.is_active} /> },
  ],
  fields: promotionFields,
  filters: [{ name: 'type', all: 'Semua tipe', options: allTypes }],
  locked: (r) => r.source === 'sap',
  wide: true,
}
export const PromotionsPage = ({ me }: { me: Me }) => <CrudPage me={me} cfg={promotions} />

/* ---------- Hierarki Promosi ---------- */
type Hierarchy = { order: string[]; sources: { key: string; label: string }[] }

export function PromotionHierarchyPage({ me }: { me: Me }) {
  const qc = useQueryClient()
  const toast = useToast()
  const canWrite = !(me.permissions['admin.promotion-hierarchy.edit']?.readOnly ?? true)
  const q = useQuery({ queryKey: ['promotion-hierarchy'], queryFn: () => api<{ data: Hierarchy }>('/api/promotion-hierarchy') })
  const [order, setOrder] = useState<string[]>([])
  const [drag, setDrag] = useState<number | null>(null)
  const saved = q.data?.data.order
  useEffect(() => { if (saved) setOrder(saved) }, [saved])

  const save = useMutation({
    mutationFn: () => api('/api/promotion-hierarchy', { method: 'PUT', body: { order } }),
    onSuccess: () => { toast('Hierarki promosi disimpan.'); void qc.invalidateQueries({ queryKey: ['promotion-hierarchy'] }) },
    onError: (e) => toast(e.message, 'error'),
  })

  const label = (k: string) => q.data?.data.sources.find((s) => s.key === k)?.label ?? k
  const dirty = !!saved && saved.join() !== order.join()
  const arrow = 'rounded-lg border border-border p-1.5 hover:bg-surface disabled:opacity-40'

  return (
    <section className="max-w-3xl rounded-[14px] border border-border bg-surface p-4 md:p-6">
      <h1 className="text-xl font-semibold">Hierarki Promosi</h1>
      <p className="mt-1 text-sm text-muted">
        Bila satu barang memenuhi beberapa diskon, sumber paling atas yang menghasilkan diskon yang dipakai; nilainya tidak dibandingkan dengan sumber di bawahnya.
        Dalam sumber yang sama, diskon terbesar menang.
      </p>
      {!canWrite && <p className="mt-3 rounded-xl bg-warn-soft px-3 py-2 text-sm text-warn">Anda hanya dapat melihat data ini.</p>}
      {q.error && <p role="alert" className="mt-3 text-danger">{q.error.message}</p>}
      {q.isLoading && <p className="mt-3 text-muted">Memuat…</p>}
      <ol className="my-4 flex flex-col gap-2">
        {order.map((k, i) => (
          <li key={k} draggable={canWrite}
            onDragStart={(e) => { e.dataTransfer.setData('text/plain', k); setDrag(i) }} onDragEnd={() => setDrag(null)}
            onDragOver={(e) => { if (drag !== null) e.preventDefault() }}
            onDrop={(e) => { e.preventDefault(); if (drag !== null) setOrder(move(order, drag, i)); setDrag(null) }}
            className={`flex items-center gap-3 rounded-xl border border-border bg-surface-2 px-3 py-2 text-sm ${canWrite ? 'cursor-move' : ''} ${drag === i ? 'opacity-50' : ''}`}>
            {canWrite && <GripVertical size={16} aria-hidden="true" className="text-muted" />}
            <span className="w-6 font-semibold tabular-nums">{i + 1}.</span>
            <span className="flex-1">{label(k)}</span>
            {canWrite && (
              <>
                <button type="button" className={arrow} disabled={i === 0} aria-label={`Naikkan ${label(k)}`} onClick={() => setOrder(move(order, i, i - 1))}><ArrowUp size={16} aria-hidden="true" /></button>
                <button type="button" className={arrow} disabled={i === order.length - 1} aria-label={`Turunkan ${label(k)}`} onClick={() => setOrder(move(order, i, i + 1))}><ArrowDown size={16} aria-hidden="true" /></button>
              </>
            )}
          </li>
        ))}
      </ol>
      {canWrite && (
        <button type="button" disabled={!dirty || save.isPending} onClick={() => save.mutate()} className="rounded-xl bg-primary px-5 py-2.5 text-sm font-medium text-on-primary hover:bg-primary-hover disabled:opacity-60">
          {save.isPending ? 'Menyimpan…' : 'Simpan'}
        </button>
      )}
    </section>
  )
}
