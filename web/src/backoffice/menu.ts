import { Boxes, Building2, Cable, Coins, CreditCard, DownloadCloud, Wallet, Store, UserCog, Warehouse, CalendarCheck, FileText, Hash, LayoutDashboard, Layers, ListOrdered, Percent, Receipt, Ruler, Scale, RotateCcw, Settings, ShoppingBag, Tags, Truck, Users, UsersRound, type LucideIcon } from 'lucide-react'

export type MenuItem = { key: string; label: string; path: string; icon: LucideIcon }
export type MenuGroup = { label: string; items: MenuItem[] }

// key = route key gaya Laravel; tampil bila me.permissions[key].visible.
export const menu: MenuGroup[] = [
  { label: 'Ringkasan', items: [{ key: 'admin.dashboard.index', label: 'Ringkasan', path: '/', icon: LayoutDashboard }] },
  {
    label: 'Penjualan',
    items: [
      { key: 'admin.sales.index', label: 'Penjualan', path: '/sales', icon: Receipt },
      { key: 'admin.sales-returns.index', label: 'Retur Penjualan', path: '/sales-returns', icon: RotateCcw },
    ],
  },
  {
    label: 'Katalog',
    items: [
      { key: 'admin.products.index', label: 'Produk', path: '/products', icon: ShoppingBag },
      { key: 'admin.groups.index', label: 'Grup Produk', path: '/product-groups', icon: Layers },
      { key: 'admin.brands.index', label: 'Merek', path: '/brands', icon: Tags },
      { key: 'admin.units.index', label: 'Satuan', path: '/units', icon: Ruler },
      { key: 'admin.uom-groups.index', label: 'UoM Group', path: '/uom-groups', icon: Scale },
    ],
  },
  {
    label: 'Harga & Promo',
    items: [
      { key: 'admin.price-lists.index', label: 'Daftar Harga', path: '/price-lists', icon: Tags },
      { key: 'admin.promotions.index', label: 'Promosi', path: '/promotions', icon: Percent },
      { key: 'admin.promotion-hierarchy.edit', label: 'Hierarki Promosi', path: '/promotion-hierarchy', icon: ListOrdered },
    ],
  },
  {
    label: 'Pelanggan',
    items: [
      { key: 'admin.customer-groups.index', label: 'Grup Pelanggan', path: '/customer-groups', icon: UsersRound },
      { key: 'admin.customers.index', label: 'Pelanggan', path: '/customers', icon: Users },
    ],
  },
  {
    label: 'Stok',
    items: [
      { key: 'admin.stock.index', label: 'Saldo Stok', path: '/stock', icon: Warehouse },
      { key: 'admin.stock-review.index', label: 'Review Stok', path: '/stock-review', icon: Boxes },
      { key: 'admin.stock-adjustments.index', label: 'Penyesuaian Stok', path: '/stock-adjustments', icon: FileText },
      { key: 'admin.stock-transfer-shipments.index', label: 'Transfer Stok', path: '/stock-transfers', icon: Truck },
    ],
  },
  {
    label: 'Perusahaan',
    items: [
      { key: 'admin.company.edit', label: 'Profil', path: '/company', icon: Building2 },
      { key: 'admin.stores.index', label: 'Gerai', path: '/stores', icon: Store },
      { key: 'admin.warehouses.index', label: 'Gudang', path: '/warehouses', icon: Warehouse },
      { key: 'admin.users.index', label: 'Pengguna', path: '/users', icon: UserCog },
    ],
  },
  {
    label: 'Keuangan',
    items: [
      { key: 'admin.tax-groups.index', label: 'Grup Pajak', path: '/tax-groups', icon: Percent },
      { key: 'admin.currencies.index', label: 'Mata Uang', path: '/currencies', icon: Coins },
      { key: 'admin.credit-cards.index', label: 'Kartu Kredit', path: '/credit-cards', icon: CreditCard },
      { key: 'admin.payment-types.index', label: 'Tipe Pembayaran', path: '/payment-types', icon: Wallet },
    ],
  },
  {
    label: 'SAP B1',
    items: [
      { key: 'admin.company.update-sap', label: 'Konfigurasi SAP', path: '/sap/config', icon: Cable },
      { key: 'admin.sap-import.index', label: 'Impor Data', path: '/sap/import', icon: DownloadCloud },
    ],
  },
  {
    label: 'Sistem',
    items: [
      { key: 'admin.eod.index', label: 'End of Day', path: '/eod', icon: CalendarCheck },
      { key: 'admin.numberings.index', label: 'Penomoran', path: '/numberings', icon: Hash },
      { key: 'admin.settings-view.index', label: 'Konfigurasi Sistem', path: '/settings', icon: Settings },
    ],
  },
]

export const allItems = menu.flatMap((g) => g.items)
