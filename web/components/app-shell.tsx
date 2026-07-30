'use client'

import { AppSidebar } from '@/components/app-sidebar'
import { TopBar } from '@/components/top-bar'

interface AppShellProps {
  children: React.ReactNode
  title: string
  subtitle?: string
}

export function AppShell({ children, title, subtitle }: AppShellProps) {
  return (
    <div className="min-h-screen bg-background">
      <AppSidebar />
      <div className="ml-[240px] flex min-h-screen flex-col">
        <TopBar title={title} subtitle={subtitle} />
        <main className="flex-1 p-6 animate-page-enter">
          {children}
        </main>
      </div>
    </div>
  )
}
