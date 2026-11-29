'use client'

import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useEffect, useId, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import type { ProxyRequestResult } from '@/lib/types'

export function ProxyPlayground({ nodeId }: { nodeId: string }) {
  const id = useId()
  const { t } = useI18n()
  const [url, setURL] = useState('')
  const [method, setMethod] = useState('GET')
  const [headers, setHeaders] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [result, setResult] = useState<ProxyRequestResult | null>(null)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  const send = async () => {
    if (active.current) return
    let parsed: unknown
    try { parsed = JSON.parse(headers || '{}'); if (!parsed || Array.isArray(parsed) || typeof parsed !== 'object' || Object.values(parsed).some(v => typeof v !== 'string')) throw new Error() } catch { setError(t('playground.invalidHeaders')); return }
    const controller = new AbortController(); active.current = controller
    setBusy(true); setError(''); setResult(null)
    try { const response = await api.nodes.request(nodeId, { url, method, headers: parsed as Record<string, string> }, controller.signal); if (!controller.signal.aborted) setResult(response) } catch (e) { if (!controller.signal.aborted) setError(e instanceof Error ? e.message : t('playground.failed')) } finally { if (active.current === controller) { active.current = null; setBusy(false) } }
  }
  return <div className="space-y-4">
    <p className="text-sm text-muted-foreground">{t('playground.hint')}</p>
    <fieldset disabled={busy} className="space-y-3">
      <div className="space-y-1"><label htmlFor={`${id}-url`} className="text-sm font-medium">{t('playground.url')}</label><Input id={`${id}-url`} type="url" value={url} onChange={e => setURL(e.target.value)} maxLength={2048} placeholder="https://example.com/" /></div>
      <div className="space-y-1"><label htmlFor={`${id}-method`} className="text-sm font-medium">{t('playground.method')}</label><ChoiceSelect id={`${id}-method`} value={method} onValueChange={value => setMethod(value)} className="h-10 w-full rounded-md border bg-background px-3 text-sm"><ChoiceOption value="GET">GET</ChoiceOption><ChoiceOption value="HEAD">HEAD</ChoiceOption></ChoiceSelect></div>
      <div className="space-y-1"><label htmlFor={`${id}-headers`} className="text-sm font-medium">{t('playground.headers')}</label><Textarea id={`${id}-headers`} value={headers} onChange={e => setHeaders(e.target.value)} maxLength={65536} autoComplete="off" spellCheck={false} placeholder={'{"Accept":"application/json"}'} /></div>
    </fieldset>
    <div className="flex gap-2"><Button type="button" disabled={busy || !url} onClick={() => void send()}>{busy ? t('playground.running') : t('playground.send')}</Button>{busy && <Button type="button" variant="outline" onClick={() => { active.current?.abort(); setError(t('playground.cancelled')) }}>{t('common.cancel')}</Button>}</div>
    {error && <p role="alert" className="break-words text-sm text-destructive">{error}</p>}
    {result && <section className="space-y-3 text-sm" aria-label={t('playground.result')}>
      <h3 className="text-base font-semibold">{result.status ? `HTTP ${result.status}` : t('playground.noResponse')}</h3>
      {result.error && <p role="alert" className="break-words text-destructive">{result.error}</p>}
      <dl className="grid grid-cols-2 gap-x-3 gap-y-2">{Object.entries(result.timings).map(([stage, ms]) => <div key={stage}><dt className="text-muted-foreground">{t(`playground.timings.${stage}`)}</dt><dd>{ms} ms</dd></div>)}</dl>
      {result.certificate && <p className="break-words">{result.certificate.protocol} · {result.certificate.subject}<br />{result.certificate.issuer}<br />{t('playground.expires')}: {new Date(result.certificate.expires).toLocaleString()}</p>}
      <Disclosure><DisclosureTitle className="cursor-pointer">{t('playground.responseHeaders')}</DisclosureTitle><pre className="mt-2 max-h-60 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3">{JSON.stringify(result.headers, null, 2)}</pre></Disclosure>
      {result.binary ? <p>{t('playground.binary')}</p> : <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-all rounded-md bg-muted p-3">{result.body || t('playground.empty')}</pre>}
      {result.truncated && <p className="text-muted-foreground">{t('playground.truncated')}</p>}
    </section>}
  </div>
}
