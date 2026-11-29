'use client'

import { Disclosure, DisclosureTitle } from '@/components/ui/disclosure'
import type { ReactNode } from 'react'
import type { FetchState } from '@/hooks/use-fetch'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/lib/i18n'

export function ResourceState({ label, state, children }: {
  label: string
  state: FetchState<unknown> & { refresh: () => Promise<boolean> }
  children?: ReactNode
}) {
  const { t, locale } = useI18n()
  if (!state.error) return <>{children}</>
  return <div className="space-y-2">
    <div role="alert" className="flex flex-wrap items-start justify-between gap-3 rounded-lg border border-border bg-muted/30 p-3 text-sm">
      <div className="min-w-0 flex-1 space-y-1">
        <p>{t('resourceState.failed', { label })}</p>
        {state.updatedAt && <p className="text-muted-foreground">{t('resourceState.stale', { time: state.updatedAt.toLocaleString(locale) })}</p>}
        <Disclosure className="text-muted-foreground"><DisclosureTitle className="cursor-pointer">{t('resourceState.details')}</DisclosureTitle><p className="mt-1 break-words">{state.error}</p></Disclosure>
      </div>
      <Button variant="outline" size="sm" disabled={state.loading} onClick={() => { void state.refresh() }}>{t('common.retry')}</Button>
    </div>
    {state.data !== null && children}
  </div>
}
