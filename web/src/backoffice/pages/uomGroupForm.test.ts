import { describe, expect, it } from 'vitest'
import { buildPayload, conversionText, initialValues } from '../../shared/ui/crudLogic'
import { uomGroups } from './catalog'

const record = {
  id: 'g1', code: 'DUS-PCS', name: 'Dus - Pcs', base_unit_id: 'pcs', is_active: true,
  lines: [
    { unit_id: 'pcs', alt_qty: '1.000', base_qty: '1.000', is_base: true },
    { unit_id: 'dus', alt_qty: '1.000', base_qty: '12.000', is_base: false },
  ],
}

describe('form UoM group', () => {
  it('tambah: tanpa baris dan aktif', () => {
    expect(initialValues(uomGroups.fields, null)).toMatchObject({ code: '', base_unit_id: '', lines: [], is_active: true })
  })
  it('ubah: baris satuan dasar tidak ikut diedit maupun dikirim', () => {
    const p = buildPayload(uomGroups.fields, initialValues(uomGroups.fields, record), false)
    expect(p.lines).toEqual([{ unit_id: 'dus', alt_qty: '1.000', base_qty: '12.000' }])
  })
  it('kalimat konversi', () => {
    expect(conversionText('1', 'Dus', '12', 'Pcs')).toBe('1 Dus = 12 Pcs')
  })
})
