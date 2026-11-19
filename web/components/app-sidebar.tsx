'use client'

import { useEffect, useState } from 'react'
import Link from 'next/link'
import { usePathname } from 'next/navigation'
import { cn } from '@/lib/utils'
import {
  LayoutDashboard,
  Network,
  FolderInput,
  Activity,
  Settings,
  Zap,
  Rss,
  LayoutGrid,
  Share2,
  Users,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { useHealthStatus } from '@/hooks/use-health'
import { Sheet, SheetContent, SheetTitle } from '@/components/ui/sheet'

const navigationGroups = [
  { key: 'nav.overview', items: [{ key: 'nav.dashboard', href: '/dashboard', icon: LayoutDashboard }] },
  { key: 'nav.pool', items: [
    { key: 'nav.nodes', href: '/nodes', icon: Network },
    { key: 'probes.title', href: '/probes', icon: Activity },
    { key: 'nav.sources', href: '/sources', icon: FolderInput },
    { key: 'nav.groups', href: '/groups', icon: LayoutGrid },
  ] },
  { key: 'nav.access', items: [
    { key: 'nav.subscriptions', href: '/subscriptions', icon: Rss },
    { key: 'nav.distribute', href: '/distribute', icon: Share2 },
  ] },
  { key: 'nav.operations', items: [
    { key: 'nav.diagnostics', href: '/diagnostics', icon: Activity },
    { key: 'nav.settings', href: '/settings', icon: Settings },
    { key: 'nav.users', href: '/users', icon: Users },
  ] },
]

// SidebarNav renders the logo + nav links + footer. Shared by the desktop
// fixed aside and the mobile Sheet so the two stay in sync; onNavigate lets
// the mobile Sheet close itself when a link is tapped.
function SidebarNav({
  pathname,
  onNavigate,
}: {
  pathname: string
  onNavigate?: () => void
}) {
  const { t } = useI18n()
  const { isAdmin } = useAuth()
  const health = useHealthStatus()
  return (
    <>
      {/* Logo */}
      <div className="flex h-[76px] items-center gap-3 border-b border-sidebar-border px-5">
        <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-sidebar-primary">
          <Zap className="h-5 w-5 text-sidebar-primary-foreground" />
        </div>
        <div><span className="block text-lg font-semibold tracking-tight text-sidebar-foreground">{t('common.appName')}</span><span className="text-xs text-sidebar-foreground/65">{t('workspace.brandDescription')}</span></div>
      </div>

      {/* Navigation */}
      <nav aria-label={t('nav.main')} className="flex-1 space-y-6 overflow-y-auto px-3 py-5">
        {navigationGroups.map(group => <section key={group.key} aria-label={t(group.key)}>
          <p className="mb-2 px-3 text-xs font-medium text-sidebar-foreground/55">{t(group.key)}</p>
          {group.items.filter(item => isAdmin || item.href !== '/users').map((item) => {
          const isActive = pathname === item.href || pathname.startsWith(item.href + '/')
          return (
            <Link
              key={item.key}
              href={item.href}
              onClick={onNavigate}
              aria-current={isActive ? 'page' : undefined}
              className={cn(
                'group mb-1 flex items-center gap-3 rounded-lg px-3 py-2.5 text-sm font-medium transition-colors focus-visible:outline-2 focus-visible:outline-sidebar-ring',
                isActive
                  ? 'bg-sidebar-accent text-sidebar-foreground'
                  : 'text-sidebar-foreground/70 hover:bg-sidebar-accent/60 hover:text-sidebar-foreground'
              )}
            >
              <item.icon
                className={cn(
                  'h-4 w-4 shrink-0 transition-colors',
                  isActive ? 'text-sidebar-primary' : 'text-sidebar-foreground/55 group-hover:text-sidebar-foreground'
                )}
              />
              {t(item.key)}
            </Link>
          )
        })}
        </section>)}
      </nav>

      {/* Footer — backend connectivity derived from the live /api/health poll */}
      <div className="border-t border-sidebar-border p-3">
        <div className="flex items-center gap-3 rounded-lg bg-sidebar-accent/50 px-3 py-3">
          <div
            className={cn(
              'h-2 w-2 rounded-full',
              health === 'online' && 'bg-status-healthy',
              health === 'connecting' && 'bg-status-pending animate-pulse',
              health === 'offline' && 'bg-status-unavailable',
            )}
          />
          <span className="text-xs text-sidebar-foreground/75">
            {health === 'online'
              ? t('sidebar.systemOnline')
              : health === 'connecting'
                ? t('sidebar.systemConnecting')
                : t('sidebar.systemOffline')}
          </span>
        </div>
      </div>
    </>
  )
}

export function AppSidebar() {
  const { t } = useI18n()
  const pathname = usePathname()
  // Mobile drawer state lives here (the sidebar is the single source of truth
  // for the menu). TopBar's hamburger flips `open` via a window event so the
  // two components stay decoupled — TopBar does not need to import AppSidebar.
  const [open, setOpen] = useState(false)

  // Open the mobile drawer when TopBar's hamburger dispatches the
  // `sidebar:toggle` CustomEvent. Closing happens on link tap (onNavigate) or
  // when the Sheet's own overlay / close button is used.
  useEffect(() => {
    if (typeof window === 'undefined') return
    const handler = () => setOpen((o) => !o)
    window.addEventListener('sidebar:toggle', handler)
    return () => window.removeEventListener('sidebar:toggle', handler)
  }, [])

  return (
    <>
      {/* Desktop: fixed aside, >= md */}
      <aside className="fixed left-0 top-0 z-40 hidden h-dvh w-[232px] flex-col border-r border-sidebar-border bg-sidebar md:flex">
        <SidebarNav pathname={pathname} />
      </aside>

      {/* Mobile: slide-in Sheet, < md */}
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="left" className="w-[280px] border-sidebar-border bg-sidebar p-0 text-sidebar-foreground" aria-describedby={undefined}>
          <SheetTitle className="sr-only">{t('nav.main')}</SheetTitle>
          <div className="flex h-full flex-col">
            <SidebarNav pathname={pathname} onNavigate={() => setOpen(false)} />
          </div>
        </SheetContent>
      </Sheet>
    </>
  )
}
