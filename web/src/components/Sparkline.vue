<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{ values: number[]; color?: string }>()

const w = 200
const h = 40
const max = computed(() => Math.max(1, ...props.values))
const points = computed(() => {
  const v = props.values
  if (v.length === 0) return ''
  const step = v.length > 1 ? w / (v.length - 1) : 0
  return v.map((y, i) => `${i * step},${h - (y / max.value) * h}`).join(' ')
})
</script>

<template>
  <svg :viewBox="`0 0 ${w} ${h}`" class="w-full h-10">
    <polyline
      v-if="values.length"
      :points="points"
      fill="none"
      :stroke="color || '#3b82f6'"
      stroke-width="2"
      stroke-linejoin="round"
      stroke-linecap="round"
    />
    <text v-else x="100" y="24" text-anchor="middle" fill="currentColor" opacity="0.4" font-size="12">
      no recent activity
    </text>
  </svg>
</template>
