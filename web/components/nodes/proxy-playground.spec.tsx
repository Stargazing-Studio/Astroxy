import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ProxyPlayground } from './proxy-playground'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'

vi.mock('@/lib/api', () => ({ api: { nodes: { request: vi.fn() } } }))
beforeEach(() => { vi.resetAllMocks(); localStorage.setItem('ep_locale', 'en') })
afterEach(() => { cleanup(); localStorage.clear() })

it('sends the selected node request and renders upstream errors as text', async () => {
  vi.mocked(api.nodes.request).mockResolvedValue({ status: 403, body: '<script>alert(1)</script>', headers: {}, truncated: false, binary: false, timings: { total: 23 } })
  render(<I18nProvider><ProxyPlayground nodeId="node" /></I18nProvider>)
  fireEvent.change(screen.getByLabelText('Target URL'), { target: { value: 'https://target.example/' } })
  fireEvent.change(screen.getByLabelText('Request headers (JSON, optional)'), { target: { value: '{bad json' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  expect(api.nodes.request).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Request headers (JSON, optional)'), { target: { value: '{"Accept":"application/json"}' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await screen.findByText('HTTP 403')
  expect(screen.getByText('<script>alert(1)</script>')).toBeTruthy()
  expect(document.querySelector('script')).toBeNull()
  expect(api.nodes.request).toHaveBeenCalledWith('node', expect.objectContaining({ headers: { Accept: 'application/json' } }), expect.any(AbortSignal))
})

it('aborts an outstanding request when closing the drawer', async () => {
  vi.mocked(api.nodes.request).mockImplementation(() => new Promise(() => {}))
  const { unmount } = render(<I18nProvider><ProxyPlayground nodeId="node" /></I18nProvider>)
  fireEvent.change(screen.getByLabelText('Target URL'), { target: { value: 'https://target.example/' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await waitFor(() => expect(api.nodes.request).toHaveBeenCalledOnce())
  const signal = vi.mocked(api.nodes.request).mock.calls[0][2]
  unmount(); expect(signal?.aborted).toBe(true)
})
