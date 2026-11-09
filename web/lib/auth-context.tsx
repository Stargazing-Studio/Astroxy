'use client'

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  useRef,
  ReactNode,
} from 'react'
import { useRouter, usePathname } from 'next/navigation'
import { api, ApiError, getWSClient } from '@/lib/api'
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
  unauthenticatedRedirect: '/' | '/session-expired' | null
  login: (username: string, password: string, rememberMe: boolean) => Promise<LoginResult>
  // Completes a 2FA challenge returned by login(). `code` is a 6-digit TOTP or
  // a one-time backup code. On failure returns a localized error.
  login2FA: (challengeToken: string, code: string, rememberMe: boolean) => Promise<{ success: boolean; error?: string }>
  logout: () => Promise<void>
  refreshSession: () => Promise<void>
  sessionExpiry: Date | null
  /** Authenticated username from the backend session ("" until rehydrated). */
  username: string
  /** Empty until the backend confirms the current role. */
  role: string
  /** True only when the backend has explicitly confirmed role === "admin". */
  isAdmin: boolean
}

const AuthContext = createContext<AuthContextType | undefined>(undefined)

const SESSION_DURATION = 30 * 60 * 1000 // 30 minutes
const REMEMBER_DURATION = 7 * 24 * 60 * 60 * 1000 // 7 days

const PUBLIC_ROUTES = new Set(['/', '/session-expired', '/unauthorized'])

