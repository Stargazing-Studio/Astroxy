<script setup lang="ts">
import { NCard, NStatistic } from 'naive-ui'

defineProps<{
  label: string
  value: number | string
  suffix?: string
  accent?: string
  loading?: boolean
}>()
</script>

<template>
  <NCard class="!rounded-xl" :bordered="true" hoverable>
    <div class="flex items-center justify-between">
      <div>
        <div class="text-xs uppercase tracking-wide opacity-60 mb-1">{{ label }}</div>
        <NStatistic
          :value="value as any"
          :tabular-nums="true"
          :value-style="{ color: accent || 'inherit', fontSize: '28px' }"
        />
        <div v-if="suffix" class="text-xs opacity-50 mt-1">{{ suffix }}</div>
      </div>
    </div>
    <div v-if="loading" class="absolute inset-0 skeleton" style="z-index:1" />
  </NCard>
</template>
