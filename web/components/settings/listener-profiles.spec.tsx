import { selectChoice } from '@/lib/test-controls'
import { useState } from 'react'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ListenerProfile, SystemHealth } from '@/lib/types'
import { ListenerProfiles } from './listener-profiles'

vi.mock('@/lib/api', () => ({ api: { selections: { list: vi.fn().mockResolvedValue({ items: [], references: {} }), save: vi.fn() }, config: { save: vi.fn(),get:vi.fn() } } }))
afterEach(() => { cleanup(); vi.resetAllMocks(); localStorage.clear() })
const profile: ListenerProfile = { name: 'US residential', bindAddress: '127.0.0.1', portStart: 10001, portEnd: 10001, countries: ['US'], qualityTypes: ['residential'], minQuality: 60, tags: ['stable'], strategy: 'round-robin', stickyEnabled: false, stickyTTLSeconds: 600, dynamicRouting: false, maxDynamicSessions: 1000, apiKeys: [{ name: 'crawler', key: 'test-secret' }], rules: [] }

function mount(profiles = [profile]) {
  vi.mocked(api.config.get).mockResolvedValue({} as never)
  vi.mocked(api.selections.list).mockResolvedValue({ items: [], references: {} })
  localStorage.setItem('ep_locale', 'en')
  const onDirtyChange = vi.fn()
  const saved = vi.fn()
  function App() {
    const [initialProfiles, setProfiles] = useState(profiles)
    return <I18nProvider><ListenerProfiles initialProfiles={initialProfiles} onDirtyChange={onDirtyChange} onSaved={(next, restart) => { setProfiles(next); saved(next, restart) }} health={{ data: { listener: { http: true, socks: true, profiles: [{ name: 'Previously active', bind_address: '127.0.0.1', ports: [9001] }] } } as SystemHealth, loading: false, error: null, refresh: vi.fn() }} /></I18nProvider>
  }
  render(<App />)
  return { onDirtyChange, saved }
}

it('keeps failed edits, patches only profiles and separates running listeners from saved settings', async () => {
  vi.mocked(api.config.save).mockRejectedValueOnce(new Error('listener port overlaps another listener')).mockResolvedValue({ ok: true, requiresReload: true })
  const { onDirtyChange, saved } = mount()
  const input = await screen.findByLabelText('First port') as HTMLInputElement
  fireEvent.change(input, { target: { value: '11001' } })
  fireEvent.change(screen.getByLabelText('Last port'), { target: { value: '11002' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save listener profiles' }))
  expect((await screen.findByRole('alert')).textContent).toContain('overlaps')
  expect(input.value).toBe('11001')
  expect(onDirtyChange).toHaveBeenLastCalledWith(true)
  fireEvent.click(screen.getByRole('button', { name: 'Save listener profiles' }))
  await waitFor(() => expect(saved).toHaveBeenCalledWith([expect.objectContaining({ portStart: 11001, portEnd: 11002, apiKeys: profile.apiKeys, tags: ['stable'] })], true))
  expect(Object.keys(vi.mocked(api.config.save).mock.calls[1][0])).toEqual(['listenerProfiles'])
  expect(await screen.findByText(/Listener profiles saved/)).toBeTruthy()
  expect(screen.getByText('Previously active')).toBeTruthy()
  expect(onDirtyChange).toHaveBeenLastCalledWith(false)
})

it('can remove all profiles and undo a draft removal', async () => {
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: true })
  mount()
  fireEvent.click(await screen.findByRole('button', { name: 'Remove listener from draft' }))
  expect(screen.queryByLabelText('Profile name')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Discard listener edits' }))
  expect(await screen.findByDisplayValue('US residential')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Remove listener from draft' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save listener profiles' }))
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith({ listenerProfiles: [] }))
})

it('adds authenticated profiles with independent rules and a bounded lease TTL', async () => {
  vi.mocked(api.config.save).mockResolvedValue({ ok: true, requiresReload: true })
  mount([])
  fireEvent.click(screen.getByRole('button', { name: 'Add listener' }))
  fireEvent.change(screen.getByLabelText('Profile name'), { target: { value: 'Japan' } })
  fireEvent.change(screen.getByLabelText('Client name'), { target: { value: 'browser' } })
  fireEvent.change(screen.getByLabelText('Client key'), { target: { value: 'japan-secret' } })
  fireEvent.change(screen.getByLabelText('Country codes (comma separated; empty allows all)'), { target: { value: 'jp' } })
  fireEvent.click(screen.getByLabelText('Keep an exit per client key'))
  fireEvent.click(screen.getByLabelText('Allow clients to narrow routing through usernames'))
  fireEvent.change(screen.getByLabelText('Dynamic lease limit (1–10000)'), { target: { value: '20' } })
  fireEvent.change(screen.getByLabelText('Lease TTL (seconds)'), { target: { value: '300' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add domain rule' }))
  fireEvent.change(screen.getByLabelText('Domain match'), { target: { value: '*.example' } })
  await selectChoice(screen.getByLabelText('Action'), 'reject' )
  fireEvent.click(screen.getByRole('button', { name: 'Save listener profiles' }))
  await waitFor(() => expect(api.config.save).toHaveBeenCalledWith({ listenerProfiles: [expect.objectContaining({ countries: ['JP'], bindAddress: '127.0.0.1', stickyEnabled: true, stickyTTLSeconds: 300, dynamicRouting: true, maxDynamicSessions: 20, rules: [{ match: '*.example', action: 'reject' }] })] }))
})
