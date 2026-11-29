'use client'

import { useEffect, useRef, useState } from 'react'
import { api } from '@/lib/api'
import { useFetch } from '@/hooks/use-fetch'
import { useI18n } from '@/lib/i18n'
import { useUnsavedChanges } from '@/lib/navigation-guard'
import type { Source } from '@/lib/types'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'

export function SourceCatalog({ sources, onAdded, disabled }: { sources: Source[]; onAdded: () => void; disabled?: boolean }) {
  const { t } = useI18n()
  const [opened, setOpened] = useState(false)
  return <Disclosure onToggle={event => { if (event.currentTarget.open) setOpened(true) }} className="rounded-2xl border border-border bg-card p-5">
    <DisclosureTitle>{t('sourceCatalog.title')}</DisclosureTitle>
    {opened && <CatalogOptions sources={sources} onAdded={onAdded} disabled={disabled} />}
  </Disclosure>
}

function CatalogOptions({ sources, onAdded, disabled }: { sources: Source[]; onAdded: () => void; disabled?: boolean }) {
  const { t } = useI18n()
  const catalog = useFetch(signal => api.sources.catalog(signal), [])
  const [selected, setSelected] = useState<string[]>([])
  const [addedCount, setAddedCount] = useState(0)
  const [awaitingRefresh, setAwaitingRefresh] = useState<string[]>([])
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const writing = useRef(false)
  useUnsavedChanges(busy)
  useEffect(() => {
    setAwaitingRefresh(current => current.filter(url => !sources.some(source => source.url === url)))
  }, [sources])
  const exists = (url: string) => awaitingRefresh.includes(url) || sources.some(source => source.url === url)
  const pending = catalog.data?.filter(item => selected.includes(item.url) && !exists(item.url)) ?? []
  const add = async () => {
    if (writing.current || disabled) return
    writing.current = true; setBusy(true); setErrors({})
    try {
      for (const item of pending) {
        try {
          await api.sources.create({ name: item.name, url: item.url, scheme: item.scheme, extractRegex: item.extractRegex, format: 'raw', refreshInterval: '1h', timeout_s: 30, enabled: true })
          setAddedCount(current => current + 1)
          setAwaitingRefresh(current => [...current, item.url])
          setSelected(current => current.filter(url => url !== item.url))
          onAdded()
        } catch (error) {
          setErrors(current => ({ ...current, [item.url]: error instanceof Error ? error.message : t('sources.saveFailed') }))
        }
      }
    } finally { writing.current = false; setBusy(false) }
  }
  return <div className="mt-4 space-y-4">
    <p className="max-w-3xl text-sm text-muted-foreground">{t('sourceCatalog.hint')}</p>
    {catalog.loading && <p role="status" className="text-sm">{t('common.loading')}</p>}
    {catalog.error && <p role="alert" className="text-sm text-destructive">{catalog.error} <Button variant="link" onClick={catalog.refresh}>{t('common.retry')}</Button></p>}
    <fieldset disabled={busy || disabled} className="grid gap-3 sm:grid-cols-2">
      {catalog.data?.map(item => <div key={item.url} className="min-w-0 rounded-lg border border-border p-3">
        <label className="flex items-center gap-2 text-sm font-medium"><Checkbox checked={selected.includes(item.url)} disabled={exists(item.url)} onCheckedChange={checked => setSelected(current => checked ? [...current, item.url] : current.filter(url => url !== item.url))} /><span className="break-all">{item.name}</span><span className="ml-auto text-xs text-muted-foreground">{item.scheme.toUpperCase()}</span></label>
        <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground"><a href={item.homepage} target="_blank" rel="noreferrer" className="text-primary underline-offset-4 hover:underline">{t('sourceCatalog.homepage')}</a><a href={item.url} target="_blank" rel="noreferrer" className="underline-offset-4 hover:underline">{t('sourceCatalog.feed')}</a>{item.large && <span>{t('sourceCatalog.large')}</span>}{exists(item.url) && <span>{t('sourceCatalog.added')}</span>}</div>
        {errors[item.url] && <p role="alert" className="mt-2 break-words text-sm text-destructive">{errors[item.url]}</p>}
      </div>)}
    </fieldset>
    <div className="flex flex-wrap items-center gap-3"><Button disabled={busy || disabled || pending.length === 0} onClick={() => void add()}>{t(busy ? 'common.loading' : 'sourceCatalog.add', { count: pending.length })}</Button>{addedCount > 0 && <p role="status" className="text-sm">{t('sourceCatalog.complete', { count: addedCount })}</p>}</div>
  </div>
}
