import { describe, expect, it } from 'vitest'
import { changeList, payload, toForm, urlChanged, type SapConfig } from './sapLogic'

const saved: SapConfig = {
  enabled: true, endpoint_url: 'https://sap:50000/b1s/v1', db_name: 'SBODEMO', username: 'manager',
  has_password: true, allow_self_signed: false, locked: true, secret_key_ready: true,
}

describe('form konfigurasi SAP', () => {
  it('password tidak pernah diisi dari server', () => {
    expect(toForm(saved).password).toBe('')
  })
  it('garis miring dan /Login bukan pergantian URL', () => {
    expect(urlChanged('https://SAP:50000/b1s/v1/Login/', saved)).toBe(false)
    expect(urlChanged('https://lain:50000/b1s/v1', saved)).toBe(true)
  })
  it('payload merapikan spasi dan hanya menyertakan password akun bila diisi', () => {
    const p = payload({ ...toForm(saved), username: ' manager ' }, '')
    expect(p.username).toBe('manager')
    expect(p).not.toHaveProperty('current_password')
    expect(payload(toForm(saved), 'x').current_password).toBe('x')
  })
  it('ringkasan perubahan tidak memuat password', () => {
    expect(changeList(toForm(saved), saved)).toEqual([])
    const list = changeList({ ...toForm(saved), enabled: false, password: 'rahasia' }, saved)
    expect(list).toEqual(['Integrasi: Aktif → Nonaktif', 'Password SAP: diubah'])
  })
})
