export type SapConfig = {
  enabled: boolean; endpoint_url: string; db_name: string; username: string
  has_password: boolean; allow_self_signed: boolean; locked: boolean; secret_key_ready: boolean
  initial_imported_at?: string | null; last_synced_at?: string | null
}
export type SapForm = { enabled: boolean; endpoint_url: string; db_name: string; username: string; password: string; allow_self_signed: boolean }

export const toForm = (c: SapConfig): SapForm => ({
  enabled: c.enabled, endpoint_url: c.endpoint_url, db_name: c.db_name, username: c.username, password: '', allow_self_signed: c.allow_self_signed,
})

export function payload(f: SapForm, accountPassword: string): SapForm & { current_password?: string } {
  const p = { ...f, endpoint_url: f.endpoint_url.trim(), db_name: f.db_name.trim(), username: f.username.trim() }
  return accountPassword ? { ...p, current_password: accountPassword } : p
}

// hanya untuk petunjuk di form; server yang menegakkan
const plainUrl = (u: string) => u.trim().replace(/\/+$/, '').replace(/\/login$/i, '').toLowerCase()
export const urlChanged = (url: string, c: SapConfig) => plainUrl(url) !== plainUrl(c.endpoint_url)

export function changeList(f: SapForm, c: SapConfig): string[] {
  const out: string[] = []
  const add = (label: string, before: string, after: string) => { if (before !== after) out.push(`${label}: ${before || '(kosong)'} → ${after || '(kosong)'}`) }
  const on = (v: boolean) => (v ? 'Aktif' : 'Nonaktif')
  add('Integrasi', on(c.enabled), on(f.enabled))
  if (urlChanged(f.endpoint_url, c)) add('URL', c.endpoint_url, f.endpoint_url.trim())
  add('Database', c.db_name, f.db_name.trim())
  add('Username', c.username, f.username.trim())
  add('Sertifikat self-signed', c.allow_self_signed ? 'Diizinkan' : 'Ditolak', f.allow_self_signed ? 'Diizinkan' : 'Ditolak')
  if (f.password) out.push('Password SAP: diubah')
  return out
}
