'use client'

import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent, AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle } from '@/components/ui/alert-dialog'
import { useI18n } from '@/lib/i18n'

const GuardContext = createContext<((owner: symbol, dirty: boolean) => void) | null>(null)
const entryKey = '__astroxyEntry'

export function requestNavigation(action: () => void) {
  const event = new CustomEvent('app:navigate', { cancelable: true, detail: action })
  if (window.dispatchEvent(event)) action()
}

export function useUnsavedChanges(dirty: boolean) {
  const setDirty = useContext(GuardContext)
  const owner = useRef(Symbol('draft'))
  useEffect(() => {
    setDirty?.(owner.current, dirty)
    return () => setDirty?.(owner.current, false)
  }, [dirty, setDirty])
}

export function NavigationGuard({ children }: { children: React.ReactNode }) {
  const { t } = useI18n()
  const dirty = useRef(false)
  const drafts = useRef(new Set<symbol>())
  const leaving = useRef(false)
  const pending = useRef<(() => void) | null>(null)
  const [open, setOpen] = useState(false)
  const setDirty = useCallback((owner: symbol, value: boolean) => {
    if (value) drafts.current.add(owner)
    else drafts.current.delete(owner)
    dirty.current = drafts.current.size > 0
    leaving.current = false
  }, [])

  useEffect(() => {
    let currentIndex = Number(history.state?.[entryKey]) || 0
    let restoring = false
    let blockedIndex: number | null = null
    const push = history.pushState
    const replace = history.replaceState
    history.replaceState = function (data, title, url) {
      replace.call(this, { ...data, [entryKey]: currentIndex }, title, url)
    }
    history.pushState = function (data, title, url) {
      currentIndex += 1
      push.call(this, { ...data, [entryKey]: currentIndex }, title, url)
    }
    history.replaceState(history.state, '', location.href)

    const prompt = (action: () => void) => { pending.current = action; setOpen(true) }
    const unload = (event: BeforeUnloadEvent) => {
      if (!dirty.current || leaving.current) return
      event.preventDefault()
      event.returnValue = ''
    }
    const navigate = (event: Event) => {
      if (!dirty.current || leaving.current) return
      event.preventDefault()
      prompt((event as CustomEvent<() => void>).detail)
    }
    const click = (event: MouseEvent) => {
      if (!dirty.current || leaving.current || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return
      const anchor = (event.target as Element)?.closest<HTMLAnchorElement>('a[href]')
      if (!anchor || anchor.download || anchor.target && anchor.target !== '_self') return
      const target = new URL(anchor.href, location.href)
      if (!['http:', 'https:'].includes(target.protocol) || target.href === location.href || target.pathname === location.pathname && target.search === location.search && target.origin === location.origin) return
      event.preventDefault()
      event.stopPropagation()
      prompt(() => location.assign(target.href))
    }
    const pop = (event: PopStateEvent) => {
      const nextIndex = event.state?.[entryKey]
      if (typeof nextIndex !== 'number') return
      if (restoring) {
        event.stopImmediatePropagation()
        if (nextIndex !== currentIndex) { history.go(currentIndex - nextIndex); return }
        restoring = false
        if (blockedIndex != null) {
          const destination = blockedIndex
          blockedIndex = null
          prompt(() => history.go(destination - currentIndex))
        }
        return
      }
      if (dirty.current && !leaving.current && nextIndex !== currentIndex) {
        event.stopImmediatePropagation()
        blockedIndex = nextIndex
        restoring = true
        history.go(currentIndex - nextIndex)
        return
      }
      leaving.current = false
      currentIndex = nextIndex
    }
    window.addEventListener('beforeunload', unload)
    window.addEventListener('app:navigate', navigate)
    document.addEventListener('click', click, true)
    window.addEventListener('popstate', pop, true)
    return () => {
      history.pushState = push
      history.replaceState = replace
      window.removeEventListener('beforeunload', unload)
      window.removeEventListener('app:navigate', navigate)
      document.removeEventListener('click', click, true)
      window.removeEventListener('popstate', pop, true)
    }
  }, [])

  const stay = () => { pending.current = null; setOpen(false) }
  return <GuardContext.Provider value={setDirty}>
    {children}
    <AlertDialog open={open} onOpenChange={(value) => { if (!value) stay() }}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{t('settings.unsavedDialogTitle')}</AlertDialogTitle>
          <AlertDialogDescription>{t('settings.unsavedDialogDesc')}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel onClick={stay}>{t('settings.stay')}</AlertDialogCancel>
          <AlertDialogAction onClick={() => {
            const action = pending.current
            pending.current = null
            leaving.current = true
            dirty.current = false
            setOpen(false)
            action?.()
          }}>{t('settings.leave')}</AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </GuardContext.Provider>
}
