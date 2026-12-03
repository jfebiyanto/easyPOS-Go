export type RunObject = { key: string; label: string; table: string; status: string; fetched: number; created: number; updated: number; unchanged: number; skipped: number }
export type Run = { id: string; mode: string; trigger: string; status: string; error: string; created_at: string | null; finished_at: string | null; objects: RunObject[] }
export type ImportView = { active: boolean; initial_imported_at: string | null; products: number; customers: number; runs: Run[] }

export const isRunning = (r: Run | undefined) => r?.status === 'queued' || r?.status === 'running'

export const canStart = (v: ImportView) => v.active && !v.initial_imported_at && !isRunning(v.runs[0])

export function startMessage(v: ImportView): string {
  const base = 'Master data ditarik dari SAP B1. Setelah impor berhasil, database SAP tidak bisa diganti.'
  if (!v.products && !v.customers) return base
  return `${base} Database ini sudah berisi ${v.products} produk dan ${v.customers} pelanggan: baris berkode sama dibiarkan, dan data contoh sebaiknya dikosongkan dulu.`
}

const runLabels: Record<string, string> = { queued: 'Antre', running: 'Berjalan', success: 'Berhasil', failed: 'Gagal', cancelled: 'Dibatalkan' }
const objectLabels: Record<string, string> = { pending: 'Menunggu', running: 'Berjalan', done: 'Selesai', failed: 'Gagal' }

export const runStatus = (s: string) => runLabels[s] ?? s
export const objectStatus = (s: string) => objectLabels[s] ?? s
