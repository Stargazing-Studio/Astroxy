'use client'

// Lightweight i18n: a React context holding the current locale plus a `t()`
// function that resolves dot-path keys against a nested dictionary. The locale
// is persisted in localStorage (`ep_locale`) and defaults to zh-CN per the
// product requirement (Chinese-first), falling back to the browser language.
//
// No external dependency — keeps the static export bundle small and avoids
// SSR/edge quirks. Translation dictionaries live in zh-CN.ts / en.ts.

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { zhCN } from './zh-CN'
import { en } from './en'

export type Locale = 'zh-CN' | 'en'

const LOCALE_KEY = 'ep_locale'
const DEFAULT_LOCALE: Locale = 'zh-CN'

const DICTS: Record<Locale, Record<string, unknown>> = {
  'zh-CN': zhCN,
  en,
}

// resolve digs into a nested object by dot path, returning the leaf string or
// the key itself when missing (so untranslated strings are visible in dev).
function resolve(dict: Record<string, unknown>, key: string): string {
  const parts = key.split('.')
  let cur: unknown = dict
  for (const p of parts) {
    if (cur && typeof cur === 'object' && p in (cur as Record<string, unknown>)) {
      cur = (cur as Record<string, unknown>)[p]
    } else {
      return key
    }
  }
  return typeof cur === 'string' ? cur : key
}

interface I18nContextValue {
  locale: Locale
  setLocale: (l: Locale) => void
  t: (key: string, vars?: Record<string, string | number>) => string
}

const I18nContext = createContext<I18nContextValue | undefined>(undefined)

// detectLocale picks the stored locale, else the browser language (if it
// resolves to a supported one), else the product default.
function detectLocale(): Locale {
  if (typeof window === 'undefined') return DEFAULT_LOCALE
  try {
    const stored = window.localStorage.getItem(LOCALE_KEY)
    if (stored === 'zh-CN' || stored === 'en') return stored
  } catch {
    /* ignore */
  }
  const nav = window.navigator.language
  if (nav?.toLowerCase().startsWith('zh')) return 'zh-CN'
  if (nav?.toLowerCase().startsWith('en')) return 'en'
  return DEFAULT_LOCALE
}

export function I18nProvider({ children }: { children: ReactNode }) {
  const [locale, setLocaleState] = useState<Locale>(DEFAULT_LOCALE)

  // Hydrate from storage/browser on mount.
  useEffect(() => {
    setLocaleState(detectLocale())
  }, [])

  const setLocale = useCallback((l: Locale) => {
    setLocaleState(l)
    try {
      window.localStorage.setItem(LOCALE_KEY, l)
    } catch {
      /* ignore */
    }
    // Reflect the language on <html lang> for a11y / browser spell-check.
    if (typeof document !== 'undefined') {
      document.documentElement.lang = l
    }
  }, [])

  const t = useCallback(
    (key: string, vars?: Record<string, string | number>) => {
      let str = resolve(DICTS[locale] ?? DICTS[DEFAULT_LOCALE], key)
      // Fall back to the default-locale dictionary when the key is missing from
      // the active locale (resolve returns the raw key on miss), so an
      // untranslated entry shows the default language instead of "a.b.c".
      if (str === key && locale !== DEFAULT_LOCALE) {
        str = resolve(DICTS[DEFAULT_LOCALE], key)
      }
      if (vars) {
        for (const [k, v] of Object.entries(vars)) {
          str = str.replace(new RegExp(`\\{${k}\\}`, 'g'), String(v))
        }
      }
      return str
    },
    [locale],
  )

  const value = useMemo(() => ({ locale, setLocale, t }), [locale, setLocale, t])
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext)
  if (!ctx) throw new Error('useI18n must be used within I18nProvider')
  return ctx
}
