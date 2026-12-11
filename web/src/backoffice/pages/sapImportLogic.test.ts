import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { StockSync } from './sapImport'
import { canStart, canSync, intervalError, isRunning, objectStatus, runStatus, startMessage, stockSyncText, type ImportView, type Run } from './sapImportLogic'

const run = (status: string): Run => ({ id: '1', mode: 'initial', trigger: 'manual', status, error: '', created_at: null, finished_at: null, objects: [] })
const view = (over: Partial<ImportView> = {}): ImportView => ({ active: true, initial_imported_at: null, last_synced_at: null, auto_sync: true, interval_minutes: 30, products: 0, customers: 0, runs: [], stock_synced_at: null, stock_sync_error: '', timezone: 'Asia/Jakarta', ...over })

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
  it('sinkronisasi stok terakhir ditulis dalam zona company', () => {
    expect(stockSyncText(view())).toBe('Sinkronisasi stok terakhir: -')
    expect(stockSyncText(view({ stock_synced_at: '2026-12-03T20:00:00Z' }))).toMatch(/4 Des 2026.*03\.00/)
  })
  it('info sinkron stok dan peringatan error tampil', () => {
    const html = (over: Partial<ImportView>) => renderToStaticMarkup(createElement(StockSync, { view: view(over) }))
    expect(html({})).toBe('')
    const shown = html({ initial_imported_at: '2026-12-03T00:00:00Z', stock_sync_error: 'stok tertahan' })
    expect(shown).toContain('Sinkronisasi stok terakhir')
    expect(shown).toMatch(/role="alert"[^>]*>stok tertahan</)
  })
  it('status berbahasa Indonesia', () => {
    expect(runStatus('success')).toBe('Berhasil')
    expect(objectStatus('pending')).toBe('Menunggu')
  })
})
