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

// login() result. When the account has 2FA enabled, the backend responds with
// a challenge instead of a token; the caller must then prompt for a 6-digit
// code and call login2FA(challengeToken, code) to complete the login.
//   - success: full login completed.
//   - requires2FA: backend issued a challenge token; UI collects a code.
//   - failure: backend rejected (wrong password, account disabled, …).
type LoginResult =
  | { success: true }
  | { requires2FA: true; challengeToken: string }
  | { success: false; error?: string }

interface AuthContextType {
  isAuthenticated: boolean
  isLoading: boolean
  login: (username: string, password: string, rememberMe: boolean) => Promise<LoginResult>
  // Completes a 2FA challenge returned by login(). `code` is a 6-digit TOTP or
  // a one-time backup code. On failure returns a localized error.
  login2FA: (challengeToken: string, code: string, rememberMe: boolean) => Promise<{ success: boolean; error?: string }>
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

  // settleIdentity re-resolves username/role from /api/auth/session and is
  // shared by both the immediate-success login path and login2FA, so admin-only
  // UI (Users nav, backup buttons) appears without waiting for the next poll.
  // Failing here is non-fatal: checkSession will fill it in on the next mount.
  const settleIdentity = useCallback(async () => {
    try {
      const sess = await api.auth.session()
      if (sess?.username) setUsername(sess.username)
      if (sess?.role) setRole(sess.role)
    } catch {
      /* identity re-resolve is best-effort */
    }
  }, [])

  // storeSessionAndExpiry persists the session token + sets the expiry clocks
  // used by both login paths. The backend's expires_at is authoritative; if it
  // is missing (shouldn't happen on the RBAC path, but the legacy far-future
  // stub path omits it) we fall back to a local duration derived from rememberMe.
  const storeSessionAndExpiry = useCallback((token: string, expiresAt: string | undefined, rememberMe: boolean) => {
    const remoteExpiry = expiresAt ? new Date(expiresAt).getTime() : NaN
    const expiry = Number.isFinite(remoteExpiry)
      ? remoteExpiry
      : Date.now() + (rememberMe ? REMEMBER_DURATION : SESSION_DURATION)
    setSession({ token, expiry, remembered: rememberMe })
    setIsAuthenticated(true)
    setSessionExpiry(new Date(expiry))
  }, [])

  const login = useCallback(
    async (username: string, password: string, rememberMe: boolean): Promise<LoginResult> => {
      try {
        const res = await api.auth.login(username, password, rememberMe)
        // 2FA-enabled account: backend issued a challenge, not a token. Do
        // NOT persist anything yet — the caller must complete login2FA(). We
        // stay unauthenticated so protected routes keep gating.
        if (res.requires_2fa && res.challenge_token) {
          return { requires2FA: true, challengeToken: res.challenge_token }
        }
        if (!res.token) {
          // Defensive: a non-2FA response without a token is a contract
          // violation; surface it as a generic failure rather than crash.
          clearSession()
          return { success: false, error: t('login.loginFailed') }
        }
        storeSessionAndExpiry(res.token, res.expires_at, rememberMe)
        await settleIdentity()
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
    [t, settleIdentity, storeSessionAndExpiry],
  )

  const login2FA = useCallback(
    async (
      challengeToken: string,
      code: string,
      rememberMe: boolean,
    ): Promise<{ success: boolean; error?: string }> => {
      try {
        const res = await api.auth.login2FA(challengeToken, code)
        storeSessionAndExpiry(res.token, res.expires_at, rememberMe)
        await settleIdentity()
        return { success: true }
      } catch (err) {
        // Backend reasons: "invalid 2FA code", "challenge expired",
        // "account disabled", etc. Surface verbatim through {msg}.
        const backendMsg = err instanceof Error && err.message ? err.message : ''
        const msg = backendMsg ? t('login.loginFailed', { msg: backendMsg }) : t('login.loginFailed')
        return { success: false, error: msg }
      }
    },
    [t, settleIdentity, storeSessionAndExpiry],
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
      value={{ isAuthenticated, isLoading, login, login2FA, logout, sessionExpiry, username, role, isAdmin }}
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
