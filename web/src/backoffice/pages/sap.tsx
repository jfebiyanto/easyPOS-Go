import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import * as Dialog from '@radix-ui/react-dialog'
import { api, type Me } from '../../shared/api'
import { FormField, Switch, inputCls } from '../../shared/ui/controls'
import { fieldErrors } from '../../shared/ui/crudLogic'
import { useToast } from '../../shared/ui/overlays'
import { changeList, payload, toForm, urlChanged, type SapConfig, type SapForm } from './sapLogic'

const primaryBtn = 'rounded-xl bg-primary px-5 py-2.5 text-sm font-medium text-on-primary hover:bg-primary-hover disabled:opacity-60'
const secondaryBtn = 'rounded-xl border border-border px-4 py-2.5 text-sm hover:bg-surface-2 disabled:opacity-60'

function warning(f: SapForm, c: SapConfig): string {
  if (c.enabled && !f.enabled) return 'Selama integrasi mati, transaksi tidak dikirim ke SAP B1 dan data easyPOS bisa berbeda dengan SAP B1. Sinkronisasi terjadwal berhenti.'
  if (!c.enabled && f.enabled) return 'Transaksi yang dibuat selama integrasi mati tidak dikirim mundur ke SAP B1.'
  return ''
}

export function SapConfigPage({ me }: { me: Me }) {
  const allowed = !!me.permissions['admin.company.update-sap']?.visible
  const qc = useQueryClient()
  const toast = useToast()
  const { data, error } = useQuery({ queryKey: ['sap-config'], queryFn: () => api<{ data: SapConfig }>('/api/sap/config'), enabled: allowed })
  const cfg = data?.data
  const [form, setForm] = useState<SapForm | null>(null)
  const [editing, setEditing] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const [account, setAccount] = useState('')
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [result, setResult] = useState<{ ok: boolean; message: string } | null>(null)
  useEffect(() => { if (cfg) setForm(toForm(cfg)) }, [cfg])

  const set = (patch: Partial<SapForm>) => { setForm((f) => f && { ...f, ...patch }); setErrors({}); setResult(null) }
  const fail = (e: Error) => { const fe = fieldErrors(e); setErrors(fe); if (!Object.keys(fe).length) toast(e.message, 'error') }
  const close = () => { setConfirming(false); setAccount('') }

  const save = useMutation({
    mutationFn: () => api<{ data: SapConfig }>('/api/sap/config', { method: 'PUT', body: payload(form!, account) }),
    onSuccess: (r) => { qc.invalidateQueries({ queryKey: ['me'] }); qc.setQueryData(['sap-config'], r); setForm(toForm(r.data)); setEditing(false); close(); setErrors({}); toast('Konfigurasi SAP B1 disimpan.') },
    // kesalahan selain password akun ditampilkan di form, jadi dialog ditutup
    onError: (e) => { fail(e); if (!fieldErrors(e).current_password) close() },
  })
  const test = useMutation({
    mutationFn: () => {
      const { enabled: _, ...body } = payload(form!, '')
      return api<{ data: { ok: boolean; message: string } }>('/api/sap/test', { method: 'POST', body })
    },
    onSuccess: (r) => setResult(r.data),
    onError: fail,
  })

  if (!allowed) return <p role="alert" className="text-danger">Hanya Owner yang dapat mengatur koneksi SAP B1.</p>
  if (error) return <p role="alert" className="text-danger">{error.message}</p>
  if (!cfg || !form) return <p className="text-muted">Memuat…</p>

  const off = cfg.locked && !editing
  const changes = changeList(form, cfg)
  const needPassword = cfg.has_password && urlChanged(form.endpoint_url, cfg)

  function submit(e: React.FormEvent) {
    e.preventDefault()
    setErrors({})
    if (cfg!.locked && changes.length) setConfirming(true)
    else save.mutate()
  }

  const text = (name: 'endpoint_url' | 'db_name' | 'username' | 'password', label: string, opts: { type?: string; hint?: string; disabled?: boolean; placeholder?: string } = {}) => (
    <FormField label={label} hint={opts.hint} error={errors[name]} full={name === 'endpoint_url'}>
      {({ id, describedBy, invalid }) => (
        <input id={id} aria-describedby={describedBy} aria-invalid={invalid} type={opts.type ?? 'text'} placeholder={opts.placeholder}
          autoComplete={name === 'password' ? 'new-password' : 'off'} disabled={off || opts.disabled}
          value={form[name]} onChange={(e) => set({ [name]: e.target.value })} className={inputCls} />
      )}
    </FormField>
  )

  return (
    <form onSubmit={submit} className="max-w-3xl rounded-[14px] border border-border bg-surface p-4 md:p-6">
      <h1 className="text-xl font-semibold">Konfigurasi SAP B1</h1>
      <p className="mt-1 text-sm text-muted">Koneksi ke SAP Business One lewat Service Layer.</p>
      {!cfg.secret_key_ready && (
        <p role="alert" className="mt-3 rounded-xl bg-warn-soft px-3 py-2 text-sm text-warn">
          Password SAP belum bisa disimpan: server belum punya <code>EASYPOS_SECRET_KEY</code>.
        </p>
      )}
      {cfg.locked && (
        <p className="mt-3 rounded-xl bg-surface-2 px-3 py-2 text-sm text-muted">Impor awal sudah dilakukan. Database tidak bisa diganti, dan perubahan lain perlu password akun Anda.</p>
      )}

      <label className="my-4 flex items-center gap-3 text-sm font-medium">
        <Switch checked={form.enabled} onChange={(v) => set({ enabled: v })} disabled={off} label="Aktifkan integrasi SAP B1" />
        Aktifkan integrasi SAP B1
      </label>
      <div className="grid gap-x-4 sm:grid-cols-2">
        {text('endpoint_url', 'URL Service Layer', { placeholder: 'https://server-sap:50000/b1s/v1' })}
        {text('db_name', 'Database (CompanyDB)', { disabled: cfg.locked })}
        {text('username', 'Username SAP')}
        {text('password', 'Password SAP', {
          type: 'password',
          hint: needPassword ? 'URL berubah: password wajib diisi lagi.' : cfg.has_password ? 'Kosongkan bila tidak diganti.' : undefined,
        })}
      </div>
      <label className="mb-4 flex items-center gap-3 text-sm">
        <Switch checked={form.allow_self_signed} onChange={(v) => set({ allow_self_signed: v })} disabled={off} label="Izinkan sertifikat self-signed" />
        Izinkan sertifikat self-signed (hanya untuk server SAP di jaringan tepercaya)
      </label>

      {errors.sap_connection && <p role="alert" className="mb-3 rounded-xl bg-danger-soft px-3 py-2 text-sm text-danger">{errors.sap_connection}</p>}
      {result && (
        <p role={result.ok ? 'status' : 'alert'} className={`mb-3 rounded-xl px-3 py-2 text-sm ${result.ok ? 'bg-primary-soft text-primary-text' : 'bg-danger-soft text-danger'}`}>
          {result.message}
        </p>
      )}

      <div className="flex flex-wrap gap-2">
        {off ? (
          <button type="button" key="unlock" onClick={() => setEditing(true)} className={secondaryBtn}>Ubah Koneksi SAP</button>
        ) : (
          <>
            <button type="submit" disabled={save.isPending || (cfg.locked && !changes.length)} className={primaryBtn}>{save.isPending ? 'Menyimpan…' : 'Simpan'}</button>
            <button type="button" disabled={test.isPending} onClick={() => { setErrors({}); setResult(null); test.mutate() }} className={secondaryBtn}>
              {test.isPending ? 'Menguji…' : 'Uji koneksi'}
            </button>
            {cfg.locked && <button type="button" onClick={() => { setForm(toForm(cfg)); setEditing(false); setErrors({}); setResult(null) }} className={secondaryBtn}>Batal</button>}
          </>
        )}
      </div>

      <Dialog.Root open={confirming} onOpenChange={(o) => !o && close()}>
        <Dialog.Portal>
          <Dialog.Overlay className="fixed inset-0 z-40 bg-black/50" />
          <Dialog.Content className="fixed left-1/2 top-1/2 z-50 w-[calc(100vw-2rem)] max-w-md -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-border bg-surface p-6 text-text shadow-xl">
            <Dialog.Title className="text-lg font-semibold">Simpan perubahan koneksi?</Dialog.Title>
            <Dialog.Description className="mt-1 text-sm text-muted">Periksa perubahan, lalu isi password akun easyPOS Anda.</Dialog.Description>
            <ul className="mt-3 list-disc break-all pl-5 text-sm">{changes.map((c) => <li key={c}>{c}</li>)}</ul>
            {warning(form, cfg) && <p className="mt-3 rounded-xl bg-warn-soft px-3 py-2 text-sm text-warn">{warning(form, cfg)}</p>}
            {/* form terpisah (portal) agar Enter tidak menyimpan lewat form halaman */}
            <form className="mt-4" onSubmit={(e) => { e.preventDefault(); e.stopPropagation(); save.mutate() }}>
              <FormField label="Password akun easyPOS" required error={errors.current_password}>
                {({ id, describedBy, invalid }) => (
                  <input id={id} aria-describedby={describedBy} aria-invalid={invalid} type="password" autoComplete="current-password"
                    value={account} onChange={(e) => setAccount(e.target.value)} className={inputCls} />
                )}
              </FormField>
              <div className="flex justify-end gap-2">
                <button type="button" onClick={close} className={secondaryBtn}>Batal</button>
                <button type="submit" disabled={save.isPending || !account} className={primaryBtn}>{save.isPending ? 'Menyimpan…' : 'Simpan'}</button>
              </div>
            </form>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog.Root>
    </form>
  )
}
