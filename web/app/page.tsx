'use client'

import { useState, useEffect, useRef } from 'react'
import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Checkbox } from '@/components/ui/checkbox'
import { Zap, Eye, EyeOff, Loader2, Server, CheckCircle2, AlertCircle, ArrowLeft, ShieldCheck } from 'lucide-react'
import { api, ApiError } from '@/lib/api'
import { clearSession, REMEMBER_KEY } from '@/lib/session'
import { useAuth } from '@/lib/auth-context'
import { useHealthStatus } from '@/hooks/use-health'
import { useI18n } from '@/lib/i18n'
import { LanguageSwitcher } from '@/components/language-switcher'
import { ThemeToggle } from '@/components/theme-toggle'

interface ValidationError {
  field: string
  message: string
}

export default function LoginPage() {
  const router = useRouter()
  const { t } = useI18n()
  const { login, login2FA } = useAuth()
  const health = useHealthStatus()
  const [username, setUsername] = useState('admin')
  const [password, setPassword] = useState('')
  const [showPassword, setShowPassword] = useState(false)
  const [rememberMe, setRememberMe] = useState(false)
  const [isLoading, setIsLoading] = useState(false)
  const [errors, setErrors] = useState<ValidationError[]>([])
  const [loginState, setLoginState] = useState<'idle' | 'success' | 'error'>('idle')
  const [errorMessage, setErrorMessage] = useState('')
  // 2FA challenge state. When login() returns { requires2FA }, we swap the form
  // to the code-entry step without losing username/password/remember context.
  // challengeToken is the backend-issued single-use credential; the user
  // enters a 6-digit TOTP or a one-time backup code to complete the login.
  const [challengeToken, setChallengeToken] = useState('')
  const [twofaCode, setTwofaCode] = useState('')
  const twofaInputRef = useRef<HTMLInputElement>(null)

  // Restore remember-me preference and short-circuit if already authenticated.
  useEffect(() => {
    const remembered = localStorage.getItem(REMEMBER_KEY)
    if (remembered === 'true') {
      setRememberMe(true)
    }

    // Revalidate against the backend before redirecting.
    api.auth
      .session()
      .then((s) => {
        if (s?.authenticated) router.push('/dashboard')
      })
      .catch(() => {
        clearSession()
      })
  }, [router])

  const validateForm = (): boolean => {
    const newErrors: ValidationError[] = []

    if (!password.trim()) {
      newErrors.push({ field: 'password', message: t('login.passwordRequired') })
    } else if (password.length < 4) {
      newErrors.push({ field: 'password', message: t('login.passwordTooShort') })
    }

    setErrors(newErrors)
    return newErrors.length === 0
  }

  const getFieldError = (field: string): string | undefined => {
    return errors.find((e) => e.field === field)?.message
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

    try {
      const result = await login(username, password, rememberMe)
      if ('requires2FA' in result) {
        // Backend issued a challenge — swap to the 2FA code-entry step. We
        // keep username/password/rememberMe so a back-to-credentials action
        // restores the form as the user left it. Clear the password field
        // error state; the 2FA step has its own validation.
        setChallengeToken(result.challengeToken)
        setTwofaCode('')
        setErrors([])
        setIsLoading(false)
        // Autofocus the code input on the next tick so the user can type
        // immediately without tabbing.
        requestAnimationFrame(() => twofaInputRef.current?.focus())
        return
      }
      if (!result.success) {
        throw new Error(result.error || t('login.invalidPassword'))
      }

      setLoginState('success')
      router.push('/dashboard')
    } catch (err) {
      const msg =
        err instanceof ApiError
          ? err.message || t('login.invalidPassword')
          : err instanceof Error
            ? err.message
            : t('login.loginFailed')
      setLoginState('error')
      setErrorMessage(msg)
      clearSession()
    } finally {
      setIsLoading(false)
    }
  }

  // Completes the 2FA challenge. A wrong code does NOT burn the challenge on
  // the backend (it peeks until success), so the user can retry; we just
  // surface the localized backend reason and keep the step open.
  const handleTwofaSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    const code = twofaCode.trim()
    if (!code) {
      setErrors([{ field: 'twofa', message: t('login.twofaCodeRequired') }])
      return
    }
    setErrors([])
    setErrorMessage('')
    setIsLoading(true)
    setLoginState('idle')
    try {
      const result = await login2FA(challengeToken, code, rememberMe)
      if (!result.success) {
        throw new Error(result.error || t('login.invalidPassword'))
      }
      setLoginState('success')
      router.push('/dashboard')
    } catch (err) {
      const msg =
        err instanceof ApiError
          ? err.message || t('login.invalidPassword')
          : err instanceof Error
            ? err.message
            : t('login.loginFailed')
      setLoginState('error')
      setErrorMessage(msg)
    } finally {
      setIsLoading(false)
    }
  }

  // Back-to-credentials: drop the challenge, clear the code + any error, but
  // preserve username/password/rememberMe so the form is exactly as it was.
  const handleBackToCredentials = () => {
    setChallengeToken('')
    setTwofaCode('')
    setErrors([])
    setErrorMessage('')
    setLoginState('idle')
  }

  const passwordError = getFieldError('password')

  return (
    <div className="login-layout bg-background">
      <section className="login-story hidden flex-col justify-between p-12 lg:flex xl:p-16">
        <div className="flex items-center gap-3"><Zap className="h-7 w-7 text-sidebar-primary" /><span className="text-xl font-semibold">Astroxy</span></div>
        <div className="max-w-lg py-16">
          <h1 className="text-4xl font-semibold leading-tight tracking-tight xl:text-5xl">{t('workspace.loginTitle')}</h1>
          <p className="mt-6 max-w-md text-base leading-7 text-sidebar-foreground/75">{t('workspace.loginHint')}</p>
          <div className="mt-12 divide-y divide-sidebar-border border-y border-sidebar-border">
            {[
              ['addTitle', 'addHint'], ['compareTitle', 'compareHint'], ['useTitle', 'useHint'],
            ].map(([title, hint]) => <div key={title} className="flex flex-wrap items-baseline justify-between gap-2 py-5"><span className="font-medium">{t(`workspace.${title}`)}</span><span className="text-sm text-sidebar-foreground/65">{t(`workspace.${hint}`)}</span></div>)}
          </div>
        </div>
        <p className="text-sm text-sidebar-foreground/60">{t('workspace.brandDescription')}</p>
      </section>
      <div className="relative flex min-h-dvh flex-col items-center justify-center px-6 py-20">
        <div className="absolute right-5 top-5 flex gap-1"><LanguageSwitcher /><ThemeToggle /></div>
        <div className="w-full max-w-[380px]">
          <div className="mb-8">
            <div className="mb-6 flex items-center gap-2 text-primary lg:hidden"><Zap className="h-6 w-6" /><span className="text-xl font-semibold">Astroxy</span></div>
            <h2 className="text-2xl font-semibold tracking-tight">{t('login.signIn')}</h2>
            <p className="mt-2 text-sm text-muted-foreground">{t('login.tagline')}</p>
          </div>

          {/* Success state */}
          {loginState === 'success' && (
            <div className="mb-6 flex items-center gap-3 rounded-xl bg-status-healthy/10 p-4 animate-fade-in">
              <CheckCircle2 className="h-5 w-5 text-status-healthy" />
              <div>
                <p className="text-sm font-medium text-foreground">{t('login.successTitle')}</p>
                <p className="text-xs text-muted-foreground">{t('login.successDesc')}</p>
              </div>
            </div>
          )}

          {/* Error state */}
          {loginState === 'error' && errorMessage && (
            <div className="mb-6 flex items-center gap-3 rounded-xl bg-destructive/10 p-4 animate-fade-in">
              <AlertCircle className="h-5 w-5 text-destructive" />
              <div>
                <p className="text-sm font-medium text-foreground">{t('login.errorTitle')}</p>
                <p className="text-xs text-muted-foreground">{errorMessage}</p>
              </div>
            </div>
          )}

          {/* Form */}
          {challengeToken ? (
            // --- 2FA code-entry step ---
            <form onSubmit={handleTwofaSubmit} className="space-y-5">
              <div className="mb-2 flex items-center gap-2 rounded-xl bg-primary/5 p-3">
                <ShieldCheck className="h-5 w-5 text-primary" />
                <div>
                  <p className="text-sm font-medium text-foreground">{t('login.twofaTitle')}</p>
                  <p className="text-xs text-muted-foreground">{t('login.twofaDesc')}</p>
                </div>
              </div>
              <div className="space-y-2">
                <label htmlFor="twofa" className="text-sm font-medium text-foreground">
                  {t('login.twofaCodeLabel')}
                </label>
                <Input
                  ref={twofaInputRef}
                  id="twofa"
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  value={twofaCode}
                  onChange={(e) => {
                    setTwofaCode(e.target.value)
                    if (errors.length > 0) setErrors([])
                    if (loginState === 'error') {
                      setLoginState('idle')
                      setErrorMessage('')
                    }
                  }}
                  placeholder={t('login.twofaCodePlaceholder')}
                  className={cn(
                    'h-11 text-center text-lg tracking-[0.3em] transition-all duration-200',
                    getFieldError('twofa') && 'border-destructive focus-visible:ring-destructive',
                  )}
                  autoFocus
                  disabled={isLoading || loginState === 'success'}
                />
                {getFieldError('twofa') && (
                  <p className="text-sm text-destructive animate-fade-in">{getFieldError('twofa')}</p>
                )}
              </div>
              <Button
                type="submit"
                className="h-11 w-full font-medium transition-all duration-200"
                disabled={isLoading || !twofaCode || loginState === 'success'}
              >
                {isLoading ? (
                  <>
                    <Loader2 className="mr-2 h-4 w-4 animate-spin" />
                    {loginState === 'success' ? t('login.redirecting') : t('login.twofaVerifying')}
                  </>
                ) : (
                  t('login.twofaVerify')
                )}
              </Button>
              <button
                type="button"
                onClick={handleBackToCredentials}
                className="flex w-full items-center justify-center gap-1 text-sm text-muted-foreground transition-colors hover:text-foreground"
                disabled={isLoading}
              >
                <ArrowLeft className="h-4 w-4" />
                {t('login.twofaBack')}
              </button>
            </form>
          ) : (
            // --- Credentials step ---
            <form onSubmit={handleSubmit} className="space-y-5">
              <div className="space-y-2">
                <label htmlFor="username" className="text-sm font-medium text-foreground">
                  {t('login.usernameLabel')}
                </label>
                <Input
                  id="username"
                  type="text"
                  value={username}
                  onChange={(e) => {
                    setUsername(e.target.value)
                    if (errors.length > 0) {
                      setErrors([])
                    }
                    if (loginState === 'error') {
                      setLoginState('idle')
                      setErrorMessage('')
                    }
                  }}
                  placeholder={t('login.usernamePlaceholder')}
                  className="h-11 transition-all duration-200"
                  autoComplete="username"
                  disabled={isLoading || loginState === 'success'}
                />
              </div>
              <div className="space-y-2">
                <label
                  htmlFor="password"
                  className="text-sm font-medium text-foreground"
                >
                  {t('login.passwordLabel')}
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
                    placeholder={t('login.passwordPlaceholder')}
                    className={cn(
                      'h-11 pr-10 transition-all duration-200',
                      passwordError && 'border-destructive focus-visible:ring-destructive'
                    )}
                    autoComplete="current-password"
                    disabled={isLoading || loginState === 'success'}
                  />
                  <button
                    type="button"
                    onClick={() => setShowPassword(!showPassword)}
                    className="absolute right-3 top-1/2 -translate-y-1/2 text-muted-foreground transition-colors hover:text-foreground"
                    aria-label={t(showPassword ? 'workspace.hidePassword' : 'workspace.showPassword')}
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
                  {t('login.remember')}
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
                    {loginState === 'success' ? t('login.redirecting') : t('login.connecting')}
                  </>
                ) : loginState === 'success' ? (
                  <>
                    <CheckCircle2 className="mr-2 h-4 w-4" />
                    {t('login.success')}
                  </>
                ) : (
                  t('login.signIn')
                )}
              </Button>
            </form>
          )}

          {/* System status — derived from the live /api/health poll */}
          <div className="mt-8 flex items-center gap-2 border-t border-border py-5">
            <Server className="h-4 w-4 text-muted-foreground" />
            <span className="text-xs text-muted-foreground">
              {health === 'online'
                ? t('login.backendConnected')
                : health === 'connecting'
                  ? t('login.backendConnecting')
                  : t('login.backendOffline')}
            </span>
            <span
              className={cn(
                'h-2 w-2 rounded-full',
                health === 'online' && 'bg-status-healthy',
                health === 'connecting' && 'bg-status-pending animate-pulse',
                health === 'offline' && 'bg-status-unavailable',
              )}
            />
          </div>
        </div>

        {/* Footer text */}
        <p className="mt-6 max-w-sm text-center text-xs text-muted-foreground">
          {t('login.footer')}
        </p>
      </div>
    </div>
  )
}
