<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ data?: Record<string, number>; color?: string }>()

const sorted = computed(() =>
  Object.entries(props.data || {})
    .sort((a, b) => b[1] - a[1])
    .slice(0, 15),
)
const max = computed(() => Math.max(1, ...sorted.value.map(([, v]) => v)))
</script>

<template>
  <div class="space-y-2">
    <div v-if="sorted.length === 0" class="opacity-50 text-sm">No data</div>
    <div v-for="[k, v] in sorted" :key="k" class="flex items-center gap-3">
      <span class="w-10 text-xs opacity-70">{{ k }}</span>
      <div class="flex-1 bg-white/5 rounded overflow-hidden h-4">
        <div
          class="h-full rounded transition-all"
          :style="{ width: `${(v / max) * 100}%`, background: color || '#3b82f6' }"
        />
      </div>
      <span class="w-10 text-right text-xs tabular-nums">{{ v }}</span>
    </div>
  </div>
</template>
