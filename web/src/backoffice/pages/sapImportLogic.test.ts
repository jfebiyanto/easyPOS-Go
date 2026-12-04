import { describe, expect, it } from 'vitest'
import { canStart, canSync, intervalError, isRunning, objectStatus, runStatus, startMessage, type ImportView, type Run } from './sapImportLogic'

const run = (status: string): Run => ({ id: '1', mode: 'initial', trigger: 'manual', status, error: '', created_at: null, finished_at: null, objects: [] })
const view = (over: Partial<ImportView> = {}): ImportView => ({ active: true, initial_imported_at: null, last_synced_at: null, auto_sync: true, interval_minutes: 30, products: 0, customers: 0, runs: [], ...over })

describe('impor SAP', () => {
  it('antre dan berjalan dihitung masih berjalan', () => {
    expect(['queued', 'running', 'success', 'failed', 'cancelled'].map((s) => isRunning(run(s)))).toEqual([true, true, false, false, false])
    expect(isRunning(undefined)).toBe(false)
  })
  it('impor awal hanya boleh dimulai bila aktif, belum pernah sukses, dan tidak ada yang berjalan', () => {
    expect(canStart(view({ runs: [run('failed')] }))).toBe(true)
    expect(canStart(view({ runs: [run('running')] }))).toBe(false)
    expect(canStart(view({ active: false }))).toBe(false)
    expect(canStart(view({ initial_imported_at: '2026-12-03T00:00:00Z' }))).toBe(false)
  })
  it('sinkronisasi hanya setelah impor awal dan saat tidak ada yang berjalan', () => {
    const done = { initial_imported_at: '2026-12-03T00:00:00Z' }
    expect(canSync(view())).toBe(false)
    expect(canSync(view(done))).toBe(true)
    expect(canSync(view({ ...done, runs: [run('queued')] }))).toBe(false)
  })
  it('interval 1 sampai 10080 menit', () => {
    expect(['1', '30', '10080'].map(intervalError)).toEqual(['', '', ''])
    expect(['', '0', '10081', '1.5', 'x'].every((s) => intervalError(s) !== '')).toBe(true)
  })
  it('memperingatkan bila sudah ada produk atau pelanggan', () => {
    expect(startMessage(view())).not.toContain('sudah berisi')
    expect(startMessage(view({ products: 20, customers: 5 }))).toContain('sudah berisi 20 produk dan 5 pelanggan')
  })
  it('status berbahasa Indonesia', () => {
    expect(runStatus('success')).toBe('Berhasil')
    expect(objectStatus('pending')).toBe('Menunggu')
  })
})
