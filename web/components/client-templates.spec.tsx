import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import { ClientTemplates } from './client-templates'

vi.mock('@/lib/api', () => ({ api: { config: { get: vi.fn(), save: vi.fn() } } }))
afterEach(() => { cleanup(); vi.resetAllMocks(); localStorage.clear() })
it('preserves a rejected template and saves only its section on retry', async () => {
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.config.get).mockResolvedValue({ subscriptionTemplates: { singBox: '', mihomo: '' } } as never)
  vi.mocked(api.config.save).mockRejectedValueOnce(new Error('Template cannot override outbounds')).mockResolvedValueOnce({ ok: true, requiresReload: false })
  render(<I18nProvider><ClientTemplates /></I18nProvider>)
  const input = await screen.findByLabelText('sing-box JSON')
  fireEvent.change(input, { target: { value: '{"outbounds":[]}' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save client templates' }))
  expect((await screen.findByRole('alert')).textContent).toContain('cannot override')
  expect((input as HTMLTextAreaElement).value).toContain('outbounds')
  fireEvent.change(input, { target: { value: '{"route":{"rules":[]}}' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save client templates' }))
  await waitFor(() => expect(api.config.save).toHaveBeenLastCalledWith({ subscriptionTemplates: { singBox: '{"route":{"rules":[]}}', mihomo: '' } }))
  expect(await screen.findByText('Templates saved. New downloads use these settings.')).toBeTruthy()
})
