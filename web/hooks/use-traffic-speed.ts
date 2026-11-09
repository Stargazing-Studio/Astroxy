'use client'

import { useEffect, useState } from 'react'
import { getWSClient } from '@/lib/api'

export function useTrafficSpeed() {
  const [speed, setSpeed] = useState<{ upload?: number; download?: number }>({})
  useEffect(() => {
    const reset = () => setSpeed({})
    window.addEventListener('ws:paused', reset)
    const unsubscribe = getWSClient().onTraffic((event) => {
      setSpeed({ upload: event.currentUploadSpeed, download: event.currentDownloadSpeed })
    })
    return () => {
      window.removeEventListener('ws:paused', reset)
      unsubscribe()
    }
  }, [])
  return speed
}
