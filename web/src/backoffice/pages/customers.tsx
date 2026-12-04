import type { Me } from '../../shared/api'
import { ActiveBadge, CrudPage, SapStatus, type CrudConfig } from '../../shared/ui/CrudPage'
import type { FieldDef, Row } from '../../shared/ui/crudLogic'

const active: FieldDef = { name: 'is_active', label: 'Aktif', type: 'switch', default: true }
const activeCol = { key: 'is_active', label: 'Status', render: (r: Row) => <ActiveBadge active={r.is_active} /> }
const groupRef = { path: '/api/customer-groups', label: (r: Row) => `${r.code} · ${r.name}` }
const notFromSap = (r: Row) => r.source !== 'sap'
const sapBadge = (r: Row) => r.source === 'sap' && <span className="ml-1 rounded-full bg-warn-soft px-2 py-0.5 text-xs text-warn">SAP</span>

/* ---------- Grup Pelanggan ---------- */
const customerGroups: CrudConfig = {
  title: 'Grup Pelanggan', noun: 'grup pelanggan', path: '/api/customer-groups', permKey: 'admin.customer-groups.index',
  columns: [
    { key: 'code', label: 'Kode' },
    { key: 'name', label: 'Nama', render: (r) => <>{r.name}{sapBadge(r)}</> },
    { key: 'is_default', label: 'Default', render: (r) => (r.is_default ? 'Ya' : '—') },
    activeCol,
  ],
  fields: [
    { name: 'code', label: 'Kode', type: 'text', required: true, maxLength: 30 },
    { name: 'name', label: 'Nama', type: 'text', required: true, maxLength: 150 },
    { name: 'is_default', label: 'Grup default', type: 'switch', hint: 'Nilai awal pelanggan baru. Hanya satu; yang lain otomatis dilepas.' },
    active,
  ],
  canDelete: (r) => notFromSap(r) && !r.is_default,
}
export const CustomerGroupsPage = ({ me }: { me: Me }) => <CrudPage me={me} cfg={customerGroups} />

/* ---------- Pelanggan ---------- */
const customers: CrudConfig = {
  title: 'Pelanggan', noun: 'pelanggan', path: '/api/customers', permKey: 'admin.customers.index',
  searchHint: 'Cari kode, nama, atau telepon',
  columns: [
    { key: 'code', label: 'Kode', render: (r) => r.code ?? '—' },
    { key: 'name', label: 'Nama', render: (r) => <>{r.name}{sapBadge(r)}</> },
    { key: 'phone', label: 'Telepon', render: (r) => r.phone ?? '—' },
    { key: 'customer_group', label: 'Grup', render: (r) => r.customer_group?.name ?? '—' },
    { key: 'is_member', label: 'Member', render: (r) => (r.is_member ? 'Ya' : '—') },
    activeCol,
  ],
  fields: [
    { name: 'name', label: 'Nama', type: 'text', required: true, maxLength: 150 },
    { name: 'code', label: 'Kode', type: 'text', maxLength: 30, hint: 'Opsional.' },
    { name: 'phone', label: 'Telepon', type: 'text', maxLength: 30 },
    { name: 'email', label: 'Email', type: 'email', maxLength: 150 },
    { name: 'customer_group_id', label: 'Grup pelanggan', type: 'select', ref: groupRef, hint: 'Saat tambah, kosong = grup default.' },
    { name: 'address', label: 'Alamat', type: 'textarea', maxLength: 500 },
    { name: 'is_member', label: 'Member', type: 'switch', default: true, hint: 'Pelanggan default gerai selalu non-member.' },
    active,
  ],
  filters: [{ name: 'customer_group_id', all: 'Semua grup', ref: groupRef }],
  canDelete: notFromSap,
  wide: true,
}
const sapGroupRef = { ...groupRef, path: '/api/customer-groups?source=sap' }
// saat integrasi SAP aktif: hanya grup SAP, kode diisi SAP, dan status kirim ditampilkan
const sapCustomers: CrudConfig = {
  ...customers,
  columns: [...customers.columns, {
    key: 'sap_sync_status', label: 'SAP',
    render: (r) => (r.source !== 'sap' && !r.sap_sync_status
      ? <span className="block max-w-64 text-xs text-muted">Belum dikirim. Simpan ulang untuk mengirim.</span>
      : <SapStatus status={r.sap_sync_status} error={r.sap_sync_error} />),
  }],
  fields: [
    ...customers.fields.map((f): FieldDef => {
      if (f.name === 'code') return { ...f, hint: 'Diganti CardCode dari SAP setelah terkirim, lalu terkunci.', disabledWhen: (v) => !!v.sap_synced_at }
      if (f.name === 'customer_group_id') return { ...f, ref: sapGroupRef, hint: 'Grup dari SAP B1. Saat tambah, kosong = grup default.' }
      return f
    }),
    { name: 'sap_synced_at', label: '', type: 'text', noPayload: true, showWhen: () => false },
  ],
}
export const CustomersPage = ({ me }: { me: Me }) => <CrudPage me={me} cfg={me.permissions['admin.sap-import.index']?.visible ? sapCustomers : customers} />
