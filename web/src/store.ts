import { defineStore } from 'pinia'
import { ref } from 'vue'
import { ApiClient } from '@/api/client'
import type { AppConfig, Group, Proxy, Stats } from '@/types'

const fetchImpl = (globalThis.fetch ?? (() => Promise.resolve(new Response('{}', { status: 200, headers: { 'content-type': 'application/json' } })))).bind(globalThis)

export const useStore = defineStore('app', () => {
  const api = new ApiClient(fetchImpl)

  const stats = ref<Stats>({})
  const proxies = ref<Proxy[]>([])
  const total = ref(0)
  const groups = ref<Group[]>([])
  const config = ref<AppConfig>({})
  const loading = ref(false)
  const checkRunning = ref(false)
  const checkProgress = ref({ done: 0, total: 0, alive: 0 })

  async function loadStats(): Promise<void> {
    try {
      stats.value = await api.stats()
    } catch (e) {
      console.warn('loadStats failed', e)
    }
  }

  async function loadProxies(params?: {
    country?: string
    scheme?: string
    alive?: string
    q?: string
    page?: number
    size?: number
  }): Promise<void> {
    loading.value = true
    try {
      const res = await api.proxies(params)
      proxies.value = res.items ?? []
      total.value = res.total ?? proxies.value.length
    } finally {
      loading.value = false
    }
  }

  async function loadGroups(): Promise<void> {
    try {
      groups.value = await api.groups()
    } catch (e) {
      console.warn('loadGroups failed', e)
    }
  }

  async function loadConfig(): Promise<void> {
    try {
      config.value = await api.config()
    } catch (e) {
      console.warn('loadConfig failed', e)
    }
  }

  async function saveConfig(cfg: AppConfig): Promise<void> {
    config.value = await api.saveConfig(cfg)
  }

  async function triggerCheck(): Promise<string | undefined> {
    checkRunning.value = true
    checkProgress.value = { done: 0, total: 0, alive: 0 }
    try {
      const res = await api.check()
      return res.job_id
    } finally {
      // progress will be updated via WS; unset only on no-job
      if (!checkRunning.value) checkRunning.value = false
    }
  }

  return {
    stats,
    proxies,
    total,
    groups,
    config,
    loading,
    checkRunning,
    checkProgress,
    loadStats,
    loadProxies,
    loadGroups,
    loadConfig,
    saveConfig,
    triggerCheck,
  }
})
