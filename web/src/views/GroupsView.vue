<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { NButton, NSpace, NEmpty, NTag } from 'naive-ui'
import { useStore } from '@/store'
import { buildMatrix, countryFlag, TIER_LABELS, TIERS, tierColor } from '@/lib/grouping'

const store = useStore()
const router = useRouter()
const selected = ref<{ country: string; tier: string } | null>(null)

const matrix = computed(() => buildMatrix(store.proxies))

onMounted(async () => {
  await store.loadProxies({ size: 1000 })
})

function viewGroup(country: string, tier: string) {
  selected.value = { country, tier }
  router.push({ path: '/proxies', query: { country, tier } })
}
</script>

<template>
  <NSpace vertical :size="16">
    <div class="flex items-center justify-between">
      <h2 class="text-xl font-semibold m-0">Country × Speed Tier</h2>
    </div>

    <div v-if="store.loading" class="h-64 skeleton" />

    <NEmpty v-else-if="matrix.countries.length === 0" description="No proxy data available" />

    <div v-else class="overflow-auto rounded-lg border border-solid border-white/10">
      <table class="w-full text-sm">
        <thead class="bg-white/5">
          <tr>
            <th class="text-left p-3 sticky left-0 bg-white/5">Country</th>
            <th v-for="t in TIERS" :key="t" class="p-3 text-center">
              <span class="inline-block w-2 h-2 rounded-full mr-1" :style="{ background: tierColor(t) }" />
              {{ TIER_LABELS[t] }}
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="c in matrix.countries" :key="c" class="hover:bg-white/5 transition">
            <td class="p-3 sticky left-0 bg-[#0f172a] font-medium">
              {{ countryFlag(c) }} {{ c }}
            </td>
            <td v-for="t in TIERS" :key="t" class="p-3 text-center">
              <NButton
                v-if="matrix.cells[c]?.[t]"
                text
                size="small"
                @click="viewGroup(c, t)"
              >
                <NTag :color="{ color: tierColor(t), textColor: '#fff' }" size="small" round>
                  {{ matrix.cells[c][t] }}
                </NTag>
              </NButton>
              <span v-else class="opacity-30">·</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p class="text-xs opacity-50">Click a count to view those proxies in the Proxies view.</p>
  </NSpace>
</template>
