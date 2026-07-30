'use client'

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  ReactNode,
} from 'react'
import { useRouter, usePathname } from 'next/navigation'
import { api } from '@/lib/api'
import {
  SESSION_KEY,
  REMEMBER_KEY,
  clearSession,
  getSession,
  setSession,
} from '@/lib/session'

interface AuthContextType {
  isAuthenticated: boolean
  isLoading: boolean
  login: (password: string, rememberMe: boolean) => Promise<{ success: boolean; error?: string }>
  logout: () => Promise<void>
  sessionExpiry: Date | null
}

const AuthContext = createContext<AuthContextType | undefined>(undefined)

const SESSION_DURATION = 30 * 60 * 1000 // 30 minutes
const REMEMBER_DURATION = 7 * 24 * 60 * 60 * 1000 // 7 days

const PUBLIC_ROUTES = new Set(['/', '/session-expired', '/unauthorized'])

function isPublicRoute(path: string): boolean {
  return PUBLIC_ROUTES.has(path)
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const router = useRouter()
  const pathname = usePathname()
  const [isAuthenticated, setIsAuthenticated] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)

  // Validate the stored session on mount. Client-side expiry is bookkeeping;
  // a backend 401 is authoritative and handled globally by lib/api.ts.
  const checkSession = useCallback(async () => {
    const stored = getSession()
    if (!stored || stored.expiry <= Date.now()) {
      if (stored) clearSession()
      setIsAuthenticated(false)
      setSessionExpiry(null)
      setIsLoading(false)
      if (pathname && !isPublicRoute(pathname)) {
        router.replace('/session-expired')
      }
      return
    }

    // Revalidate against the backend. If the backend says we're still
    // authenticated, trust its expiry; otherwise fall back to local bookkeeping.
    try {
      const sess = await api.auth.session()
      if (sess?.authenticated) {
        // Sync local expiry to backend's when available.
        const remoteExpiry = new Date(sess.expires_at).getTime()
        const newExpiry = Number.isFinite(remoteExpiry) ? remoteExpiry : stored.expiry
        setSession({ token: stored.token, expiry: newExpiry, remembered: stored.remembered })
        setIsAuthenticated(true)
        setSessionExpiry(new Date(newExpiry))
      } else {
        clearSession()
        setIsAuthenticated(false)
        setSessionExpiry(null)
      }
    } catch {
      // Network error / 401 from backend. If the local session is still
      // valid by time, keep the UI usable; the next protected call will
      // redirect if the backend truly rejected it. A 401 already cleared
      // the session via lib/api.ts.
      if (getSession()) {
        setIsAuthenticated(true)
        setSessionExpiry(new Date(stored.expiry))
      } else {
        setIsAuthenticated(false)
        setSessionExpiry(null)
        if (pathname && !isPublicRoute(pathname)) {
          router.replace('/session-expired')
        }
      }
    } finally {
      setIsLoading(false)
    }
  }, [pathname, router])

  useEffect(() => {
    checkSession()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Periodic local-expiry check.
  useEffect(() => {
    if (!isAuthenticated) return
    const interval = setInterval(() => {
      const s = getSession()
      if (!s || s.expiry <= Date.now()) {
        clearSession()
        setIsAuthenticated(false)
        setSessionExpiry(null)
        router.replace('/session-expired')
      }
    }, 60000)
    return () => clearInterval(interval)
  }, [isAuthenticated, router])

  const login = useCallback(
    async (password: string, rememberMe: boolean): Promise<{ success: boolean; error?: string }> => {
      try {
        const res = await api.auth.login(password, rememberMe)
        const remoteExpiry = new Date(res.expires_at).getTime()
        const expiry = Number.isFinite(remoteExpiry)
          ? remoteExpiry
          : Date.now() + (rememberMe ? REMEMBER_DURATION : SESSION_DURATION)
        setSession({ token: res.token, expiry, remembered: rememberMe })
        setIsAuthenticated(true)
        setSessionExpiry(new Date(expiry))
        return { success: true }
      } catch (err) {
        const msg =
          err instanceof Error && err.message ? err.message : 'Login failed'
        clearSession()
        return { success: false, error: msg }
      }
    },
    [],
  )

  const logout = useCallback(async () => {
    try {
      await api.auth.logout()
    } catch {
      // best-effort
    }
    clearSession()
    setIsAuthenticated(false)
    setSessionExpiry(null)
    router.replace('/')
  }, [router])

  return (
    <AuthContext.Provider value={{ isAuthenticated, isLoading, login, logout, sessionExpiry }}>
      {children}
    </AuthContext.Provider>
  )
}

export function useAuth() {
  const context = useContext(AuthContext)
  if (context === undefined) {
    throw new Error('useAuth must be used within an AuthProvider')
  }
  return context
}

// Protected route wrapper.
export function RequireAuth({ children }: { children: ReactNode }) {
  const { isAuthenticated, isLoading } = useAuth()
  const router = useRouter()
  const pathname = usePathname()

  useEffect(() => {
    if (!isLoading && !isAuthenticated) {
      router.replace(`/unauthorized?from=${encodeURIComponent(pathname || '/dashboard')}`)
    }
  }, [isAuthenticated, isLoading, router, pathname])

  if (isLoading) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background">
        <div className="flex flex-col items-center gap-4">
          <div className="h-8 w-8 animate-spin rounded-full border-2 border-primary border-t-transparent" />
          <p className="text-sm text-muted-foreground">Loading...</p>
        </div>
      </div>
    )
  }

  if (!isAuthenticated) {
    return null
  }

  return <>{children}</>
}

// Keep these exported for components (e.g. top-bar) that read the session.
export { SESSION_KEY, REMEMBER_KEY }
