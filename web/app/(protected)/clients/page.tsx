'use client'

import { useState } from 'react'
import { AppShell } from '@/components/app-shell'
import { ClientManager } from '@/components/client-manager'
import { BusinessControls } from '@/components/business-controls'
import { ResourceState } from '@/components/resource-state'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useAuth } from '@/lib/auth-context'
import { useI18n } from '@/lib/i18n'
import { requestNavigation } from '@/lib/navigation-guard'
import { useFetch } from '@/hooks/use-fetch'
import { api } from '@/lib/api'

export default function ClientsPage() {
  const { isAdmin } = useAuth()
  const { t } = useI18n()
  return <AppShell title={t('nav.clients')} subtitle={t('workspace.clientsSubtitle')}>
    {isAdmin ? <ClientWorkspace /> : <p role="alert" className="rounded-2xl border border-border bg-card p-5 text-sm">{t('workspace.adminOnly')}</p>}
  </AppShell>
}

function ClientWorkspace() {
  const { t } = useI18n()
  const [tab, setTab] = useState('access')
  const settings = useFetch(signal => api.config.get(signal), [])
  return <div className="space-y-6">
    <Tabs value={tab} onValueChange={next => requestNavigation(() => setTab(next))}>
      <TabsList aria-label={t('nav.clients')} className="mb-5 flex h-auto w-fit max-w-full flex-wrap">
        <TabsTrigger value="access">{t('workspace.clientAccess')}</TabsTrigger>
        <TabsTrigger value="sessions">{t('workspace.clientSessions')}</TabsTrigger>
      </TabsList>
      <ResourceState label={t('nav.clients')} state={settings}>
        {settings.loading && !settings.data && <p role="status" className="py-8 text-sm text-muted-foreground">{t('common.loading')}</p>}
        {settings.data && <>
          <TabsContent value="access"><ClientManager profiles={settings.data.listenerProfiles ?? []} onChanged={async () => { await settings.refresh() }} /></TabsContent>
          <TabsContent value="sessions"><BusinessControls settings={settings.data} /></TabsContent>
        </>}
      </ResourceState>
    </Tabs>
  </div>
}