function isPublicRoute(path: string): boolean {
  return PUBLIC_ROUTES.has(path.replace(/\/+$/, '') || '/')
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const { t } = useI18n()
  const [isAuthenticated, setIsAuthenticated] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [unauthenticatedRedirect, setUnauthenticatedRedirect] = useState<'/' | '/session-expired' | null>(null)
  const sessionGeneration = useRef(0)
  const sessionRequest = useRef<{ token: string; generation: number; promise: Promise<void> } | null>(null)
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)
  const [username, setUsername] = useState('')
  const [role, setRole] = useState('')

  const checkSession = useCallback((): Promise<void> => {
    getWSClient().syncSession()
    const generation = sessionGeneration.current
    const stored = getSession()
    if (!stored || stored.expiry <= Date.now()) {
      sessionGeneration.current += 1
      if (stored) clearSession()
      getWSClient().syncSession()
      setIsAuthenticated(false)
      setSessionExpiry(null)
      setUsername('')
      setRole('')
      setIsLoading(false)
      setUnauthenticatedRedirect('/session-expired')
      return Promise.resolve()
    }

    const pending = sessionRequest.current
    if (pending?.token === stored.token && pending.generation === generation) return pending.promise

    const request = { token: stored.token, generation, promise: Promise.resolve() }
    sessionRequest.current = request
    request.promise = (async () => {
      try {
        const sess = await api.auth.session()
        if (generation !== sessionGeneration.current || getSession()?.token !== stored.token) return
        if (sess?.authenticated) {
          const remoteExpiry = new Date(sess.expires_at).getTime()
          const newExpiry = Number.isFinite(remoteExpiry) ? remoteExpiry : stored.expiry
          setSession({ token: stored.token, expiry: newExpiry, remembered: stored.remembered })
          setIsAuthenticated(true)
          setUnauthenticatedRedirect(null)
          setSessionExpiry(new Date(newExpiry))
          setUsername(sess.username || '')
          setRole(sess.role || '')
        } else {
          setUnauthenticatedRedirect('/session-expired')
          clearSession()
          setIsAuthenticated(false)
          setSessionExpiry(null)
          setUsername('')
          setRole('')
        }
      } catch (err) {
        const current = getSession()
        if (generation !== sessionGeneration.current || (current && current.token !== stored.token)) return
        setUsername('')
        setRole('')
        const rejected = err instanceof ApiError && (err.status === 401 || err.status === 403)
        if (!rejected && current) {
          setIsAuthenticated(true)
          setSessionExpiry(new Date(current.expiry))
        } else {
          clearSession()
          setIsAuthenticated(false)
          setSessionExpiry(null)
          setUnauthenticatedRedirect('/session-expired')
        }
      } finally {
        getWSClient().syncSession()
        if (generation === sessionGeneration.current) setIsLoading(false)
        if (sessionRequest.current === request) sessionRequest.current = null
      }
    })()
    return request.promise
  }, [])

  useEffect(() => {
    const refresh = () => { void checkSession() }
    const ws = getWSClient()
    const previousAuthStale = ws.onAuthStale
    ws.onAuthStale = refresh
    const onStorage = (event: StorageEvent) => {
      if (event.key !== SESSION_KEY && event.key !== null) return
      sessionGeneration.current += 1
      setUsername('')
      setRole('')
      refresh()
    }
    refresh()
    window.addEventListener('focus', refresh)
    window.addEventListener('storage', onStorage)
    return () => {
      sessionGeneration.current += 1
      if (ws.onAuthStale === refresh) ws.onAuthStale = previousAuthStale
      window.removeEventListener('focus', refresh)
      window.removeEventListener('storage', onStorage)
    }
  }, [checkSession])

  useEffect(() => {
    if (!isAuthenticated) return
    const interval = setInterval(() => {
      const s = getSession()
      if (!s || s.expiry <= Date.now()) {
        sessionGeneration.current += 1
        clearSession()
        getWSClient().syncSession()
        setIsAuthenticated(false)
        setSessionExpiry(null)
        setUsername('')
        setRole('')
        setUnauthenticatedRedirect('/session-expired')
      } else if (document.visibilityState === 'visible') {
        void checkSession()
      }
    }, 60000)
    return () => clearInterval(interval)
  }, [isAuthenticated, checkSession])

  const storeSessionAndExpiry = useCallback((token: string, expiresAt: string | undefined, rememberMe: boolean) => {
    const remoteExpiry = expiresAt ? new Date(expiresAt).getTime() : NaN
    const expiry = Number.isFinite(remoteExpiry)
      ? remoteExpiry
      : Date.now() + (rememberMe ? REMEMBER_DURATION : SESSION_DURATION)
    sessionGeneration.current += 1
    setUnauthenticatedRedirect(null)
    setIsLoading(false)
    setSession({ token, expiry, remembered: rememberMe })
    setIsAuthenticated(true)
    setSessionExpiry(new Date(expiry))
    setUsername('')
    setRole('')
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
        await checkSession()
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
    [t, checkSession, storeSessionAndExpiry],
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
        await checkSession()
        return { success: true }
      } catch (err) {
        // Backend reasons: "invalid 2FA code", "challenge expired",
        // "account disabled", etc. Surface verbatim through {msg}.
        const backendMsg = err instanceof Error && err.message ? err.message : ''
        const msg = backendMsg ? t('login.loginFailed', { msg: backendMsg }) : t('login.loginFailed')
        return { success: false, error: msg }
      }
    },
    [t, checkSession, storeSessionAndExpiry],
  )

  const logout = useCallback(async () => {
    sessionGeneration.current += 1
    const revoke = api.auth.logout()
    setUnauthenticatedRedirect('/')
    clearSession()
    getWSClient().syncSession()
    setIsAuthenticated(false)
    setIsLoading(false)
    setSessionExpiry(null)
    setUsername('')
    setRole('')
    try {
      await revoke
    } catch {
      // Local logout is independent of backend reachability.
    }
  }, [])

  const isAdmin = role === 'admin'

  return (
    <AuthContext.Provider
      value={{ isAuthenticated, isLoading, unauthenticatedRedirect, login, login2FA, logout, refreshSession: checkSession, sessionExpiry, username, role, isAdmin }}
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
  const { isAuthenticated, isLoading, unauthenticatedRedirect } = useAuth()
  const { t } = useI18n()
  const router = useRouter()
  const pathname = usePathname()

  useEffect(() => {
    if (!isLoading && !isAuthenticated && !isPublicRoute(pathname || '/')) {
      router.replace(unauthenticatedRedirect || `/unauthorized?from=${encodeURIComponent(pathname || '/dashboard')}`)
    }
  }, [isAuthenticated, isLoading, unauthenticatedRedirect, router, pathname])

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
