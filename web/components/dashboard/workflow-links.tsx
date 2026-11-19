'use client'

import Link from 'next/link'
import { ArrowUpRight, FolderInput, Globe2, PlugZap } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

export function WorkflowLinks() {
  const { t } = useI18n()
  return <section className="rounded-xl border border-border bg-card" aria-label={t('workspace.flowTitle')}>
    <div className="flex flex-wrap items-baseline gap-x-4 gap-y-1 border-b px-5 py-4">
      <h2 className="text-base font-semibold">{t('workspace.flowTitle')}</h2>
      <p className="text-sm text-muted-foreground">{t('workspace.flowHint')}</p>
    </div>
    <div className="grid divide-y sm:grid-cols-3 sm:divide-x sm:divide-y-0">
      {[
        { href: '/sources?tab=import', title: 'addTitle', hint: 'addHint', icon: FolderInput },
        { href: '/probes', title: 'compareTitle', hint: 'compareHint', icon: Globe2 },
        { href: '/subscriptions', title: 'useTitle', hint: 'useHint', icon: PlugZap },
      ].map(({ href, title, hint, icon: Icon }) => <Link key={href} href={href} className="group flex min-w-0 items-center gap-3 p-5 transition-colors hover:bg-muted/50">
        <Icon className="h-5 w-5 shrink-0 text-primary" />
        <div className="min-w-0 flex-1"><span className="block text-sm font-medium">{t(`workspace.${title}`)}</span><span className="mt-1 block text-xs text-muted-foreground">{t(`workspace.${hint}`)}</span></div>
        <ArrowUpRight className="h-4 w-4 shrink-0 text-muted-foreground group-hover:text-primary" />
      </Link>)}
    </div>
  </section>
}
