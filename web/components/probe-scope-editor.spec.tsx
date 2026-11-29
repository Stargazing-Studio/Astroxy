import { selectChoice } from '@/lib/test-controls'
import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { ProbeScopeEditor } from './probe-scope-editor'
import { I18nProvider } from '@/lib/i18n'
import { api } from '@/lib/api'
import type { ProbeScope } from '@/lib/types'
import { probeDraft, probeSettings } from '@/lib/probe-settings'

vi.mock('@/lib/api', () => ({ api: { nodes: { list: vi.fn() }, sources: { list: vi.fn() } } }))
afterEach(() => { cleanup(); vi.resetAllMocks(); localStorage.clear() })
it('selects source scope and preserves an explicitly empty node scope', async () => {
  localStorage.setItem('ep_locale', 'en')
  vi.mocked(api.sources.list).mockResolvedValue([{ id: 'source', name: 'Office source' }] as Awaited<ReturnType<typeof api.sources.list>>)
  vi.mocked(api.nodes.list).mockResolvedValue({ items: [], total: 0 })
  function Form() { const [scope, setScope] = useState<ProbeScope>({ mode: 'all', ids: [] }); return <><ProbeScopeEditor value={scope} onChange={setScope} /><output>{JSON.stringify(probeSettings(probeDraft({ scope }, 'https://center.example')).scope)}</output></> }
  render(<I18nProvider><Form /></I18nProvider>)
  expect(api.nodes.list).not.toHaveBeenCalled()
  await selectChoice(screen.getByLabelText('Authorized check scope'), 'sources' )
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Office source' }))
  expect(screen.getByText('{"mode":"sources","ids":["source"]}')).toBeTruthy()
  await selectChoice(screen.getByLabelText('Authorized check scope'), 'nodes' )
  expect(await screen.findByText('{"mode":"nodes","ids":[]}')).toBeTruthy()
})
