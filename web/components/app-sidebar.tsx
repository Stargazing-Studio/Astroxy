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
  Globe2,
  KeyRound,
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { useHealthStatus } from '@/hooks/use-health'
import { Sheet, SheetContent } from '@/components/ui/sheet'

// Distribute is intentionally NOT mode-gated: in distributor mode it is the
// primary outlet (no entry listener), and in proxy mode operators can still
// hand selected nodes to clients via API. So it is always shown.
// Users is admin-only: viewer/operator do not see the user-management nav
// item (the backend also rejects their /api/users calls, this just hides it).
const baseNavigation = [
  { key: 'nav.dashboard', href: '/dashboard', icon: LayoutDashboard },
  { key: 'nav.nodes', href: '/nodes', icon: Network },
  { key: 'nav.probes', href: '/probes', icon: Globe2 },
  { key: 'nav.sources', href: '/sources', icon: FolderInput },
  { key: 'nav.groups', href: '/groups', icon: LayoutGrid },
  { key: 'nav.subscriptions', href: '/subscriptions', icon: Rss },
  { key: 'nav.distribute', href: '/distribute', icon: Share2 },
  { key: 'nav.diagnostics', href: '/diagnostics', icon: Activity },
  { key: 'nav.settings', href: '/settings', icon: Settings },
]

const adminOnlyNavigation = [
  { key: 'nav.clients', href: '/clients', icon: KeyRound },
  { key: 'nav.users', href: '/users', icon: Users },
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
  const items = isAdmin ? [...baseNavigation, ...adminOnlyNavigation] : baseNavigation
  return (
    <>
      {/* Logo */}
      <div className="flex h-16 items-center gap-3 border-b border-border px-6">
        <div className="flex h-8 w-8 items-center justify-center rounded-xl bg-primary">
          <Zap className="h-4 w-4 text-primary-foreground" />
        </div>
        <span className="text-lg font-semibold tracking-tight text-sidebar-foreground">
          {t('common.appName')}
        </span>
      </div>

      {/* Navigation */}
      <nav className="flex-1 space-y-1 overflow-y-auto px-3 py-4">
        {items.map((item) => {
          const isActive = pathname === item.href || pathname.startsWith(item.href + '/')
          return (
            <Link
              key={item.key}
              href={item.href}
              onClick={onNavigate}
              className={cn(
                'group flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition-all duration-200',
                isActive
                  ? 'bg-sidebar-accent text-sidebar-foreground'
                  : 'text-muted-foreground hover:bg-sidebar-accent/50 hover:text-sidebar-foreground'
              )}
            >
              <item.icon
                className={cn(
                  'h-4 w-4 shrink-0 transition-colors',
                  isActive ? 'text-primary' : 'text-muted-foreground group-hover:text-sidebar-foreground'
                )}
              />
              {t(item.key)}
            </Link>
          )
        })}
      </nav>

      {/* Footer — backend connectivity derived from the live /api/health poll */}
      <div className="border-t border-border p-4">
        <div className="flex items-center gap-3 rounded-xl bg-sidebar-accent/50 px-3 py-2">
          <div
            className={cn(
              'h-2 w-2 rounded-full',
              health === 'online' && 'bg-status-healthy animate-pulse',
              health === 'connecting' && 'bg-status-pending animate-pulse',
              health === 'offline' && 'bg-status-unavailable',
            )}
          />
          <span className="text-xs text-muted-foreground">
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
      <aside className="fixed left-0 top-0 z-40 hidden h-screen w-[240px] flex-col border-r border-border bg-sidebar md:flex">
        <SidebarNav pathname={pathname} />
      </aside>

      {/* Mobile: slide-in Sheet, < md */}
      <Sheet open={open} onOpenChange={setOpen}>
        <SheetContent side="left" className="w-[280px] p-0">
          <div className="flex h-full flex-col">
            <SidebarNav pathname={pathname} onNavigate={() => setOpen(false)} />
          </div>
        </SheetContent>
      </Sheet>
    </>
  )
}
