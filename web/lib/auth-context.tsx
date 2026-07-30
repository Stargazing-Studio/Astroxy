'use client'

import { createContext, useContext, useState, useEffect, useCallback, ReactNode } from 'react'
import { useRouter, usePathname } from 'next/navigation'

interface AuthContextType {
  isAuthenticated: boolean
  isLoading: boolean
  login: (password: string, rememberMe: boolean) => Promise<{ success: boolean; error?: string }>
  logout: () => void
  sessionExpiry: Date | null
}

const AuthContext = createContext<AuthContextType | undefined>(undefined)

const SESSION_KEY = 'ep_session'
const REMEMBER_KEY = 'ep_remember'
const SESSION_DURATION = 30 * 60 * 1000 // 30 minutes
const REMEMBER_DURATION = 7 * 24 * 60 * 60 * 1000 // 7 days

interface Session {
  authenticated: boolean
  expiry: number
  remembered: boolean
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const router = useRouter()
  const pathname = usePathname()
  const [isAuthenticated, setIsAuthenticated] = useState(false)
  const [isLoading, setIsLoading] = useState(true)
  const [sessionExpiry, setSessionExpiry] = useState<Date | null>(null)

  // Check session on mount
  useEffect(() => {
    const checkSession = () => {
      try {
        const sessionData = localStorage.getItem(SESSION_KEY)
        if (sessionData) {
          const session: Session = JSON.parse(sessionData)
          if (session.authenticated && session.expiry > Date.now()) {
            setIsAuthenticated(true)
            setSessionExpiry(new Date(session.expiry))
            // Extend session on activity if not remembered
            if (!session.remembered) {
              extendSession()
            }
          } else {
            // Session expired
            clearSession()
            if (pathname !== '/' && pathname !== '/unauthorized' && pathname !== '/session-expired') {
              router.push('/session-expired')
            }
          }
        }
      } catch (e) {
        clearSession()
      }
      setIsLoading(false)
    }

    checkSession()
  }, [pathname, router])

  // Session expiry check interval
  useEffect(() => {
    if (!isAuthenticated) return

    const interval = setInterval(() => {
      const sessionData = localStorage.getItem(SESSION_KEY)
      if (sessionData) {
        const session: Session = JSON.parse(sessionData)
        if (session.expiry <= Date.now()) {
          clearSession()
          setIsAuthenticated(false)
          router.push('/session-expired')
        }
      }
    }, 60000) // Check every minute

    return () => clearInterval(interval)
  }, [isAuthenticated, router])

  const extendSession = useCallback(() => {
    const sessionData = localStorage.getItem(SESSION_KEY)
    if (sessionData) {
      const session: Session = JSON.parse(sessionData)
      if (!session.remembered) {
        const newExpiry = Date.now() + SESSION_DURATION
        session.expiry = newExpiry
        localStorage.setItem(SESSION_KEY, JSON.stringify(session))
        setSessionExpiry(new Date(newExpiry))
      }
    }
  }, [])

  const clearSession = useCallback(() => {
    localStorage.removeItem(SESSION_KEY)
    setSessionExpiry(null)
  }, [])

  const login = useCallback(async (password: string, rememberMe: boolean): Promise<{ success: boolean; error?: string }> => {
    // Simulate API call
    await new Promise((resolve) => setTimeout(resolve, 1500))

    // Mock validation - in production this would be a real API call
    if (password.length < 4) {
      return { success: false, error: 'Password must be at least 4 characters' }
    }

    if (password !== 'admin' && password !== 'password' && password.length < 4) {
      return { success: false, error: 'Invalid password' }
    }

    const expiry = Date.now() + (rememberMe ? REMEMBER_DURATION : SESSION_DURATION)
    const session: Session = {
      authenticated: true,
      expiry,
      remembered: rememberMe,
    }

    localStorage.setItem(SESSION_KEY, JSON.stringify(session))
    if (rememberMe) {
      localStorage.setItem(REMEMBER_KEY, 'true')
    } else {
      localStorage.removeItem(REMEMBER_KEY)
    }

    setIsAuthenticated(true)
    setSessionExpiry(new Date(expiry))

    return { success: true }
  }, [])

  const logout = useCallback(() => {
    clearSession()
    localStorage.removeItem(REMEMBER_KEY)
    setIsAuthenticated(false)
    router.push('/')
  }, [clearSession, router])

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

// Protected route wrapper
export function RequireAuth({ children }: { children: ReactNode }) {
  const { isAuthenticated, isLoading } = useAuth()
  const router = useRouter()
  const pathname = usePathname()

  useEffect(() => {
    if (!isLoading && !isAuthenticated) {
      router.push(`/unauthorized?from=${encodeURIComponent(pathname)}`)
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
