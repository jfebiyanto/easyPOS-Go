import { describe, expect, it } from 'vitest'
import { buildPayload, initialValues } from '../../shared/ui/crudLogic'
import { paymentTypeFields, toggleId } from './paymentLogic'

const fields = paymentTypeFields(() => null, () => null)

describe('formulir tipe pembayaran', () => {
  it('nilai awal tipe baru', () => {
    expect(initialValues(fields, null)).toMatchObject({ order_number: 1, count_type: 'summary', store_ids: [], is_active: true, is_qr_payment: false })
  })
  it('payload: gerai ikut, gambar QR tidak, jenis kosong jadi null', () => {
    const p = buildPayload(fields, { ...initialValues(fields, null), code: 'QRIS', is_qr_payment: true, store_ids: ['a'] }, true)
    expect(p).toMatchObject({ code: 'QRIS', kind: null, order_number: 1, store_ids: ['a'], is_qr_payment: true })
    expect(p).not.toHaveProperty('qr_image')
  })
  it('tunai tidak mengirim kartu kredit', () => {
    expect(buildPayload(fields, { ...initialValues(fields, null), kind: 'cash', credit_card_id: 'k' }, true)).not.toHaveProperty('credit_card_id')
  })
  it('edit memakai nilai record', () => {
    expect(initialValues(fields, { code: 'EDC', store_ids: ['a', 'b'], order_number: 2, is_active: false })).toMatchObject({ store_ids: ['a', 'b'], order_number: 2, is_active: false })
  })
  it('centang gerai bolak-balik', () => {
    expect(toggleId(['a'], 'b')).toEqual(['a', 'b'])
    expect(toggleId(['a', 'b'], 'a')).toEqual(['b'])
  })
})
