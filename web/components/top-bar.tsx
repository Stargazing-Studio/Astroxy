'use client'

import { ValidatedForm } from '@/components/ui/validated-form'
import { useState, useEffect, useRef } from 'react'
import { requestNavigation } from '@/lib/navigation-guard'
import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { Avatar, AvatarFallback } from '@/components/ui/avatar'
import {
  Search,
  RefreshCw,
  Bell,
  Wifi,
  WifiOff,
  LogOut,
  Settings,
  Clock,
  Menu,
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
import { getSession } from '@/lib/session'
import { getWSClient } from '@/lib/api'
import { useAuth } from '@/lib/auth-context'
import { useHealthStatus, type HealthStatus } from '@/hooks/use-health'

interface TopBarProps {
  title: string
  subtitle?: string
}

export function TopBar({ title, subtitle }: TopBarProps) {
  const router = useRouter()
  const { t, locale } = useI18n()
  const { username, role, logout } = useAuth()
  const [isConnected, setIsConnected] = useState(true)
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [lastUpdated, setLastUpdated] = useState<Date>(new Date())
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)
  const [searchValue, setSearchValue] = useState('')

  // The profile menu shows the backend-authenticated identity from the session
  // (handleSession echoes username + role). username is "" only until the
  // /api/auth/session rehydrate completes (which, on the protected routes
  // where TopBar renders, happens before RequireAuth unveils the page); we fall
  // back to a loading label rather than a hardcoded fake identity.
  const displayName = username || t('common.loading')
  const displayEmail = username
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

  const handleRefresh = () => {
    getWSClient().retry()
    setIsRefreshing(true)
    setLastUpdated(new Date())
    // Broadcast a global refresh so every page's useFetch re-runs its fetcher.
    if (typeof window !== 'undefined') {
      window.dispatchEvent(new CustomEvent('app:refresh'))
    }
    toast.success(t('topbar.refreshSuccess'), {
      description: t('topbar.refreshSuccessDesc'),
    })
    setTimeout(() => setIsRefreshing(false), 1500)
  }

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

  const formatLastUpdated = () => formatRelativeTimeI18n(lastUpdated, locale)

  return (
    <header className="sticky top-0 z-30 flex min-h-16 flex-col justify-center gap-2 border-b border-border bg-background/80 px-4 py-2 backdrop-blur-sm sm:h-16 sm:flex-row sm:items-center sm:justify-between sm:py-0 md:px-6">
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
          <h1 className="truncate text-lg font-semibold text-foreground">{title}</h1>
          {subtitle && (
            <p className="truncate text-xs text-muted-foreground">{subtitle}</p>
          )}
        </div>
      </div>

      {/* Right: Actions */}
      <div className="flex items-center justify-end gap-2 sm:justify-start md:gap-3">
        {/* Last updated */}
        <div className="hidden lg:flex items-center gap-1.5 text-xs text-muted-foreground">
          <Clock className="h-3.5 w-3.5" />
          <span>{t('topbar.updated', { time: formatLastUpdated() })}</span>
        </div>

        {/* Search — jump to the nodes page with a search query on Enter */}
        <ValidatedForm
          className="relative hidden md:block"
          onSubmit={(e) => {
            e.preventDefault()
            const q = searchValue.trim()
            router.push(q ? `/nodes?search=${encodeURIComponent(q)}` : '/nodes')
          }}
        >
          <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            type="search"
            value={searchValue}
            onChange={(e) => setSearchValue(e.target.value)}
            placeholder={t('common.search')}
            className="h-9 w-[200px] pl-9 text-sm"
          />
        </ValidatedForm>

        {/* Refresh */}
        <Button
          variant="ghost"
          size="icon"
          onClick={handleRefresh}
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
        <Button
          variant="ghost"
          size="icon"
          className="h-9 w-9"
          aria-label={isConnected ? t('topbar.connConnected') : t('topbar.connDisconnected')}
          tabIndex={-1}
        >
          {isConnected ? (
            <Wifi className="h-4 w-4 text-status-healthy" />
          ) : (
            <WifiOff className="h-4 w-4 text-status-unavailable" />
          )}
        </Button>

        {/* Notifications */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon" className="relative h-9 w-9">
              <Bell className="h-4 w-4 text-muted-foreground" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[300px]">
            <div className="px-3 py-2 text-sm font-medium">{t('topbar.notifications')}</div>
            <div className="px-3 py-6 text-center">
              <p className="text-sm text-muted-foreground">{t('topbar.noNotifications')}</p>
              <p className="mt-1 text-xs text-muted-foreground">{t('topbar.noNotificationsDesc')}</p>
            </div>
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
              {displayEmail && (
                <p className="text-xs text-muted-foreground">{displayEmail}</p>
              )}
              <p className="mt-0.5 text-[10px] text-muted-foreground">{roleLabel}</p>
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
