import { useEffect, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router-dom'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ChevronLeft, ChevronRight, Search } from 'lucide-react'
import { api, type StoreRef } from '../../shared/api'
import { inputCls } from '../../shared/ui/controls'
import { fmtQty, fmtSigned, sapDocLabel, typeLabel } from './stockLogic'

type Meta = { page: number; total: number; last_page: number }
type Scope = { store: StoreRef | null; warehouse: StoreRef | null; stores?: StoreRef[]; timezone: string; meta: Meta }
type Item = {
  product_id: string; sku: string; name: string; unit: string
  on_hand: string; committed: string; on_order: string; sap_on_hand: string | null; difference: string | null
}
type Mutation = {
  doc_date: string | null; created_at: string; type: string; qty: string; balance_after: string
  sap_trans_type: number | null; sap_doc_num: string | null
}
type Product = { sku: string; name: string; on_hand: string; sap_on_hand: string | null; sap_checked_at: string | null }

const card = 'rounded-[14px] border border-border bg-surface p-4 md:p-6'
const num = 'px-3 py-2 text-right tabular-nums'
const neg = (s: string) => (s.startsWith('-') ? 'text-danger' : '')
const noWarehouse = 'mt-3 rounded-xl bg-warn-soft px-3 py-2 text-sm text-warn'

const date = (s: string, timeZone: string) => new Date(s).toLocaleDateString('id-ID', { timeZone, day: '2-digit', month: '2-digit', year: 'numeric' })

function Head({ cols, numericFrom }: { cols: string[]; numericFrom: number }) {
  return (
    <thead className="border-b border-border text-muted">
      <tr>{cols.map((c, i) => <th key={c} scope="col" className={`px-3 py-2 font-medium ${i >= numericFrom ? 'text-right' : ''}`}>{c}</th>)}</tr>
    </thead>
  )
}

function Empty({ cols, loading }: { cols: number; loading: boolean }) {
  return <tr><td colSpan={cols} className="px-3 py-6 text-center text-muted">{loading ? 'Memuat…' : '..:: Belum ada data ::..'}</td></tr>
}

function Pager({ meta, onPage }: { meta: Meta; onPage: (p: number) => void }) {
  const btn = 'rounded-lg border border-border p-1.5 disabled:opacity-40'
  return (
    <div className="mt-3 flex items-center justify-between text-sm text-muted">
      <span>{meta.total} data</span>
      <span className="flex items-center gap-2">
        <button type="button" disabled={meta.page <= 1} onClick={() => onPage(meta.page - 1)} aria-label="Halaman sebelumnya" className={btn}><ChevronLeft size={16} aria-hidden="true" /></button>
        Halaman {meta.page} / {meta.last_page}
        <button type="button" disabled={meta.page >= meta.last_page} onClick={() => onPage(meta.page + 1)} aria-label="Halaman berikutnya" className={btn}><ChevronRight size={16} aria-hidden="true" /></button>
      </span>
    </div>
  )
}

export function StockPage() {
  const navigate = useNavigate()
  const [params, setParams] = useSearchParams()
  const storeId = params.get('store_id') ?? ''
  const [q, setQ] = useState('')
  const [page, setPage] = useState(1)
  const [search, setSearch] = useState('')
  useEffect(() => { const t = setTimeout(() => { setSearch(q); setPage(1) }, 300); return () => clearTimeout(t) }, [q])
  const qs = new URLSearchParams({ store_id: storeId, q: search, page: String(page) })
  const list = useQuery({ queryKey: ['stock', storeId, search, page], queryFn: () => api<Scope & { data: Item[] }>(`/api/stock?${qs}`), placeholderData: keepPreviousData })
  const d = list.data
  const to = (id: string) => `/stock/${id}?store_id=${d?.store?.id ?? ''}`

  return (
    <section className={card}>
      <div className="flex flex-wrap items-center gap-3">
        <div className="mr-auto">
          <h1 className="text-xl font-semibold">Saldo Stok</h1>
          {d?.warehouse && <p className="text-sm text-muted">Gudang {d.warehouse.code} · {d.warehouse.name}</p>}
        </div>
        <label className="relative">
          <span className="sr-only">Cari</span>
          <Search size={16} aria-hidden="true" className="absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input type="search" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Cari SKU atau nama" className={`${inputCls} !w-64 pl-9`} />
        </label>
        {d?.stores && (
          <label>
            <span className="sr-only">Gerai</span>
            <select value={d.store?.id ?? ''} onChange={(e) => { setParams({ store_id: e.target.value }); setPage(1) }} className={`${inputCls} !w-auto`}>
              {d.stores.map((s) => <option key={s.id} value={s.id}>{s.code} · {s.name}</option>)}
            </select>
          </label>
        )}
      </div>
      {list.error && <p role="alert" className="mt-3 text-danger">{list.error.message}</p>}
      {d && !d.warehouse && <p className={noWarehouse}>Gerai ini belum terhubung ke gudang.</p>}
      <div className="mt-4 overflow-x-auto">
        <table className="w-full min-w-[720px] text-left text-sm">
          <Head cols={['SKU', 'Nama', 'Satuan', 'Saldo', 'Committed', 'On Order', 'Saldo SAP', 'Selisih']} numericFrom={3} />
          <tbody>
            {!list.error && !d?.data.length && <Empty cols={8} loading={list.isLoading} />}
            {d?.data.map((r) => {
              const diff = fmtSigned(r.difference)
              return (
                <tr key={r.product_id} onClick={() => navigate(to(r.product_id))} className="cursor-pointer border-b border-border last:border-0 hover:bg-surface-2">
                  <td className="px-3 py-2"><Link to={to(r.product_id)} onClick={(e) => e.stopPropagation()} className="font-medium text-primary-text underline">{r.sku}</Link></td>
                  <td className="px-3 py-2">{r.name}</td>
                  <td className="px-3 py-2">{r.unit}</td>
                  <td className={`${num} ${neg(r.on_hand)}`}>{fmtQty(r.on_hand)}</td>
                  <td className={num}>{fmtQty(r.committed)}</td>
                  <td className={num}>{fmtQty(r.on_order)}</td>
                  <td className={`${num} ${neg(r.sap_on_hand ?? '')}`}>{r.sap_on_hand === null ? '-' : fmtQty(r.sap_on_hand)}</td>
                  <td className={`${num} ${diff && diff !== '0' ? 'text-warn' : ''}`}
                    title={diff && diff !== '0' ? 'Saldo easyPOS berbeda dari saldo SAP B1 saat pengecekan terakhir' : undefined}>{diff}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {d && <Pager meta={d.meta} onPage={setPage} />}
    </section>
  )
}

export function StockMutationsPage() {
  const { product } = useParams()
  const [params] = useSearchParams()
  const storeId = params.get('store_id') ?? ''
  const [page, setPage] = useState(1)
  const qs = new URLSearchParams({ store_id: storeId, page: String(page) })
  const list = useQuery({
    queryKey: ['stock', 'mutations', product, storeId, page],
    queryFn: () => api<Scope & { product: Product; data: Mutation[] }>(`/api/stock/${product}/mutations?${qs}`),
  })
  const d = list.data
  const p = d?.product

  return (
    <section className={card}>
      <Link to={`/stock?store_id=${d?.store?.id ?? storeId}`} className="text-sm text-primary-text underline">Kembali ke Saldo Stok</Link>
      <h1 className="mt-2 text-xl font-semibold">Mutasi Stok{p && ` · ${p.sku} · ${p.name}`}</h1>
      {d?.warehouse && p && (
        <p className="mt-1 text-sm text-muted">
          Gudang {d.warehouse.code} · {d.warehouse.name} · Saldo <strong className={neg(p.on_hand) || 'text-text'}>{fmtQty(p.on_hand)}</strong>
          {p.sap_on_hand !== null && <> · Saldo SAP <strong className={neg(p.sap_on_hand) || 'text-text'}>{fmtQty(p.sap_on_hand)}</strong></>}
          {p.sap_checked_at && ` (dicek ${new Date(p.sap_checked_at).toLocaleString('id-ID', { timeZone: d.timezone, dateStyle: 'medium', timeStyle: 'short' })})`}
        </p>
      )}
      {list.error && <p role="alert" className="mt-3 text-danger">{list.error.message}</p>}
      {d && !d.warehouse && <p className={noWarehouse}>Gerai ini belum terhubung ke gudang.</p>}
      <div className="mt-4 overflow-x-auto">
        <table className="w-full min-w-[560px] text-left text-sm">
          <Head cols={['Tanggal', 'Tipe', 'Dokumen SAP', 'Qty', 'Saldo']} numericFrom={3} />
          <tbody>
            {!list.error && !d?.data.length && <Empty cols={5} loading={list.isLoading} />}
            {d?.data.map((m, i) => (
              <tr key={i} className="border-b border-border last:border-0">
                {/* doc_date tanpa jam: tampilkan apa adanya (UTC), jangan digeser zona. */}
                <td className="px-3 py-2 tabular-nums">{m.doc_date ? date(m.doc_date, 'UTC') : date(m.created_at, d.timezone)}</td>
                <td className="px-3 py-2">{typeLabel(m.type)}</td>
                <td className="px-3 py-2">{sapDocLabel(m.sap_trans_type, m.sap_doc_num)}</td>
                <td className={`${num} ${neg(m.qty)}`}>{fmtSigned(m.qty)}</td>
                <td className={`${num} ${neg(m.balance_after)}`}>{fmtQty(m.balance_after)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {d && <Pager meta={d.meta} onPage={setPage} />}
    </section>
  )
}
