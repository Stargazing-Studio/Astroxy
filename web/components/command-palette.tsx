'use client'

import { useEffect, useState } from 'react'
import { useRouter } from 'next/navigation'
import { Activity, LayoutDashboard, Network, Rss, Settings, Share2, FolderInput, Search, Users, LayoutGrid, ArrowUpRight } from 'lucide-react'
import { CommandDialog, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { useI18n } from '@/lib/i18n'
import { useAuth } from '@/lib/auth-context'
import { requestNavigation } from '@/lib/navigation-guard'

const routes = [
  { href: '/dashboard', key: 'nav.dashboard', icon: LayoutDashboard },
  { href: '/nodes', key: 'nav.nodes', icon: Network },
  { href: '/probes', key: 'probes.title', icon: Activity },
  { href: '/sources', key: 'nav.sources', icon: FolderInput },
  { href: '/groups', key: 'nav.groups', icon: LayoutGrid },
  { href: '/subscriptions', key: 'nav.subscriptions', icon: Rss },
  { href: '/distribute', key: 'nav.distribute', icon: Share2 },
  { href: '/diagnostics', key: 'nav.diagnostics', icon: Activity },
  { href: '/settings', key: 'nav.settings', icon: Settings },
  { href: '/users', key: 'nav.users', icon: Users },
]

export function CommandPalette() {
  const { t } = useI18n()
  const { isAdmin } = useAuth()
  const router = useRouter()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')

  useEffect(() => {
    const onOpen = () => setOpen(true)
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        setOpen(value => !value)
      }
    }
    window.addEventListener('command:open', onOpen)
    window.addEventListener('keydown', onKeyDown)
    return () => {
      window.removeEventListener('command:open', onOpen)
      window.removeEventListener('keydown', onKeyDown)
    }
  }, [])

  const go = (href: string) => {
    setOpen(false)
    setQuery('')
    requestNavigation(() => router.push(href))
  }
  const term = query.trim()

  return (
    <CommandDialog open={open} onOpenChange={value => { setOpen(value); if (!value) setQuery('') }} title={t('workspace.commandTitle')} description={t('workspace.commandHint')}>
      <CommandInput value={query} onValueChange={setQuery} placeholder={t('workspace.commandPlaceholder')} aria-label={t('workspace.commandPlaceholder')} />
      <CommandList>
        {term && <CommandGroup forceMount heading={t('workspace.searchNodes')}>
          <CommandItem forceMount value={`search ${term}`} onSelect={() => go(`/nodes?search=${encodeURIComponent(term)}`)}>
            <Search /><span className="min-w-0 flex-1 truncate">{t('workspace.searchFor', { query: term })}</span><ArrowUpRight />
          </CommandItem>
        </CommandGroup>}
        <CommandGroup heading={t('workspace.navigate')}>
          {routes.filter(route => isAdmin || route.href !== '/users').map(({ href, key, icon: Icon }) => (
            <CommandItem key={href} value={`${t(key)} ${href}`} onSelect={() => go(href)}>
              <Icon /><span>{t(key)}</span><span className="ml-auto text-xs text-muted-foreground">{href}</span>
            </CommandItem>
          ))}
        </CommandGroup>
      </CommandList>
      <div className="border-t px-4 py-3 text-xs text-muted-foreground">{t('workspace.commandFooter')}</div>
    </CommandDialog>
  )
}
