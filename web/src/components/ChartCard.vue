<script setup lang="ts">
import { NCard, NEmpty } from 'naive-ui'

defineProps<{ title: string; loading?: boolean }>()
</script>

<template>
  <NCard class="!rounded-xl" :bordered="true">
    <template #header>
      <span class="font-semibold">{{ title }}</span>
    </template>
    <div v-if="loading" class="h-64 skeleton" />
    <slot v-else />
    <template v-if="!loading && !$slots.default" #default>
      <NEmpty description="No data" />
    </template>
  </NCard>
</template>
