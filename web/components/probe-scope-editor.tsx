'use client'

import { Checkbox } from '@/components/ui/checkbox'
import { ChoiceSelect, ChoiceOption } from '@/components/ui/choice-select'
import { useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import type { ProbeScope } from '@/lib/types'

export function ProbeScopeEditor({ value, onChange }: { value?: ProbeScope; onChange: (scope: ProbeScope) => void }) {
  const { t } = useI18n()
  const scope = { mode: value?.mode || 'all', ids: value?.ids ?? [] } as ProbeScope
  const [search, setSearch] = useState('')
  const options = useFetch(async signal => {
    if (scope.mode === 'all') return []
    if (scope.mode === 'sources') return (await api.sources.list(signal)).map(x => ({ id: x.id, name: x.name }))
    return (await api.nodes.list({ search, size: 30 }, signal)).items.map(x => ({ id: x.id, name: x.name }))
  }, [scope.mode, search], { skipInitial: scope.mode === 'all' })
  const toggle = (id: string) => onChange({ ...scope, ids: scope.ids.includes(id) ? scope.ids.filter(x => x !== id) : [...scope.ids, id] })
  return <section className="space-y-3 rounded-lg border p-4">
    <Label htmlFor="probe-scope">{t('probeScope.title')}</Label>
    <ChoiceSelect id="probe-scope" className="h-10 w-full rounded-md border bg-background px-3 text-sm" value={scope.mode} onValueChange={value => { setSearch(''); onChange({ mode: value as ProbeScope['mode'], ids: [] }) }}>
      {(['all', 'sources', 'nodes'] as const).map(mode => <ChoiceOption key={mode} value={mode}>{t(`probeScope.${mode}`)}</ChoiceOption>)}
    </ChoiceSelect>
    <p className="text-sm text-muted-foreground">{t(scope.mode === 'all' ? 'probeScope.allHint' : 'probeScope.hint')}</p>
    {scope.mode !== 'all' && <>
      <Input aria-label={t('probeScope.search')} placeholder={t('probeScope.search')} value={search} onChange={e => setSearch(e.target.value)} />
      {scope.ids.length > 0 && <div className="space-y-1">{scope.ids.map(id => <div key={id} className="flex items-center justify-between gap-2 text-sm"><span className="min-w-0 break-all">{options.data?.find(x => x.id === id)?.name ?? id}</span><Button type="button" size="sm" variant="ghost" onClick={() => toggle(id)} aria-label={`${t('probeScope.remove')} ${id}`}>×</Button></div>)}</div>}
      {options.loading && <p role="status" className="text-sm text-muted-foreground">{t('common.loading')}</p>}
      {options.error ? <p role="alert" className="text-sm text-destructive">{options.error}<Button type="button" variant="link" onClick={() => void options.refresh()}>{t('common.retry')}</Button></p> : <div className="max-h-48 space-y-2 overflow-y-auto">{options.data?.filter(x => !scope.ids.includes(x.id) && (scope.mode === 'nodes' || x.name.toLowerCase().includes(search.toLowerCase()))).map(x => <label key={x.id} className="flex items-center gap-2 text-sm"><Checkbox  checked={false} disabled={scope.ids.length >= 500} onCheckedChange={() => toggle(x.id)} /><span className="break-all">{x.name}</span></label>)}</div>}
      <p className="text-sm text-muted-foreground">{t('probeScope.selected')}: {scope.ids.length} / 500</p>
    </>}
  </section>
}
