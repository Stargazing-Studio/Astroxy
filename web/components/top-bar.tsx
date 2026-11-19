'use client'

import { useState, useEffect, useRef } from 'react'
import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import {
  Search,
  RefreshCw,
  Wifi,
  WifiOff,
  LogOut,
  Settings,
  Clock,
  Menu,
  Activity,
} from 'lucide-react'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { LanguageSwitcher } from '@/components/language-switcher'
import { ThemeToggle } from '@/components/theme-toggle'
import { useI18n } from '@/lib/i18n'
import { formatRelativeTimeI18n } from '@/lib/format-i18n'
import { toast } from 'sonner'
import { requestNavigation } from '@/lib/navigation-guard'
import { refreshPage } from '@/lib/page-refresh'
import { getSession } from '@/lib/session'
import { getWSClient } from '@/lib/api'
import { useAuth } from '@/lib/auth-context'
import { useGlobalCheckJob } from '@/lib/check-job-context'
import { useHealthStatus, type HealthStatus } from '@/hooks/use-health'

interface TopBarProps {
  title: string
  subtitle?: string
}

export function TopBar({ title, subtitle }: TopBarProps) {
  const router = useRouter()
  const { t, locale } = useI18n()
  const { username, role, logout } = useAuth()
  const job = useGlobalCheckJob()
  const [isConnected, setIsConnected] = useState(true)
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [lastUpdated, setLastUpdated] = useState<Date | null>(null)
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)

  // The profile menu shows the backend-authenticated identity from the session
  // (handleSession echoes username + role). username is "" only until the
  // /api/auth/session rehydrate completes (which, on the protected routes
  // where TopBar renders, happens before RequireAuth unveils the page); we fall
  // back to a loading label rather than a hardcoded fake identity.
  const displayName = username || t('common.loading')
  const roleLabel =
    role === 'admin'
      ? t('topbar.admin')
      : role === 'operator'
        ? t('topbar.roleOperator')
        : role === 'viewer'
          ? t('topbar.roleViewer')
          : t('topbar.roleUnknown')
  const initials = (username || '?').slice(0, 2).toUpperCase()

  // Hold the latest t in a ref so the health-poll effect can depend on [] and
  // not tear down + restart the interval every time the locale changes (which
  // rebuilds t).
  const tRef = useRef(t)
  useEffect(() => {
    tRef.current = t
  }, [t])

  useEffect(() => {
    const onDisconnect = () => {
      toast.error(tRef.current('topbar.liveUpdatesStopped'), {
        id: 'live-updates-stopped',
        duration: Infinity,
        description: tRef.current('topbar.liveUpdatesStoppedDesc'),
        action: {
          label: tRef.current('topbar.liveUpdatesRetry'),
          onClick: () => {
            getWSClient().retry()
            window.dispatchEvent(new CustomEvent('app:refresh'))
          },
        },
      })
    }
    const onConnect = () => toast.dismiss('live-updates-stopped')
    window.addEventListener('ws:disconnected', onDisconnect)
    window.addEventListener('ws:connected', onConnect)
    return () => {
      window.removeEventListener('ws:disconnected', onDisconnect)
      window.removeEventListener('ws:connected', onConnect)
      toast.dismiss('live-updates-stopped')
    }
  }, [])

  useEffect(() => {
    const checkSession = () => {
      const session = getSession()
      if (session) {
        setSessionExpiry(new Date(session.expiry))
      }
    }
    checkSession()
    const interval = setInterval(checkSession, 60000)
    return () => clearInterval(interval)
  }, [])

  // Backend connectivity is real, not a toggle: it comes from the shared
  // useHealthStatus poll of /api/health (the same source the sidebar and login
  // page render). Toast once on each online<->offline transition; 'connecting'
  // is the pre-first-response state and is not a transition.
  const health = useHealthStatus()
  const prevHealthRef = useRef<HealthStatus>('online')
  useEffect(() => {
    if (health === 'connecting') return
    const prev = prevHealthRef.current
    if (health === prev) return
    prevHealthRef.current = health
    if (health === 'online') {
      setIsConnected(true)
      toast.success(tRef.current('topbar.connConnected'), { description: tRef.current('topbar.connRestoredDesc') })
    } else {
      setIsConnected(false)
      toast.error(tRef.current('topbar.connDisconnected'), { description: tRef.current('topbar.connLostDesc') })
    }
  }, [health])

  const refreshPending = useRef(false)
  const mounted = useRef(true)
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const handleRefresh = async () => {
    if (refreshPending.current) return
    refreshPending.current = true
    getWSClient().retry()
    setIsRefreshing(true)
    try {
      const result = await refreshPage()
      if (!mounted.current) return
      if (result.total > 0 && result.failed === 0) {
        setLastUpdated(new Date())
        toast.success(t('topbar.refreshSuccess'), { description: t('topbar.refreshSuccessDesc') })
        toast.dismiss('poll-paused')
      } else {
        toast.error(t('topbar.refreshPartial'), { description: t('topbar.refreshPartialDesc', { succeeded: result.succeeded, total: result.total }) })
      }
    } finally {
      refreshPending.current = false
      if (mounted.current) setIsRefreshing(false)
    }
  }

  useEffect(() => {
    const paused = () => toast.error(tRef.current('topbar.pollPaused'), {
      id: 'poll-paused', duration: Infinity,
      description: tRef.current('topbar.pollPausedDesc'),
      action: { label: tRef.current('topbar.liveUpdatesRetry'), onClick: () => { void refreshPage() } },
    })
    window.addEventListener('app:poll-paused', paused)
    return () => { window.removeEventListener('app:poll-paused', paused); toast.dismiss('poll-paused') }
  }, [])

  const handleLogout = async () => {
    try {
      await logout()
    } catch {
      // best-effort
    }
    toast.success(t('topbar.logoutSuccess'), {
      description: t('topbar.logoutSuccessDesc'),
    })
  }

  const formatTimeRemaining = () => {
    if (!sessionExpiry) return t('topbar.sessionUnknown')
    const remaining = sessionExpiry.getTime() - Date.now()
    if (remaining <= 0) return t('topbar.sessionExpired')
    const hours = Math.floor(remaining / (1000 * 60 * 60))
    const minutes = Math.floor((remaining % (1000 * 60 * 60)) / (1000 * 60))
    if (hours > 24) {
      const days = Math.floor(hours / 24)
      return t('topbar.timeRemaining.days', { d: days, h: hours % 24 })
    }
    if (hours > 0) return t('topbar.timeRemaining.hours', { h: hours, m: minutes })
    return t('topbar.timeRemaining.minutes', { m: minutes })
  }

  return (
    <header className="workspace-header sticky top-0 z-30 flex min-h-[76px] flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-border bg-card px-4 py-3 sm:px-6 lg:px-8">
      {/* Left: mobile hamburger + Title */}
      <div className="flex min-w-0 flex-1 items-center gap-2">
        {/* Mobile menu toggle — dispatches the `sidebar:toggle` window event
            that AppSidebar listens for, so TopBar stays decoupled from the
            sidebar implementation (no prop drilling, no shared store). */}
        <Button
          variant="ghost"
          size="icon"
          className="h-9 w-9 shrink-0 md:hidden"
          aria-label={t('topbar.openMenu')}
          onClick={() => {
            if (typeof window !== 'undefined') {
              window.dispatchEvent(new CustomEvent('sidebar:toggle'))
            }
          }}
        >
          <Menu className="h-5 w-5" />
        </Button>
        <div className="flex min-w-0 flex-col">
          <h1 className="text-xl font-semibold tracking-tight text-foreground">{title}</h1>
          {subtitle && (
            <p className="mt-1 line-clamp-2 text-sm text-muted-foreground">{subtitle}</p>
          )}
        </div>
      </div>

      {/* Right: Actions */}
      <div className="flex items-center justify-end gap-1">
        {/* Last updated */}
        {lastUpdated && <div className="hidden lg:flex items-center gap-1.5 text-xs text-muted-foreground">
          <Clock className="h-3.5 w-3.5" />
          <span>{t('topbar.updated', { time: formatRelativeTimeI18n(lastUpdated, locale) })}</span>
        </div>}

        {/* Search — jump to the nodes page with a search query on Enter */}
        <Button variant="outline" className="mr-1 h-9 gap-2 px-2.5 text-muted-foreground xl:w-[220px] xl:justify-start" onClick={() => window.dispatchEvent(new CustomEvent('command:open'))} aria-label={t('workspace.commandTitle')}>
          <Search className="h-4 w-4" /><span className="hidden xl:inline">{t('workspace.searchNodes')}</span><kbd className="ml-auto hidden rounded border bg-muted px-1.5 text-xs xl:inline">Ctrl K</kbd>
        </Button>

        {/* Refresh */}
        <Button
          variant="ghost"
          size="icon"
          onClick={handleRefresh}
          disabled={isRefreshing}
          aria-label={t('common.refresh')}
          className="h-9 w-9"
        >
          <RefreshCw
            className={cn(
              'h-4 w-4 text-muted-foreground transition-transform duration-500',
              isRefreshing && 'animate-spin'
            )}
          />
        </Button>

        {/* Language */}
        <LanguageSwitcher />

        {/* Theme (light/dark/system) */}
        <ThemeToggle />

        {/* Connection Status — reflects live /api/health polling */}
        <span className="hidden h-9 w-9 items-center justify-center sm:flex" title={health === 'connecting' ? t('sidebar.systemConnecting') : isConnected ? t('topbar.connConnected') : t('topbar.connDisconnected')}>
          {isConnected ? (
            <Wifi className="h-4 w-4 text-status-healthy" />
          ) : (
            <WifiOff className="h-4 w-4 text-status-unavailable" />
          )}
        </span>

        {/* Notifications */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon" className="relative h-9 w-9" aria-label={t('workspace.tasks')}>
              <Activity className="h-4 w-4 text-muted-foreground" />
              {job?.running && <span className="absolute right-1.5 top-1.5 h-1.5 w-1.5 rounded-full bg-primary" />}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[300px]">
            <div className="px-3 py-2 text-sm font-semibold">{t('workspace.tasks')}</div>
            <div className="space-y-2 px-3 py-3 text-sm">
              <p>{job?.error ? t('checkProgress.failed') : job?.running ? t('checkProgress.running') : job?.progress ? t('checkProgress.finished') : t('workspace.noTask')}</p>
              {job?.progress && <p className="tabular-nums text-muted-foreground">{job.progress.done}/{job.progress.total} · {t('status.healthy')} {job.progress.healthy}</p>}
              {job?.error && <p className="text-destructive">{job.error}</p>}
            </div>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={() => requestNavigation(() => router.push('/diagnostics'))}>{t('checkProgress.view')}</DropdownMenuItem>
            <DropdownMenuItem onSelect={() => requestNavigation(() => router.push('/probes'))}>{t('probes.title')}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        {/* Profile Menu */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon" aria-label={t('topbar.profile')} className="h-9 w-9 rounded-full">
              <Avatar className="h-8 w-8">
                <AvatarFallback className="bg-primary text-primary-foreground text-xs">
                  {initials}
                </AvatarFallback>
              </Avatar>
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[220px]">
            <div className="px-3 py-2">
              <p className="text-sm font-medium">{displayName}</p>
              <p className="mt-1 text-xs text-muted-foreground">{roleLabel}</p>
            </div>
            <DropdownMenuSeparator />

            <DropdownMenuItem className="gap-2" onClick={() => requestNavigation(() => router.push('/settings'))}>
              <Settings className="h-4 w-4" />
              <span>{t('topbar.settings')}</span>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <div className="px-3 py-2 text-xs text-muted-foreground">
              {t('topbar.sessionExpiresIn', { time: formatTimeRemaining() })}
            </div>
            <DropdownMenuSeparator />
            <DropdownMenuItem className="gap-2 text-destructive focus:text-destructive" onClick={handleLogout}>
              <LogOut className="h-4 w-4" />
              <span>{t('topbar.logOut')}</span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  )
}
