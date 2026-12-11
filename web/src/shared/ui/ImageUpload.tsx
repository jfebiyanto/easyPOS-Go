import { useRef, useState } from 'react'
import { ImagePlus, type LucideIcon } from 'lucide-react'
import { api, ApiError } from '../api'
import { useToast } from './overlays'

/** Pratinjau + unggah/hapus gambar lewat endpoint tersendiri (POST/DELETE multipart field `image`). */
export function ImageUpload({ endpoint, url, alt, icon: Icon, disabled, refresh }: {
  endpoint: string; url?: string | null; alt: string; icon: LucideIcon; disabled?: boolean; refresh: () => void
}) {
  const toast = useToast()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function upload(file: File) {
    setBusy(true); setError('')
    const body = new FormData()
    body.append('image', file)
    try { await api(endpoint, { method: 'POST', body }); toast('Gambar diunggah.'); refresh() }
    catch (e) { setError(e instanceof ApiError ? (e.errors.image?.[0] ?? e.message) : 'Gagal mengunggah.') }
    finally { setBusy(false); if (input.current) input.current.value = '' }
  }
  async function remove() {
    setBusy(true); setError('')
    try { await api(endpoint, { method: 'DELETE' }); toast('Gambar dihapus.'); refresh() }
    catch (e) { setError(e instanceof Error ? e.message : 'Gagal menghapus.') }
    finally { setBusy(false) }
  }
  return (
    <div>
      <div className="flex size-48 items-center justify-center overflow-hidden rounded-2xl border border-border bg-surface-2">
        {url ? <img src={url} alt={alt} className="size-full object-contain" /> : <Icon size={48} aria-hidden="true" className="text-muted" />}
      </div>
      <p className="mt-2 text-xs text-muted">JPG, PNG, atau WebP, maksimal 2 MB.</p>
      {error && <p role="alert" className="mt-2 text-sm text-danger">{error}</p>}
      {!disabled && (
        <div className="mt-3 flex gap-2">
          <input ref={input} type="file" accept="image/jpeg,image/png,image/webp" className="sr-only" aria-label="Pilih file gambar"
            onChange={(e) => { const f = e.target.files?.[0]; if (f) void upload(f) }} />
          <button type="button" disabled={busy} onClick={() => input.current?.click()} className="flex items-center gap-2 rounded-xl border border-border px-3 py-2 text-sm hover:bg-surface-2 disabled:opacity-60">
            <ImagePlus size={16} aria-hidden="true" /> {url ? 'Ganti gambar' : 'Unggah gambar'}
          </button>
          {url && (
            <button type="button" disabled={busy} onClick={() => void remove()} className="rounded-xl border border-border px-3 py-2 text-sm text-danger hover:bg-surface-2 disabled:opacity-60">Hapus gambar</button>
          )}
        </div>
      )}
    </div>
  )
}
