'use client'

import { Textarea } from '@/components/ui/textarea'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import { useState } from 'react'
import { clientSnippet, ClientLanguage } from '@/lib/client-snippets'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

export function ClientSnippets() {
  const { t } = useI18n()
  const [language, setLanguage] = useState<ClientLanguage>('bash')
  const [socks, setSocks] = useState('socks5h://127.0.0.1:1080')
  const [http, setHttp] = useState('http://127.0.0.1:8081')
  const [target, setTarget] = useState('https://ipinfo.io/ip')
  const [country, setCountry] = useState('')
  const [message, setMessage] = useState('')
  let code = '', error = ''
  try { code = clientSnippet(language, language === 'node' ? http : socks, target, country) }
  catch (err) { error = t(`clientSnippets.errors.${err instanceof Error && ['target', 'entry', 'nodeProxy', 'country'].includes(err.message) ? err.message : 'entry'}`) }
  return <Disclosure className="rounded-2xl border border-border bg-card p-5">
    <DisclosureTitle className="cursor-pointer font-semibold">{t('clientSnippets.title')}</DisclosureTitle>
    <div className="mt-4 space-y-4"><p className="max-w-3xl text-sm text-muted-foreground">{t('clientSnippets.hint')}</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <label className="grid gap-1 text-sm">{t('clientSnippets.language')}<ChoiceSelect className="h-10 rounded-md border border-input bg-background px-3" value={language} onValueChange={value => { setLanguage(value as ClientLanguage); setMessage('') }}><ChoiceOption value="bash">Bash + curl</ChoiceOption><ChoiceOption value="powershell">PowerShell + curl</ChoiceOption><ChoiceOption value="python">Python requests</ChoiceOption><ChoiceOption value="node">Node.js fetch</ChoiceOption></ChoiceSelect></label>
        <label className="grid gap-1 text-sm">{t('clientSnippets.entry')}<Input value={language === 'node' ? http : socks} onChange={e => { (language === 'node' ? setHttp : setSocks)(e.target.value); setMessage('') }} /></label>
        <label className="grid gap-1 text-sm">{t('clientSnippets.target')}<Input value={target} onChange={e => { setTarget(e.target.value); setMessage('') }} /></label>
        <label className="grid gap-1 text-sm">{t('clientSnippets.country')}<Input value={country} maxLength={2} placeholder="JP" onChange={e => { setCountry(e.target.value); setMessage('') }} /></label>
      </div>
      {error ? <p role="alert" className="text-sm text-destructive">{error}</p> : <><Textarea aria-label={t('clientSnippets.code')} readOnly value={code} rows={Math.min(16, code.split('\n').length + 1)} className="w-full resize-y rounded-md border border-input bg-background p-3 font-mono text-sm" spellCheck={false} onFocus={e => e.target.select()} /><Button variant="outline" onClick={async () => { try { await navigator.clipboard.writeText(code); setMessage(t('pac.copied')) } catch { setMessage(t('clientSnippets.manualCopy')) } }}>{t('clientSnippets.copyCode')}</Button></>}
      {message && <p role="status" className="text-sm">{message}</p>}
    </div>
  </Disclosure>
}
