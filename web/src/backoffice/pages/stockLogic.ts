const types: Record<string, string> = {
  opening: 'Saldo awal', sale: 'Penjualan', sale_return: 'Retur penjualan', adjustment: 'Penyesuaian',
  transfer_out: 'Transfer keluar', transfer_in: 'Transfer masuk', purchase: 'Pembelian', purchase_return: 'Retur pembelian',
  goods_receipt: 'Penerimaan barang', goods_issue: 'Pengeluaran barang', production: 'Produksi', sap_other: 'Lainnya (SAP)',
}

const sapDocs: Record<number, string> = {
  13: 'A/R Invoice', 14: 'A/R Credit Memo', 15: 'Delivery', 16: 'Return', 18: 'A/P Invoice', 19: 'A/P Credit Memo',
  20: 'Goods Receipt PO', 21: 'Goods Return', 59: 'Goods Receipt', 60: 'Goods Issue', 67: 'Inventory Transfer',
  202: 'Production Order', 10000071: 'Inventory Posting', 310000001: 'Inventory Opening Balance',
}

export const typeLabel = (t: string) => types[t] ?? t

export const sapDocLabel = (type: number | null, num: string | null) =>
  type === null ? '-' : `${sapDocs[type] ?? `TransType ${type}`} ${num ?? ''}`.trim()

/** String decimal dari server tanpa nol di belakang koma; tidak lewat float. */
export const fmtQty = (s: string) => (s.includes('.') ? s.replace(/\.?0+$/, '') : s)

/** Selisih dan qty mutasi: "+" bila positif, kosong bila null. */
export function fmtSigned(s: string | null): string {
  if (s === null) return ''
  const v = fmtQty(s)
  return v === '0' || v.startsWith('-') ? v : `+${v}`
}
