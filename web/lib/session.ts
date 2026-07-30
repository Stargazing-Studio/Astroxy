// Shared localStorage session helpers for the Easy Proxies UI.
// The session token is stored under `ep_session` as JSON
// `{ token, expiry, remembered }` (per docs/API_CONTRACT.md).

export const SESSION_KEY = 'ep_session'
export const REMEMBER_KEY = 'ep_remember'

export interface SessionData {
  token: string
  expiry: number // epoch ms
  remembered: boolean
}

export function getSession(): SessionData | null {
  if (typeof window === 'undefined') return null
  const raw = window.localStorage.getItem(SESSION_KEY)
  if (!raw) return null
  try {
    const parsed = JSON.parse(raw) as Partial<SessionData>
    if (!parsed || typeof parsed.token !== 'string') return null
    return {
      token: parsed.token,
      expiry: typeof parsed.expiry === 'number' ? parsed.expiry : 0,
      remembered: !!parsed.remembered,
    }
  } catch {
    return null
  }
}

export function setSession(data: SessionData): void {
  if (typeof window === 'undefined') return
  window.localStorage.setItem(SESSION_KEY, JSON.stringify(data))
  if (data.remembered) {
    window.localStorage.setItem(REMEMBER_KEY, 'true')
  } else {
    window.localStorage.removeItem(REMEMBER_KEY)
  }
}

export function clearSession(): void {
  if (typeof window === 'undefined') return
  window.localStorage.removeItem(SESSION_KEY)
  window.localStorage.removeItem(REMEMBER_KEY)
}

export function isSessionActive(): boolean {
  const s = getSession()
  return !!s && s.expiry > Date.now()
}
