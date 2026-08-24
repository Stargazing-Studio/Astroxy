'use client'

import { useEffect, useState } from 'react'
import { useTheme } from 'next-themes'
import { Sun, Moon, Monitor } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useI18n } from '@/lib/i18n'

// ThemeToggle cycles light/dark/system using next-themes. The mounted guard
// avoids a hydration mismatch: next-themes resolves the theme on the client
// only, so the icon would otherwise differ between server HTML and first paint.
export function ThemeToggle() {
  const { theme, setTheme } = useTheme()
  const { t } = useI18n()
  // mounted gates the icon render so SSR (theme unknown) does not flash a
  // mismatched icon vs. the client's resolved theme.
  const [mounted, setMounted] = useState(false)
  useEffect(() => setMounted(true), [])

  const isDark = mounted && theme === 'dark'
  const label = t('topbar.themeToggle')

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="icon"
          className="h-9 w-9"
          aria-label={label}
          tabIndex={-1}
        >
          {/* Render a neutral Sun until mounted so the server and first client
              paint agree; the actual icon resolves once next-themes hydrates. */}
          {mounted ? (
            isDark ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />
          ) : (
            <Sun className="h-4 w-4" />
          )}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem className="gap-2" onClick={() => setTheme('light')}>
          <Sun className="h-4 w-4" />
          <span>{t('topbar.themeLight')}</span>
        </DropdownMenuItem>
        <DropdownMenuItem className="gap-2" onClick={() => setTheme('dark')}>
          <Moon className="h-4 w-4" />
          <span>{t('topbar.themeDark')}</span>
        </DropdownMenuItem>
        <DropdownMenuItem className="gap-2" onClick={() => setTheme('system')}>
          <Monitor className="h-4 w-4" />
          <span>{t('topbar.themeSystem')}</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
