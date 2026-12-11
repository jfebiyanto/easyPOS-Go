import { expect, test } from 'vitest'
import { fmtQty, fmtSigned, sapDocLabel, typeLabel } from './stockLogic'

test('label tipe mutasi dan dokumen SAP', () => {
  expect(typeLabel('transfer_out')).toBe('Transfer keluar')
  expect(typeLabel('sap_other')).toBe('Lainnya (SAP)')
  expect(sapDocLabel(67, '1002')).toBe('Inventory Transfer 1002')
  expect(sapDocLabel(999, '5')).toBe('TransType 999 5')
  expect(sapDocLabel(59, null)).toBe('Goods Receipt')
  expect(sapDocLabel(null, null)).toBe('-')
})

test('format qty dan selisih', () => {
  expect(fmtSigned('0.500')).toBe('+0.5')
  expect(fmtSigned('-2.000')).toBe('-2')
  expect(fmtSigned('0.000')).toBe('0')
  expect(fmtSigned(null)).toBe('')
  expect(fmtQty('100.000')).toBe('100')
  expect(fmtQty('100')).toBe('100')
})
