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
import { useI18n } from '@/lib/i18n'

interface AuthContextType {
  isAuthenticated: boolean
  isLoading: boolean
  login: (password: string, rememberMe: boolean) => Promise<{ success: boolean; error?: string }>
  logout: () => Promise<void>
  sessionExpiry: Date | null
  /** Authenticated username from the backend session ("" until rehydrated). */
  username: string
  /** Backend role: "admin" | "operator" | "viewer". Empty → unknown; UI must
   *  treat empty as "no admin affordances" rather than admin, except for the
   *  legacy bootstrap path where the backend defaults to admin. */
  role: string
  /** True only when the backend has explicitly confirmed role === "admin". */
  isAdmin: boolean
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
  const { t } = useI18n()
  const [isAuthenticated, setIsAuthenticated] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)
  // Identity from the backend session: username + role. Empty until the first
  // successful /api/auth/session round-trip completes. Components gate
  // admin-only UI on `isAdmin` (role === "admin"); a legacy bootstrap admin
  // gets role="admin" from the backend so they are not gated out.
  const [username, setUsername] = useState('')
  const [role, setRole] = useState('')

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
        // Echoed identity (handleSession). Absent on the legacy far-future
        // stub path; in that case leave the existing values so a bootstrap
        // admin who logged in via the RBAC path keeps their role.
        if (sess.username) setUsername(sess.username)
        if (sess.role) setRole(sess.role)
      } else {
        clearSession()
        setIsAuthenticated(false)
        setSessionExpiry(null)
        setUsername('')
        setRole('')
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
        setUsername('')
        setRole('')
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
        setUsername('')
        setRole('')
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
        // Re-resolve identity right after login so admin-only UI (Users nav,
        // backup buttons) appears without waiting for the next /auth/session
        // poll. Failing here is non-fatal: checkSession will fill it in on the
        // next mount; swallow the error so a transient network blip does not
        // log the just-authenticated user out.
        try {
          const sess = await api.auth.session()
          if (sess?.username) setUsername(sess.username)
          if (sess?.role) setRole(sess.role)
        } catch {
          /* identity re-resolve is best-effort */
        }
        return { success: true }
      } catch (err) {
        // Map the backend's AuthError (invalid password / locked out / 2FA
        // required) to a localized message. err.message carries the backend's
        // plain-text reason ("invalid password", "account disabled", …); we
        // surface it through the {msg} interpolation of login.loginFailed so the
        // user sees the reason in their locale rather than a generic "failed".
        // When there is no backend message (network/parse error) the {msg}
        // interpolation is dropped and the bare key is shown.
        const backendMsg = err instanceof Error && err.message ? err.message : ''
        const msg = backendMsg ? t('login.loginFailed', { msg: backendMsg }) : t('login.loginFailed')
        clearSession()
        return { success: false, error: msg }
      }
    },
    [t],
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
    setUsername('')
    setRole('')
    router.replace('/')
  }, [router])

  // isAdmin is derived (not stored) so a role update from checkSession's
  // /auth/session round-trip flips admin affordances immediately. The legacy
  // bootstrap admin gets role="admin" from the backend, so they are not gated
  // out; a viewer (role="viewer") sees only read UI.
  const isAdmin = role === 'admin'

  return (
    <AuthContext.Provider
      value={{ isAuthenticated, isLoading, login, logout, sessionExpiry, username, role, isAdmin }}
    >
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
  const { t } = useI18n()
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
          <p className="text-sm text-muted-foreground">{t('common.loading')}</p>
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
