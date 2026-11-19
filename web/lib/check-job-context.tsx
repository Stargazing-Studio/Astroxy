'use client'

import { createContext, useContext, type ReactNode } from 'react'
import { useCheckJob } from '@/hooks/use-check-job'

const CheckJobContext = createContext<ReturnType<typeof useCheckJob> | null>(null)

export function CheckJobProvider({ children }: { children: ReactNode }) {
  const job = useCheckJob({
    onDone: () => window.dispatchEvent(new Event('app:refresh')),
  }, true)
  return <CheckJobContext.Provider value={job}>{children}</CheckJobContext.Provider>
}

export const useGlobalCheckJob = () => useContext(CheckJobContext)
