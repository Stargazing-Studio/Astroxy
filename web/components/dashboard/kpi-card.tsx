'use client'

import { useRouter } from 'next/navigation'
import { cn } from '@/lib/utils'
import { LucideIcon } from 'lucide-react'
import { useI18n } from '@/lib/i18n'

interface KPICardProps {
  title: string
  value: string | number
  subtitle?: string
  icon: LucideIcon
  trend?: {
    value: number
    isPositive: boolean
  }
  variant?: 'default' | 'healthy' | 'warning' | 'danger' | 'info'
  href?: string
}

const variantStyles = {
  default: {
    icon: 'text-muted-foreground',
    bg: 'bg-muted/50',
  },
  healthy: {
    icon: 'text-status-healthy',
    bg: 'bg-status-healthy/10',
  },
  warning: {
    icon: 'text-status-pending',
    bg: 'bg-status-pending/10',
  },
  danger: {
    icon: 'text-status-unavailable',
    bg: 'bg-status-unavailable/10',
  },
  info: {
    icon: 'text-primary',
    bg: 'bg-primary/10',
  },
}

export function KPICard({
  title,
  value,
  subtitle,
  icon: Icon,
  trend,
  variant = 'default',
  href,
}: KPICardProps) {
  const router = useRouter()
  const { t } = useI18n()
  const styles = variantStyles[variant]
  const isClickable = !!href

  const handleClick = () => {
    if (href) {
      router.push(href)
    }
  }

  return (
    <div 
      className={cn(
        "group relative flex h-[100px] flex-col justify-between overflow-hidden rounded-2xl border border-border bg-card p-4 transition-all duration-300",
        isClickable && "cursor-pointer hover:border-primary/50 hover:shadow-lg hover:shadow-primary/5",
        !isClickable && "hover:border-border/80 hover:shadow-lg hover:shadow-black/5"
      )}
      onClick={handleClick}
      role={isClickable ? "button" : undefined}
      tabIndex={isClickable ? 0 : undefined}
      onKeyDown={(e) => {
        if (isClickable && (e.key === 'Enter' || e.key === ' ')) {
          e.preventDefault()
          handleClick()
        }
      }}
    >
      {/* Top row: title + icon */}
      <div className="flex items-start justify-between gap-2">
        <p className="text-xs font-medium text-muted-foreground truncate">{title}</p>
        <div
          className={cn(
            'flex h-8 w-8 shrink-0 items-center justify-center rounded-lg transition-transform duration-300 group-hover:scale-110',
            styles.bg
          )}
        >
          <Icon className={cn('h-4 w-4', styles.icon)} />
        </div>
      </div>
      
      {/* Bottom row: value + subtitle/trend */}
      <div>
        <p className="text-xl font-semibold tracking-tight text-foreground truncate">
          {value}
        </p>
        {subtitle && (
          <p className="text-[10px] text-muted-foreground truncate">{subtitle}</p>
        )}
        {trend && (
          <p className="text-[10px]">
            <span
              className={cn(
                'font-medium',
                trend.isPositive ? 'text-status-healthy' : 'text-status-unavailable'
              )}
            >
              {trend.isPositive ? '+' : ''}{trend.value}%
            </span>
            <span className="text-muted-foreground ml-1">{t('kpi.vsLast')}</span>
          </p>
        )}
      </div>
      
      {/* Hover indicator for clickable cards */}
      {isClickable && (
        <div className="absolute bottom-0 left-0 right-0 h-0.5 bg-primary scale-x-0 transition-transform duration-300 group-hover:scale-x-100" />
      )}
    </div>
  )
}
