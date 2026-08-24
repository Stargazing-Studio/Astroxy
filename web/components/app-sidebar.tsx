'use client'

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
} from 'lucide-react'
import { useI18n } from '@/lib/i18n'

// Distribute is intentionally NOT mode-gated: in distributor mode it is the
// primary outlet (no entry listener), and in proxy mode operators can still
// hand selected nodes to clients via API. So it is always shown.
const navigation = [
  { key: 'nav.dashboard', href: '/dashboard', icon: LayoutDashboard },
  { key: 'nav.nodes', href: '/nodes', icon: Network },
  { key: 'nav.sources', href: '/sources', icon: FolderInput },
  { key: 'nav.groups', href: '/groups', icon: LayoutGrid },
  { key: 'nav.subscriptions', href: '/subscriptions', icon: Rss },
  { key: 'nav.distribute', href: '/distribute', icon: Share2 },
  { key: 'nav.diagnostics', href: '/diagnostics', icon: Activity },
  { key: 'nav.settings', href: '/settings', icon: Settings },
]

export function AppSidebar() {
  const pathname = usePathname()
  const { t } = useI18n()

  return (
    <aside className="fixed left-0 top-0 z-40 flex h-screen w-[240px] flex-col border-r border-border bg-sidebar">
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
      <nav className="flex-1 space-y-1 px-3 py-4">
        {navigation.map((item) => {
          const isActive = pathname === item.href || pathname.startsWith(item.href + '/')
          return (
            <Link
              key={item.key}
              href={item.href}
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

      {/* Footer */}
      <div className="border-t border-border p-4">
        <div className="flex items-center gap-3 rounded-xl bg-sidebar-accent/50 px-3 py-2">
          <div className="h-2 w-2 rounded-full bg-status-healthy animate-pulse" />
          <span className="text-xs text-muted-foreground">{t('sidebar.systemOnline')}</span>
        </div>
      </div>
    </aside>
  )
}
