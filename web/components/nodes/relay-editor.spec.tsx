import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { RelayEditor } from './relay-editor'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProxyNode } from '@/lib/types'

vi.mock('@/lib/api', () => ({ api: { nodes: { list: vi.fn(), update: vi.fn() } } }))
afterEach(() => { cleanup(); vi.resetAllMocks(); localStorage.clear() })
it('keeps relay order and retains a failed save for retry', async () => {
  localStorage.setItem('ep_locale', 'en')
  const node = { id: 'exit', name: 'Exit' } as ProxyNode
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [{ id: 'first', name: 'First', protocol: 'HTTP' }, { id: 'second', name: 'Second', protocol: 'SOCKS5' }], total: 2 } as Awaited<ReturnType<typeof api.nodes.list>>)
  const saved = vi.fn()
  vi.mocked(api.nodes.update).mockRejectedValueOnce(new Error('Unavailable')).mockResolvedValueOnce(node)
  render(<I18nProvider><RelayEditor node={node} onSaved={saved} /></I18nProvider>)
  fireEvent.click(await screen.findByRole('button', { name: 'First · HTTP' }))
  fireEvent.click(screen.getByRole('button', { name: 'Second · SOCKS5' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save relay path' }))
  await screen.findByText('Unavailable')
  expect(saved).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Save relay path' }))
  await waitFor(() => expect(saved).toHaveBeenCalledOnce())
  expect(api.nodes.update).toHaveBeenLastCalledWith('exit', { relayIds: ['first', 'second'] })
})
