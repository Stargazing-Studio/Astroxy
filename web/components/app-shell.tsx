'use client'

import { AppSidebar } from '@/components/app-sidebar'
import { TopBar } from '@/components/top-bar'
import { CheckProgress } from '@/components/check-progress'
import { useI18n } from '@/lib/i18n'

interface AppShellProps {
  children: React.ReactNode
  title: string
  subtitle?: string
}

export function AppShell({ children, title, subtitle }: AppShellProps) {
  const { t } = useI18n()
  return (
    <div className="workspace min-h-screen bg-background">
      <a href="#main-content" className="skip-link">{t('workspace.skipContent')}</a>
      <AppSidebar />
      <div className="flex min-h-screen min-w-0 flex-col md:ml-[232px]">
        <TopBar title={title} subtitle={subtitle} />
        <main id="main-content" tabIndex={-1} className="workspace-content flex-1 px-4 py-5 outline-none sm:px-6 lg:px-8 lg:py-7"><div className="mx-auto w-full max-w-[1600px]"><CheckProgress />{children}</div></main>
      </div>
    </div>
  )
}
