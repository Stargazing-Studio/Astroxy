'use client'

import { useState, useEffect } from 'react'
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
  User,
  Settings,
  Clock,
} from 'lucide-react'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { toast } from 'sonner'

interface TopBarProps {
  title: string
  subtitle?: string
}

const SESSION_KEY = 'ep_session'

export function TopBar({ title, subtitle }: TopBarProps) {
  const router = useRouter()
  const [isConnected, setIsConnected] = useState(true)
  const [isRefreshing, setIsRefreshing] = useState(false)
  const [lastUpdated, setLastUpdated] = useState<Date>(new Date())
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)

  useEffect(() => {
    const checkSession = () => {
      const sessionData = localStorage.getItem(SESSION_KEY)
      if (sessionData) {
        try {
          const session = JSON.parse(sessionData)
          setSessionExpiry(new Date(session.expiry))
        } catch (e) {
          // Ignore
        }
      }
    }
    checkSession()
    const interval = setInterval(checkSession, 60000)
    return () => clearInterval(interval)
  }, [])

  const handleRefresh = () => {
    setIsRefreshing(true)
    setLastUpdated(new Date())
    toast.success('Data refreshed', {
      description: 'All data has been updated',
    })
    setTimeout(() => setIsRefreshing(false), 1500)
  }

  const handleLogout = () => {
    localStorage.removeItem(SESSION_KEY)
    localStorage.removeItem('ep_remember')
    toast.success('Logged out', {
      description: 'You have been signed out successfully',
    })
    router.push('/')
  }

  const formatTimeRemaining = () => {
    if (!sessionExpiry) return 'Unknown'
    const remaining = sessionExpiry.getTime() - Date.now()
    if (remaining <= 0) return 'Expired'
    const hours = Math.floor(remaining / (1000 * 60 * 60))
    const minutes = Math.floor((remaining % (1000 * 60 * 60)) / (1000 * 60))
    if (hours > 24) {
      const days = Math.floor(hours / 24)
      return `${days}d ${hours % 24}h`
    }
    if (hours > 0) return `${hours}h ${minutes}m`
    return `${minutes}m`
  }

  const formatLastUpdated = () => {
    const diff = Date.now() - lastUpdated.getTime()
    const seconds = Math.floor(diff / 1000)
    if (seconds < 60) return 'Just now'
    const minutes = Math.floor(seconds / 60)
    if (minutes < 60) return `${minutes}m ago`
    const hours = Math.floor(minutes / 60)
    return `${hours}h ago`
  }

  return (
    <header className="sticky top-0 z-30 flex h-16 items-center justify-between border-b border-border bg-background/80 px-6 backdrop-blur-sm">
      {/* Left: Title */}
      <div className="flex flex-col">
        <h1 className="text-lg font-semibold text-foreground">{title}</h1>
        {subtitle && (
          <p className="text-xs text-muted-foreground">{subtitle}</p>
        )}
      </div>

      {/* Right: Actions */}
      <div className="flex items-center gap-3">
        {/* Last updated */}
        <div className="hidden md:flex items-center gap-1.5 text-xs text-muted-foreground">
          <Clock className="h-3.5 w-3.5" />
          <span>Updated {formatLastUpdated()}</span>
        </div>

        {/* Search */}
        <div className="relative hidden md:block">
          <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            type="search"
            placeholder="Search..."
            className="h-9 w-[200px] pl-9 text-sm"
          />
        </div>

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

        {/* Connection Status */}
        <Button
          variant="ghost"
          size="icon"
          onClick={() => {
            setIsConnected(!isConnected)
            toast(isConnected ? 'Disconnected' : 'Connected', {
              description: isConnected ? 'Backend connection lost' : 'Backend connection restored',
            })
          }}
          className="h-9 w-9"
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
              <span className="absolute right-2 top-2 h-2 w-2 rounded-full bg-status-unavailable" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[300px]">
            <div className="px-3 py-2 text-sm font-medium">Notifications</div>
            <DropdownMenuItem className="flex flex-col items-start gap-1 py-3">
              <span className="text-sm">Node London-UK-02 went offline</span>
              <span className="text-xs text-muted-foreground">2 minutes ago</span>
            </DropdownMenuItem>
            <DropdownMenuItem className="flex flex-col items-start gap-1 py-3">
              <span className="text-sm">Source US Pool refresh failed</span>
              <span className="text-xs text-muted-foreground">15 minutes ago</span>
            </DropdownMenuItem>
            <DropdownMenuItem className="flex flex-col items-start gap-1 py-3">
              <span className="text-sm">Node Taiwan-TW-02 blacklisted</span>
              <span className="text-xs text-muted-foreground">32 minutes ago</span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        {/* Profile Menu */}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon" className="h-9 w-9 rounded-full">
              <Avatar className="h-8 w-8">
                <AvatarFallback className="bg-primary text-primary-foreground text-xs">
                  AD
                </AvatarFallback>
              </Avatar>
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-[220px]">
            <div className="px-3 py-2">
              <p className="text-sm font-medium">Admin</p>
              <p className="text-xs text-muted-foreground">admin@localhost</p>
            </div>
            <DropdownMenuSeparator />
            <DropdownMenuItem className="gap-2">
              <User className="h-4 w-4" />
              <span>Profile</span>
            </DropdownMenuItem>
            <DropdownMenuItem className="gap-2" onClick={() => router.push('/settings')}>
              <Settings className="h-4 w-4" />
              <span>Settings</span>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <div className="px-3 py-2 text-xs text-muted-foreground">
              Session expires in: {formatTimeRemaining()}
            </div>
            <DropdownMenuSeparator />
            <DropdownMenuItem className="gap-2 text-destructive focus:text-destructive" onClick={handleLogout}>
              <LogOut className="h-4 w-4" />
              <span>Log out</span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </header>
  )
}
