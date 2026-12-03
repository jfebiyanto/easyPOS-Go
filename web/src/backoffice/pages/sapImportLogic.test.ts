import { describe, expect, it } from 'vitest'
import { canStart, isRunning, objectStatus, runStatus, startMessage, type ImportView, type Run } from './sapImportLogic'

const run = (status: string): Run => ({ id: '1', mode: 'initial', trigger: 'manual', status, error: '', created_at: null, finished_at: null, objects: [] })
const view = (over: Partial<ImportView> = {}): ImportView => ({ active: true, initial_imported_at: null, products: 0, customers: 0, runs: [], ...over })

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
  it('memperingatkan bila sudah ada produk atau pelanggan', () => {
    expect(startMessage(view())).not.toContain('sudah berisi')
    expect(startMessage(view({ products: 20, customers: 5 }))).toContain('sudah berisi 20 produk dan 5 pelanggan')
  })
  it('status berbahasa Indonesia', () => {
    expect(runStatus('success')).toBe('Berhasil')
    expect(objectStatus('pending')).toBe('Menunggu')
  })
})
