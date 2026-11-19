import { expect, it } from 'vitest'
import { probeDraft, probeSettings } from './probe-settings'

it.each([null, [], ['https://echo.example/ip']])('preserves source IP settings when renaming: %s', (source_ip_urls) => {
  const draft = probeDraft({ id: 'old', source_ip_urls }, 'https://controller.example')
  draft.name = 'Renamed'
  expect(probeSettings(draft).source_ip_urls).toEqual(source_ip_urls)
})

it('lets the operator explicitly switch from file settings to defaults or custom URLs', () => {
  const draft = probeDraft({ id: 'old', source_ip_urls: null }, 'https://controller.example')
  draft.inheritSource = false
  expect(probeSettings(draft).source_ip_urls).toEqual([])
  draft.sourceText = ' https://echo.example/ip \n'
  expect(probeSettings(draft).source_ip_urls).toEqual(['https://echo.example/ip'])
})
