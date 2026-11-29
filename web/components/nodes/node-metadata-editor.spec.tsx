import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { NodeMetadataEditor } from './node-metadata-editor'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { ProxyNode } from '@/lib/types'

vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'operator' }) }))
vi.mock('@/lib/api', () => ({ api: { nodes: { update: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en') })
afterEach(() => { cleanup(); localStorage.clear() })

it('keeps failed metadata edits and saves retention independently of health', async () => {
  const saved = vi.fn()
  vi.mocked(api.nodes.update).mockRejectedValueOnce(new Error('storage unavailable')).mockResolvedValue({ id: 'node' } as ProxyNode)
  render(<I18nProvider><NodeMetadataEditor node={{ id: 'node', status: 'unavailable', asset: { vendor: 'Original' } } as ProxyNode} onSaved={saved} /></I18nProvider>)
  fireEvent.click(screen.getByLabelText('Retain node from automatic cleanup'))
  fireEvent.change(screen.getByLabelText('Vendor'), { target: { value: 'New vendor' } })
  fireEvent.change(screen.getByLabelText('Contract expiry date (UTC)'), { target: { value: '2027-01-02' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save node information' }))
  expect((await screen.findByRole('alert')).textContent).toBe('storage unavailable')
  expect(saved).not.toHaveBeenCalled()
  expect((screen.getByLabelText('Vendor') as HTMLInputElement).value).toBe('New vendor')
  fireEvent.click(screen.getByRole('button', { name: 'Save node information' }))
  await waitFor(() => expect(saved).toHaveBeenCalledOnce())
  expect(api.nodes.update).toHaveBeenLastCalledWith('node', { pinned: false, retained: true, asset: { vendor: 'New vendor', expiresAt: '2027-01-02T23:59:59Z' } })
})
