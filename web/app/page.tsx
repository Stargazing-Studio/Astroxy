'use client'

import { useState, useEffect } from 'react'
import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Checkbox } from '@/components/ui/checkbox'
import { Zap, Eye, EyeOff, Loader2, Server, CheckCircle2, AlertCircle } from 'lucide-react'

const REMEMBER_KEY = 'ep_remember'
const SESSION_KEY = 'ep_session'

interface ValidationError {
  field: string
  message: string
}

export default function LoginPage() {
  const router = useRouter()
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [rememberMe, setRememberMe] = useState(false)
  const [isLoading, setIsLoading] = useState(false)
  const [errors, setErrors] = useState<ValidationError[]>([])
  const [loginState, setLoginState] = useState<'idle' | 'success' | 'error'>('idle')
  const [errorMessage, setErrorMessage] = useState('')

  // Check if user was remembered
  useEffect(() => {
    const remembered = localStorage.getItem(REMEMBER_KEY)
    if (remembered === 'true') {
      setRememberMe(true)
    }
    
    // Check existing session
    const sessionData = localStorage.getItem(SESSION_KEY)
    if (sessionData) {
      try {
        const session = JSON.parse(sessionData)
        if (session.authenticated && session.expiry > Date.now()) {
          router.push('/dashboard')
        }
      } catch (e) {
        localStorage.removeItem(SESSION_KEY)
      }
    }
  }, [router])

  const validateForm = (): boolean => {
    const newErrors: ValidationError[] = []

    if (!password.trim()) {
      newErrors.push({ field: 'password', message: 'Password is required' })
    } else if (password.length < 4) {
      newErrors.push({ field: 'password', message: 'Password must be at least 4 characters' })
    }

    setErrors(newErrors)
    return newErrors.length === 0
  }

  const getFieldError = (field: string): string | undefined => {
    return errors.find(e => e.field === field)?.message
  }

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    
    if (!validateForm()) {
      return
    }

    setErrors([])
    setErrorMessage('')
    setIsLoading(true)
    setLoginState('idle')

    // Simulate authentication
    await new Promise((resolve) => setTimeout(resolve, 1500))

    // Mock validation - accept "admin", "password", or any password >= 4 chars
    const isValidPassword = password === 'admin' || password === 'password' || password.length >= 4
    
    if (isValidPassword) {
      setLoginState('success')
      
      // Store session
      const SESSION_DURATION = 30 * 60 * 1000 // 30 minutes
      const REMEMBER_DURATION = 7 * 24 * 60 * 60 * 1000 // 7 days
      const expiry = Date.now() + (rememberMe ? REMEMBER_DURATION : SESSION_DURATION)
      
      localStorage.setItem(SESSION_KEY, JSON.stringify({
        authenticated: true,
        expiry,
        remembered: rememberMe,
      }))
      
      if (rememberMe) {
        localStorage.setItem(REMEMBER_KEY, 'true')
      } else {
        localStorage.removeItem(REMEMBER_KEY)
      }
      
      // Show success briefly then redirect
      await new Promise((resolve) => setTimeout(resolve, 800))
      router.push('/dashboard')
    } else {
      setLoginState('error')
      setErrorMessage('Invalid password. Please try again.')
      setIsLoading(false)
    }
  }

  const passwordError = getFieldError('password')

  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-background">
      {/* Background effects */}
      <div className="pointer-events-none absolute inset-0">
        {/* Gradient orbs */}
        <div className="absolute left-1/4 top-1/4 h-[500px] w-[500px] -translate-x-1/2 -translate-y-1/2 rounded-full bg-primary/5 blur-3xl" />
        <div className="absolute bottom-1/4 right-1/4 h-[400px] w-[400px] translate-x-1/2 translate-y-1/2 rounded-full bg-chart-2/5 blur-3xl" />
        
        {/* Grid pattern */}
        <div 
          className="absolute inset-0 opacity-[0.02]"
          style={{
            backgroundImage: `linear-gradient(rgba(0,0,0,0.1) 1px, transparent 1px),
                              linear-gradient(90deg, rgba(0,0,0,0.1) 1px, transparent 1px)`,
            backgroundSize: '64px 64px',
          }}
        />
      </div>

      {/* Login card */}
      <div className="relative z-10 w-full max-w-[400px] px-4">
        <div className="animate-slide-up rounded-3xl border border-border bg-card/80 p-8 shadow-2xl backdrop-blur-xl">
          {/* Logo and brand */}
          <div className="mb-8 flex flex-col items-center">
            <div className="mb-4 flex h-14 w-14 items-center justify-center rounded-2xl bg-primary shadow-lg shadow-primary/25">
              <Zap className="h-7 w-7 text-primary-foreground" />
            </div>
            <h1 className="text-2xl font-bold tracking-tight text-foreground">
              Easy Proxies
            </h1>
            <p className="mt-1 text-sm text-muted-foreground">
              Proxy Pool Control Panel
            </p>
          </div>

          {/* Success state */}
          {loginState === 'success' && (
            <div className="mb-6 flex items-center gap-3 rounded-xl bg-status-healthy/10 p-4 animate-fade-in">
              <CheckCircle2 className="h-5 w-5 text-status-healthy" />
              <div>
                <p className="text-sm font-medium text-foreground">Login successful</p>
                <p className="text-xs text-muted-foreground">Redirecting to dashboard...</p>
              </div>
            </div>
          )}

          {/* Error state */}
          {loginState === 'error' && errorMessage && (
            <div className="mb-6 flex items-center gap-3 rounded-xl bg-destructive/10 p-4 animate-fade-in">
              <AlertCircle className="h-5 w-5 text-destructive" />
              <div>
                <p className="text-sm font-medium text-foreground">Login failed</p>
                <p className="text-xs text-muted-foreground">{errorMessage}</p>
              </div>
            </div>
          )}

          {/* Form */}
          <form onSubmit={handleSubmit} className="space-y-5">
            <div className="space-y-2">
              <label
                htmlFor="password"
                className="text-sm font-medium text-foreground"
              >
                Password
              </label>
              <div className="relative">
                <Input
                  id="password"
                  type={showPassword ? 'text' : 'password'}
                  value={password}
                  onChange={(e) => {
                    setPassword(e.target.value)
                    if (errors.length > 0) {
                      setErrors([])
                    }
                    if (loginState === 'error') {
                      setLoginState('idle')
                      setErrorMessage('')
                    }
                  }}
                  placeholder="Enter your password"
                  className={cn(
                    'h-11 pr-10 transition-all duration-200',
                    passwordError && 'border-destructive focus-visible:ring-destructive'
                  )}
                  autoFocus
                  disabled={isLoading || loginState === 'success'}
                />
                <button
                  type="button"
                  onClick={() => setShowPassword(!showPassword)}
                  className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground"
                  tabIndex={-1}
                >
                  {showPassword ? (
                    <EyeOff className="h-4 w-4" />
                  ) : (
                    <Eye className="h-4 w-4" />
                  )}
                </button>
              </div>
              {passwordError && (
                <p className="text-sm text-destructive animate-fade-in">{passwordError}</p>
              )}
            </div>

            {/* Remember me */}
            <div className="flex items-center gap-2">
              <Checkbox
                id="remember"
                checked={rememberMe}
                onCheckedChange={(checked) => setRememberMe(checked as boolean)}
                disabled={isLoading || loginState === 'success'}
              />
              <label
                htmlFor="remember"
                className="text-sm text-muted-foreground cursor-pointer select-none"
              >
                Remember me for 7 days
              </label>
            </div>

            <Button
              type="submit"
              className={cn(
                'h-11 w-full font-medium transition-all duration-200',
                loginState === 'success' && 'bg-status-healthy hover:bg-status-healthy'
              )}
              disabled={isLoading || !password || loginState === 'success'}
            >
              {isLoading ? (
                <>
                  <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                  {loginState === 'success' ? 'Redirecting...' : 'Connecting...'}
                </>
              ) : loginState === 'success' ? (
                <>
                  <CheckCircle2 className="mr-2 h-4 w-4" />
                  Success
                </>
              ) : (
                'Sign In'
              )}
            </Button>
          </form>

          {/* System status */}
          <div className="mt-8 flex items-center justify-center gap-2 rounded-xl bg-muted/50 px-4 py-3">
            <Server className="h-4 w-4 text-muted-foreground" />
            <span className="text-xs text-muted-foreground">
              Backend: localhost:8080
            </span>
            <span className="h-2 w-2 rounded-full bg-status-healthy animate-pulse" />
          </div>
        </div>

        {/* Footer text */}
        <p className="mt-6 text-center text-xs text-muted-foreground">
          Personal proxy pool operations dashboard
        </p>
      </div>
    </div>
  )
}
