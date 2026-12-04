import { describe, expect, it } from 'vitest'
import { buildPayload, initialValues, type FieldDef } from '../../shared/ui/crudLogic'
import { isSapType, move, ruleSummary, scopeText } from './promotionLogic'

describe('ringkasan promosi', () => {
  it('per tipe', () => {
    expect(ruleSummary({ type: 'discount_amount', value: '2500.00', min_qty: 3 })).toBe('Potongan Rp 2.500 /item · min. 3')
    expect(ruleSummary({ type: 'special_price', value: '12500.50', min_qty: 1 })).toBe('Harga Rp 12.500,50')
    expect(ruleSummary({ type: 'discount_percent', value: '10.00', min_qty: 1 })).toBe('Diskon 10%')
    expect(ruleSummary({ type: 'buy_x_get_y', buy_qty: 2, get_qty: 1, get_product: { name: 'Kue' }, max_applications: 3 })).toBe('Beli 2 Gratis 1 Kue · maks. 3×')
  })
  it('promosi SAP', () => {
    expect(ruleSummary({ type: 'volume_price', tiers: [{ min_qty: 1, price: 4500 }, { min_qty: 2.5, price: 4250.56 }] }))
      .toBe('≥1: Rp 4.500 · ≥2,5: Rp 4.250,56')
    expect(isSapType('volume_price') && isSapType('discount_percent') && !isSapType('special_price')).toBe(true)
  })
  it('sasaran', () => {
    expect(scopeText({ product: null })).toBe('Semua produk')
    expect(scopeText({ brand: { name: 'ABC' }, customer_scope: 'customer_group', customer_ref: 'VIP', price_list_code: 'PL1' }))
      .toBe('Merek ABC · grup pelanggan VIP, price list PL1')
  })
})

describe('urutan hierarki', () => {
  it('memindahkan elemen dan mengabaikan indeks di luar rentang', () => {
    expect(move(['a', 'b', 'c'], 2, 0)).toEqual(['c', 'a', 'b'])
    expect(move(['a', 'b', 'c'], 0, 2)).toEqual(['b', 'c', 'a'])
    expect(move(['a', 'b'], 0, -1)).toEqual(['a', 'b'])
    expect(move(['a', 'b'], 1, 2)).toEqual(['a', 'b'])
  })
})

describe('field datetime', () => {
  it('bolak-balik UTC server <-> input lokal tanpa bergeser', () => {
    const fields: FieldDef[] = [{ name: 'starts_at', label: 'Mulai', type: 'datetime' }]
    const v = initialValues(fields, { starts_at: '2026-03-15T17:30:00' })
    expect(buildPayload(fields, v, false).starts_at).toBe('2026-03-15T17:30:00.000Z')
    expect(buildPayload(fields, initialValues(fields, { starts_at: null }), false).starts_at).toBeNull()
  })
})
