import { formatDecimal, type Row } from '../../shared/ui/crudLogic'

export const manualTypes = [
  { value: 'discount_amount', label: 'Potongan Tetap (Rp)' },
  { value: 'special_price', label: 'Harga Khusus' },
  { value: 'buy_x_get_y', label: 'Beli X Gratis Y' },
]

const sapTypes: Record<string, string> = { discount_percent: 'Diskon Persen', volume_price: 'Harga Bertingkat' }

export const typeLabel = (t: string): string => manualTypes.find((o) => o.value === t)?.label ?? sapTypes[t] ?? t

const rp = (s: string) => `Rp ${formatDecimal(s).replace(/,00$/, '')}`

/** Ringkasan aturan untuk daftar (port Promotion::ruleSummary). */
export function ruleSummary(r: Row): string {
  if (r.type === 'buy_x_get_y') {
    const bonus = r.get_product ? ` ${r.get_product.name}` : ''
    const max = r.max_applications ? ` · maks. ${r.max_applications}×` : ''
    return `Beli ${r.buy_qty} Gratis ${r.get_qty}${bonus}${max}`
  }
  const base =
    r.type === 'discount_amount' ? `Potongan ${rp(r.value)} /item`
    : r.type === 'special_price' ? `Harga ${rp(r.value)}`
    : r.type === 'discount_percent' ? `Diskon ${String(r.value).replace(/\.?0+$/, '')}%`
    : typeLabel(r.type)
  return r.min_qty > 1 ? `${base} · min. ${r.min_qty}` : base
}

/** Sasaran: produk/merek/grup, ditambah pembatas pelanggan atau price list (hanya dari SAP). */
export function scopeText(r: Row): string {
  const target = r.product?.name ?? (r.brand ? `Merek ${r.brand.name}` : r.product_group ? `Grup ${r.product_group.name}` : 'Semua produk')
  const limits = [
    r.customer_scope === 'customer_group' && `grup pelanggan ${r.customer_ref}`,
    r.customer_scope === 'customer' && `pelanggan ${r.customer_ref}`,
    r.price_list_code && `price list ${r.price_list_code}`,
  ].filter(Boolean)
  return limits.length ? `${target} · ${limits.join(', ')}` : target
}

/** Pindahkan elemen dari indeks `from` ke `to`; indeks di luar rentang tidak mengubah apa pun. */
export function move<T>(list: T[], from: number, to: number): T[] {
  if (from === to || from < 0 || to < 0 || from >= list.length || to >= list.length) return list
  const out = [...list]
  out.splice(to, 0, ...out.splice(from, 1))
  return out
}
