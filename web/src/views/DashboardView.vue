<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { NGrid, NGridItem, NSpace, NButton, useMessage } from 'naive-ui'
import { useStore } from '@/store'
import StatTile from '@/components/StatTile.vue'
import ChartCard from '@/components/ChartCard.vue'
import BarList from '@/components/BarList.vue'
import Sparkline from '@/components/Sparkline.vue'
import { aliveRate, TIER_LABELS, tierColor } from '@/lib/grouping'

const store = useStore()
const msg = useMessage()

const stats = computed(() => store.stats)
const alivePct = computed(() => aliveRate(stats.value.total || 0, stats.value.alive || 0))
const countryCount = computed(() => Object.keys(stats.value.by_country || {}).length)
const activity = computed(() => {
  const t = stats.value.by_tier || {}
  return [t.ultrafast || 0, t.fast || 0, t.medium || 0, t.slow || 0, t.auto || 0]
})

async function refresh() {
  await store.loadStats()
  msg.success('Stats refreshed')
}

onMounted(() => {
  store.loadStats()
})
</script>

<template>
  <NSpace vertical :size="20">
    <div class="flex items-center justify-between">
      <h2 class="text-xl font-semibold m-0">Overview</h2>
      <NButton size="small" @click="refresh">Refresh</NButton>
    </div>

    <NGrid :cols="4" :x-gap="16" :y-gap="16" responsive="screen" item-responsive>
      <NGridItem span="4 m:2 l:1">
        <StatTile label="Total Proxies" :value="stats.total ?? 0" accent="#3b82f6" />
      </NGridItem>
      <NGridItem span="4 m:2 l:1">
        <StatTile label="Alive" :value="stats.alive ?? 0" accent="#22c55e" />
      </NGridItem>
      <NGridItem span="4 m:2 l:1">
        <StatTile label="Alive Rate" :value="alivePct.toFixed(1) + '%'" accent="#f59e0b" />
      </NGridItem>
      <NGridItem span="4 m:2 l:1">
        <StatTile label="Countries" :value="countryCount" accent="#a855f7" />
      </NGridItem>
    </NGrid>

    <NGrid :cols="2" :x-gap="16" :y-gap="16" responsive="screen" item-responsive>
      <NGridItem span="2 l:1">
        <ChartCard title="Country Distribution">
          <BarList :data="stats.by_country" color="#3b82f6" />
        </ChartCard>
      </NGridItem>
      <NGridItem span="2 l:1">
        <ChartCard title="Speed Tier Distribution">
          <BarList
            :data="Object.fromEntries(Object.entries(stats.by_tier || {}).map(([k, v]) => [TIER_LABELS[k] || k, v]))"
            :color="'#22c55e'"
          />
        </ChartCard>
      </NGridItem>
    </NGrid>

    <ChartCard title="Recent Check Activity">
      <Sparkline :values="activity" color="#a855f7" />
      <div class="flex gap-4 mt-2 flex-wrap text-xs opacity-70">
        <span v-for="t in ['ultrafast','fast','medium','slow','auto']" :key="t">
          <span class="inline-block w-2 h-2 rounded-full mr-1" :style="{ background: tierColor(t) }" />
          {{ TIER_LABELS[t] }}
        </span>
      </div>
    </ChartCard>
  </NSpace>
</template>
