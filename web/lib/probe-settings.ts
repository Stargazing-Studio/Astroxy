import type { ProbeAgent, ProbeSettings } from './types'

export type ProbeDraft = Omit<Partial<ProbeAgent>, 'interval_s' | 'timeout_s' | 'concurrency'> & {
  interval_s: string
  timeout_s: string
  concurrency: string
  sourceText: string
  targetsText: string
  echoText: string
  inheritEcho: boolean
  inheritSource: boolean
}

export function probeDraft(agent: Partial<ProbeAgent>, controller: string): ProbeDraft {
  return {
    name: '', region: '', expected_ip: '', enabled: true,
    ...agent,
    interval_s: String(agent.interval_s ?? 300),
    timeout_s: String(agent.timeout_s ?? 0),
    concurrency: String(agent.concurrency ?? 0),
    controller: agent.controller || controller,
    sourceText: agent.source_ip_urls?.join('\n') ?? '',
    inheritSource: Boolean(agent.id) && agent.source_ip_urls == null,
    targetsText: agent.targets?.join('\n') ?? '',
    echoText: agent.echo_urls?.join('\n') ?? '',
    inheritEcho: agent.echo_urls == null,
  }
}

const urls = (text: string) => text.split('\n').map((s) => s.trim()).filter(Boolean)

export function probeSettings(draft: ProbeDraft): ProbeSettings {
  return {
    name: draft.name?.trim() ?? '', region: draft.region?.trim() ?? '',
    expected_ip: draft.expected_ip?.trim() ?? '', enabled: draft.enabled ?? true,
    interval_s: draft.interval_s.trim() ? Number(draft.interval_s) : NaN, controller: draft.controller?.trim() ?? '',
    source_ip_urls: draft.inheritSource ? null : urls(draft.sourceText), targets: urls(draft.targetsText),
    echo_urls: draft.inheritEcho ? null : urls(draft.echoText),
    timeout_s: draft.timeout_s.trim() ? Number(draft.timeout_s) : NaN, concurrency: draft.concurrency.trim() ? Number(draft.concurrency) : NaN,
  }
}
