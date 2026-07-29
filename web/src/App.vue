<script setup lang="ts">
import { onMounted, watch } from 'vue'
import { useRoute } from 'vue-router'
import { NConfigProvider, NLoadingBarProvider, NMessageProvider, NDialogProvider, NNotificationProvider } from 'naive-ui'
import { useTheme } from '@/theme'
import AppLayout from '@/components/AppLayout.vue'
import { wsClient } from '@/api/ws'
import { useStore } from '@/store'

const { naiveTheme, overrides } = useTheme()
const route = useRoute()
const store = useStore()

watch(
  () => route.meta?.title,
  (t) => {
    if (t) document.title = `${String(t)} · ProxyPool`
  },
  { immediate: true },
)

onMounted(() => {
  wsClient.connect()
  wsClient.on((msg) => {
    if (msg.type === 'check.progress') {
      store.checkProgress = { done: (msg as any).done, total: (msg as any).total, alive: (msg as any).alive }
      if ((msg as any).done >= (msg as any).total && (msg as any).total > 0) {
        store.checkRunning = false
        store.loadStats()
      }
    }
  })
})
</script>

<template>
  <NConfigProvider :theme="naiveTheme" :theme-overrides="overrides">
    <NLoadingBarProvider>
      <NMessageProvider>
        <NDialogProvider>
          <NNotificationProvider>
            <AppLayout />
          </NNotificationProvider>
        </NDialogProvider>
      </NMessageProvider>
    </NLoadingBarProvider>
  </NConfigProvider>
</template>
