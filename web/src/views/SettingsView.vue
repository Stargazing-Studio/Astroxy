<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NCard, NSpace, NSwitch, NInputNumber, NButton, NInput, NDivider, useMessage } from 'naive-ui'
import { useStore } from '@/store'
import type { AppConfig } from '@/types'

const store = useStore()
const msg = useMessage()
const local = ref<AppConfig>({})
const saving = ref(false)

function sync() {
  local.value = JSON.parse(JSON.stringify(store.config || {}))
}

async function save() {
  saving.value = true
  try {
    await store.saveConfig(local.value)
    msg.success('Configuration saved')
  } catch {
    msg.error('Failed to save configuration')
  } finally {
    saving.value = false
  }
}

function toggleSource(name: string, val: boolean) {
  local.value.sources = local.value.sources?.map((s) => (s.name === name ? { ...s, enabled: val } : s))
}

onMounted(async () => {
  await store.loadConfig()
  sync()
})
</script>

<template>
  <NSpace vertical :size="16">
    <div class="flex items-center justify-between">
      <h2 class="text-xl font-semibold m-0">Settings</h2>
      <NButton type="primary" :loading="saving" @click="save">Save</NButton>
    </div>

    <NCard class="!rounded-xl" title="Sources">
      <NSpace v-if="local.sources?.length" vertical :size="10">
        <div v-for="s in local.sources" :key="s.name" class="flex items-center justify-between py-2 border-b border-white/5">
          <div>
            <div class="font-medium">{{ s.name }}</div>
            <div class="text-xs opacity-50">interval: {{ s.interval || '-' }}</div>
          </div>
          <NSwitch :value="s.enabled" @update:value="(v: boolean) => toggleSource(s.name, v)" />
        </div>
      </NSpace>
      <div v-else class="opacity-50 text-sm">No sources configured.</div>
    </NCard>

    <NCard class="!rounded-xl" title="Scheduler">
      <NSpace vertical :size="12">
        <div class="flex items-center gap-3">
          <span class="w-40 text-sm">Fetch interval</span>
          <NInput
            :value="local.scheduler?.fetch_interval as string || ''"
            placeholder="e.g. 30m"
            @update:value="(v: string) => local.scheduler = { ...(local.scheduler||{}), fetch_interval: v }"
            style="width:200px"
          />
        </div>
        <div class="flex items-center gap-3">
          <span class="w-40 text-sm">Check interval</span>
          <NInput
            :value="local.scheduler?.check_interval as string || ''"
            placeholder="e.g. 10m"
            @update:value="(v: string) => local.scheduler = { ...(local.scheduler||{}), check_interval: v }"
            style="width:200px"
          />
        </div>
      </NSpace>
    </NCard>

    <NCard class="!rounded-xl" title="Checker">
      <NSpace vertical :size="12">
        <div class="flex items-center gap-3">
          <span class="w-40 text-sm">Concurrency</span>
          <NInputNumber
            :value="local.checker?.concurrency as number || 0"
            @update:value="(v: number | null) => local.checker = { ...(local.checker||{}), concurrency: v ?? 0 }"
            :min="1"
            style="width:200px"
          />
        </div>
        <div class="flex items-center gap-3">
          <span class="w-40 text-sm">Timeout</span>
          <NInput
            :value="local.checker?.timeout as string || ''"
            placeholder="e.g. 10s"
            @update:value="(v: string) => local.checker = { ...(local.checker||{}), timeout: v }"
            style="width:200px"
          />
        </div>
      </NSpace>
    </NCard>

    <NDivider />
  </NSpace>
</template>
