import { selectChoice } from '@/lib/test-controls'
import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { PACBuilder } from './pac-builder'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'

vi.mock('@/lib/api', () => ({ api: { system: { health: vi.fn() }, sub: { pac: vi.fn() } } }))
afterEach(() => { cleanup(); localStorage.clear(); vi.restoreAllMocks() })

it('builds a separate PAC URL from a running profile without proxy credentials', async () => {
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.system.health).mockResolvedValue({ ok: true, listener: { http: false, socks: false, profiles: [{ name: 'Tokyo', ports: [12001], bind_address: '127.0.0.1' }] } })
  const { container } = render(<I18nProvider><PACBuilder token="feed-token" base="https://pool.example/api/sub" /></I18nProvider>)
  const details = container.querySelector('details')!; details.open = true; fireEvent(details, new Event('toggle'))

  await selectChoice(screen.getByLabelText('Running listener'), 'Tokyo' )
  fireEvent.change(screen.getByLabelText('Listener host or IP reachable by the client'), { target: { value: 'proxy.example' } })
  await waitFor(() => expect((screen.getByLabelText('PAC URL') as HTMLInputElement).value).toBe('https://pool.example/api/sub/pac?token=feed-token&host=proxy.example&profile=Tokyo'))
})
