<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue'
import {
  NDataTable, NButton, NSpace, NInput, NSelect, NTag, NPagination, NEmpty, useMessage,
} from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { useStore } from '@/store'
import { countryFlag, formatKbps, formatLatency } from '@/lib/grouping'
import type { Proxy } from '@/types'

const store = useStore()
const msg = useMessage()

const q = ref('')
const country = ref<string | null>(null)
const scheme = ref<string | null>(null)
const alive = ref<string | null>(null)
const page = ref(1)
const size = ref(20)

const aliveOptions = [
  { label: 'All', value: 'all' },
  { label: 'Alive', value: 'true' },
  { label: 'Dead', value: 'false' },
]

const schemeOptions = [
  { label: 'All', value: 'all' },
  { label: 'HTTP', value: 'http' },
  { label: 'HTTPS', value: 'https' },
  { label: 'SOCKS5', value: 'socks5' },
  { label: 'SOCKS4', value: 'socks4' },
]

async function reload() {
  await store.loadProxies({
    q: q.value || undefined,
    country: country.value && country.value !== 'all' ? country.value : undefined,
    scheme: scheme.value && scheme.value !== 'all' ? scheme.value : undefined,
    alive: alive.value && alive.value !== 'all' ? alive.value : undefined,
    page: page.value,
    size: size.value,
  })
}

const columns = computed<DataTableColumns<Proxy>>(() => [
  {
    title: 'Host',
    key: 'host',
    render: (row) => h('span', { class: 'font-mono' }, `${row.host}:${row.port}`),
  },
  { title: 'Scheme', key: 'scheme', render: (r) => h(NTag, { type: 'info', size: 'small' }, { default: () => r.scheme }) },
  {
    title: 'Country',
    key: 'country',
    render: (r) => `${countryFlag(r.country)} ${r.country_name || r.country || '-'}`,
  },
  { title: 'Latency', key: 'latency_ms', render: (r) => formatLatency(r.latency_ms) },
  { title: 'Speed', key: 'speed_kbps', render: (r) => formatKbps(r.speed_kbps) },
  { title: 'Anonymity', key: 'anonymity', render: (r) => r.anonymity || '-' },
  {
    title: 'Status',
    key: 'alive',
    render: (r) =>
      h(NTag, { type: r.alive ? 'success' : 'error', size: 'small' }, { default: () => (r.alive ? 'alive' : 'dead') }),
  },
  { title: 'Last Check', key: 'last_check', render: (r) => (r.last_check ? new Date(r.last_check).toLocaleString() : '-') },
])

async function recheckAll() {
  try {
    await store.triggerCheck()
    msg.success('Check job started')
  } catch {
    msg.error('Failed to start check')
  }
}

onMounted(reload)
</script>

<template>
  <NSpace vertical :size="16">
    <div class="flex flex-wrap gap-2 items-center">
      <NInput v-model:value="q" placeholder="Search host..." clearable style="width:200px" @update:value="reload" />
      <NSelect
        v-model:value="scheme"
        :options="schemeOptions"
        placeholder="Scheme"
        style="width:130px"
        @update:value="reload"
      />
      <NSelect
        v-model:value="alive"
        :options="aliveOptions"
        placeholder="Status"
        style="width:120px"
        @update:value="reload"
      />
      <NInput v-model:value="country" placeholder="Country (e.g. US)" clearable style="width:150px" @update:value="reload" />
      <div class="flex-1" />
      <NButton type="primary" :loading="store.checkRunning" @click="recheckAll">
        Re-check all
      </NButton>
    </div>

    <div v-if="store.loading" class="space-y-2">
      <div v-for="i in 5" :key="i" class="skeleton h-10" />
    </div>
    <NDataTable v-else :columns="columns" :data="store.proxies" :bordered="true" striped size="small" />

    <NSpace justify="end" align="center">
      <span class="text-sm opacity-60">{{ store.total }} total</span>
      <NPagination
        v-model:page="page"
        :page-count="Math.max(1, Math.ceil(store.total / size))"
        :page-size="size"
        show-size-picker
        :page-sizes="[10, 20, 50, 100]"
        @update:page="reload"
        @update:page-size="(s: number) => { size = s; reload() }"
      />
    </NSpace>

    <NEmpty v-if="!store.loading && store.proxies.length === 0" description="No proxies match your filters" />
  </NSpace>
</template>
