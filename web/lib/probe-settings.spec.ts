import { expect, it } from 'vitest'
import { probeDraft, probeSettings } from './probe-settings'

it('preserves inherited, disabled and independent scenario choices', () => {
  for (const scenarios of [null, [], [{ name: 'app', url: 'https://app.example', kind: 'http' as const, successStatus: 200, successText: '', regionBlockedText: '', timeoutSeconds: 5, ttlSeconds: 900 }]]) {
    expect(probeSettings(probeDraft({ scenarios }, 'https://controller.example')).scenarios).toEqual(scenarios)
  }
})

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

it('preserves independent response conditions when editing a probe', () => {
  const targets = [{ url: 'https://check.example/body', status: 200, bodyContains: 'expected' }]
  const draft = probeDraft({ check_targets: targets }, 'https://controller.example')
  expect(probeSettings(draft).check_targets).toEqual(targets)
  draft.check_targets = []
  expect(probeSettings(draft).check_targets).toEqual([])
})
