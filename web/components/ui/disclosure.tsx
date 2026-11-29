'use client'

import { ComponentProps } from 'react'
import { ChevronDown } from 'lucide-react'
import { cn } from '@/lib/utils'

export function Disclosure({ className, ...props }: ComponentProps<'details'>) {
  return <details {...props} className={cn('group/disclosure', className)} />
}

export function DisclosureTitle({ className, children, ...props }: ComponentProps<'summary'>) {
  return <summary {...props} className={cn('flex cursor-pointer list-none items-center justify-between gap-3 rounded-md py-1 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden', className)}>
    <span className="min-w-0">{children}</span>
    <ChevronDown aria-hidden="true" className="size-4 shrink-0 text-muted-foreground group-open/disclosure:rotate-180" />
  </summary>
}
