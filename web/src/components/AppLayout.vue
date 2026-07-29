<script setup lang="ts">
import { h, ref } from 'vue'
import { RouterLink, RouterView, useRoute } from 'vue-router'
import {
  NLayout, NLayoutSider, NLayoutHeader, NLayoutContent,
  NMenu, NButton, NSpace, NText,
} from 'naive-ui'
import type { MenuOption } from 'naive-ui'
import { useTheme } from '@/theme'

const { isDark, toggle } = useTheme()
const collapsed = ref(false)
const route = useRoute()

const menuOptions: MenuOption[] = [
  { label: () => h(RouterLink, { to: '/dashboard' }, { default: () => 'Dashboard' }), key: '/dashboard' },
  { label: () => h(RouterLink, { to: '/proxies' }, { default: () => 'Proxies' }), key: '/proxies' },
  { label: () => h(RouterLink, { to: '/groups' }, { default: () => 'Groups' }), key: '/groups' },
  { label: () => h(RouterLink, { to: '/subscriptions' }, { default: () => 'Subscriptions' }), key: '/subscriptions' },
  { label: () => h(RouterLink, { to: '/settings' }, { default: () => 'Settings' }), key: '/settings' },
]
</script>

<template>
  <NLayout has-sider class="h-screen">
    <NLayoutSider
      bordered
      collapse-mode="width"
      :collapsed-width="64"
      :width="220"
      :collapsed="collapsed"
      show-trigger
      @collapse="collapsed = true"
      @expand="collapsed = false"
      class="proxypool-sider"
    >
      <div class="flex items-center gap-2 px-4 py-5">
        <span class="text-2xl text-brand-400 font-bold">⚡</span>
        <NText v-if="!collapsed" strong class="text-lg">ProxyPool</NText>
      </div>
      <NMenu
        :value="route.path"
        :options="menuOptions"
        :collapsed="collapsed"
        :collapsed-width="64"
        :collapsed-icon-size="22"
      />
    </NLayoutSider>

    <NLayout>
      <NLayoutHeader bordered class="px-6 h-14 flex items-center justify-between proxypool-header">
        <NText strong class="text-base">{{ (route.meta?.title as string) || 'ProxyPool' }}</NText>
        <NSpace align="center">
          <NButton quaternary size="small" @click="toggle">
            <template #icon>
              <span :class="isDark ? 'i-carbon-moon' : 'i-carbon-sun'" />
            </template>
            {{ isDark ? 'Dark' : 'Light' }}
          </NButton>
        </NSpace>
      </NLayoutHeader>
      <NLayoutContent class="p-6 proxypool-content">
        <RouterView />
      </NLayoutContent>
    </NLayout>
  </NLayout>
</template>

<style scoped>
.proxypool-sider :deep(.n-layout-sider) {
  background: #111827;
}
.proxypool-header {
  background: #0f172a;
}
.proxypool-content {
  background: #0f172a;
}
</style>
