'use client'

import { CheckProgress } from '@/components/check-progress'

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
      {/* On < md the sidebar is a slide-in Sheet, so the main column is
          full-width; the 240px gutter only applies from md up where the fixed
          aside is visible. */}
      <div className="flex min-h-screen flex-col md:ml-[240px]">
        <TopBar title={title} subtitle={subtitle} />
        <main className="min-w-0 flex-1 p-4 animate-page-enter md:p-6"><CheckProgress />{children}</main>
      </div>
    </div>
  )
}
