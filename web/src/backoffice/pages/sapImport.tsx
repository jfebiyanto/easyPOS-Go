import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, type Me } from '../../shared/api'
import { ConfirmDialog, useToast } from '../../shared/ui/overlays'
import { canStart, isRunning, objectStatus, runStatus, startMessage, type ImportView, type Run } from './sapImportLogic'

const primaryBtn = 'rounded-xl bg-primary px-5 py-2.5 text-sm font-medium text-on-primary hover:bg-primary-hover disabled:opacity-60'
const secondaryBtn = 'rounded-xl border border-border px-4 py-2.5 text-sm hover:bg-surface-2 disabled:opacity-60'
const card = 'rounded-[14px] border border-border bg-surface p-4 md:p-6'

const when = (s: string | null) => (s ? new Date(s).toLocaleString('id-ID', { dateStyle: 'medium', timeStyle: 'short' }) : '-')
const badge = (s: string) => `inline-block rounded-lg px-2 py-0.5 text-xs font-medium ${s === 'failed' ? 'bg-danger-soft text-danger' : s === 'cancelled' ? 'bg-warn-soft text-warn' : s === 'running' || s === 'queued' ? 'bg-primary-soft text-primary-text' : 'bg-surface-2 text-text'}`

function Progress({ run }: { run: Run }) {
  const head = ['Objek', 'Status', 'Diambil', 'Baru', 'Diubah', 'Tetap', 'Dilewati']
  return (
    <section className={card} aria-live="polite">
      <div className="flex flex-wrap items-center gap-3">
        <h2 className="text-lg font-semibold">Progres terakhir</h2>
        <span className={badge(run.status)}>{runStatus(run.status)}</span>
        <span className="text-sm text-muted">Dimulai {when(run.created_at)}</span>
      </div>
      {run.error && <p role="alert" className="mt-3 break-words rounded-xl bg-danger-soft px-3 py-2 text-sm text-danger">{run.error}</p>}
      <div className="mt-3 overflow-x-auto">
        <table className="w-full min-w-[640px] text-left text-sm">
          <thead className="border-b border-border text-muted">
            <tr>{head.map((h, i) => <th key={h} scope="col" className={`px-2 py-2 font-medium ${i > 1 ? 'text-right' : ''}`}>{h}</th>)}</tr>
          </thead>
          <tbody>
            {run.objects.map((o) => (
              <tr key={o.key} className="border-b border-border last:border-0">
                <th scope="row" className="px-2 py-2 font-medium">{o.label} <span className="font-normal text-muted">{o.table}</span></th>
                <td className="px-2 py-2"><span className={badge(o.status)}>{objectStatus(o.status)}</span></td>
                {[o.fetched, o.created, o.updated, o.unchanged, o.skipped].map((n, i) => <td key={i} className="px-2 py-2 text-right tabular-nums">{n}</td>)}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="mt-3 text-sm text-muted">Alasan baris yang dilewati karena kesalahan data dicatat di log server.</p>
    </section>
  )
}

export function SapImportPage({ me }: { me: Me }) {
  const allowed = !!me.permissions['admin.sap-import.index']?.visible
  const qc = useQueryClient()
  const toast = useToast()
  const [confirming, setConfirming] = useState(false)
  const { data, error } = useQuery({
    queryKey: ['sap-runs'], queryFn: () => api<{ data: ImportView }>('/api/sap/runs'), enabled: allowed,
    refetchInterval: (q) => (isRunning(q.state.data?.data.runs[0]) ? 2000 : false),
  })
  const send = useMutation({
    mutationFn: (path: 'start' | 'cancel') => api<{ data: ImportView }>(path === 'start' ? '/api/sap/runs' : '/api/sap/runs/cancel',
      { method: 'POST', body: path === 'start' ? { mode: 'initial' } : undefined }),
    onSuccess: (r) => qc.setQueryData(['sap-runs'], r),
    onError: (e: Error) => toast(e.message, 'error'),
    onSettled: () => setConfirming(false),
  })

  if (!allowed) return <p role="alert" className="text-danger">Impor data tersedia untuk Owner setelah integrasi SAP B1 diaktifkan. <Link to="/sap/config" className="underline">Buka konfigurasi</Link></p>
  if (error) return <p role="alert" className="text-danger">{error.message}</p>
  const v = data?.data
  if (!v) return <p className="text-muted">Memuat…</p>
  const [latest, ...older] = v.runs

  return (
    <div className="flex max-w-5xl flex-col gap-4">
      <section className={card}>
        <h1 className="text-xl font-semibold">Impor Data SAP B1</h1>
        <p className="mt-1 text-sm text-muted">
          {v.initial_imported_at
            ? `Impor awal selesai ${when(v.initial_imported_at)}.`
            : 'Impor awal menarik grup pajak, gudang, kartu kredit, grup produk, merek, satuan, pelanggan, produk, dan daftar harga retail.'}
        </p>
        <div className="mt-4 flex flex-wrap gap-2">
          {!v.initial_imported_at && (
            <button type="button" disabled={!canStart(v) || send.isPending} onClick={() => setConfirming(true)} className={primaryBtn}>Mulai impor awal</button>
          )}
          {isRunning(latest) && <button type="button" disabled={send.isPending} onClick={() => send.mutate('cancel')} className={secondaryBtn}>Batalkan</button>}
        </div>
      </section>

      {latest ? <Progress run={latest} /> : <p className={`${card} text-sm text-muted`}>Belum pernah ada impor.</p>}

      {older.length > 0 && (
        <section className={card}>
          <h2 className="text-lg font-semibold">Riwayat sebelumnya</h2>
          <ul className="mt-2 divide-y divide-border text-sm">
            {older.map((r) => (
              <li key={r.id} className="flex flex-wrap items-center gap-3 py-2">
                <span className={badge(r.status)}>{runStatus(r.status)}</span>
                <span>{when(r.created_at)}</span>
                {r.error && <span className="break-all text-muted">{r.error}</span>}
              </li>
            ))}
          </ul>
        </section>
      )}

      <ConfirmDialog open={confirming} title="Mulai impor awal?" message={startMessage(v)} confirmLabel="Mulai impor"
        busy={send.isPending} onConfirm={() => send.mutate('start')} onCancel={() => setConfirming(false)} />
    </div>
  )
}
