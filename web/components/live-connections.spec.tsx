import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { LiveConnections } from './live-connections'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { LiveConnection } from '@/lib/types'

vi.mock('@/lib/auth-context', () => ({ useAuth: () => ({ role: 'admin' }) }))
vi.mock('@/lib/api', () => ({ api: { connections: { list: vi.fn(), close: vi.fn() } } }))
const row = { id: 'first', clientName: 'Crawler', target: 'api.example:443', nodeName: 'JP', stage: 'active', attempts: 1, upload: 123, download: 456, uploadRate: 10, downloadRate: 20, startedAt: new Date().toISOString() } as LiveConnection
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en'); vi.mocked(api.connections.list).mockResolvedValue({ items: [row], total: 1 }) })
afterEach(() => { cleanup(); localStorage.clear() })

it('freezes IDs for close confirmation and keeps failure recoverable', async () => {
  vi.mocked(api.connections.close).mockRejectedValueOnce(new Error('retry')).mockResolvedValue({ closed: 1 })
  render(<I18nProvider><LiveConnections /></I18nProvider>)
  fireEvent.click(await screen.findByLabelText('Select connection first'))
  fireEvent.click(screen.getByRole('button', { name: 'Close 1 selected connections' }))
  vi.mocked(api.connections.list).mockResolvedValue({ items: [{ ...row, id: 'second' }], total: 1 })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByLabelText('Select connection second')
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await screen.findByText('retry')
  expect(api.connections.close).toHaveBeenCalledWith(['first'])
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Confirm' })).toBeNull())
})
