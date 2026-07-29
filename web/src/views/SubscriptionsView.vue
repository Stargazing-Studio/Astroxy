<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NCard, NButton, NSpace, NInput, useMessage, NCode, NEmpty } from 'naive-ui'
import { useStore } from '@/store'

const store = useStore()
const msg = useMessage()
const groupFilter = ref('')
const preview = ref('')

const baseUrl = `${location.origin}/api/sub`
const clashUrl = `${location.origin}/api/sub?format=clash`

async function copy(text: string) {
  try {
    await navigator.clipboard.writeText(text)
    msg.success('Copied to clipboard')
  } catch {
    msg.error('Copy failed')
  }
}

async function downloadClash(group?: string) {
  const u = group ? `${clashUrl}&group=${encodeURIComponent(group)}` : clashUrl
  window.open(u, '_blank')
}

async function loadPreview() {
  try {
    const res = await fetch(`${baseUrl}?format=clash${groupFilter.value ? '&group=' + encodeURIComponent(groupFilter.value) : ''}`)
    preview.value = await res.text()
  } catch {
    preview.value = ''
  }
}

onMounted(async () => {
  await store.loadGroups()
  await loadPreview()
})
</script>

<template>
  <NSpace vertical :size="16">
    <h2 class="text-xl font-semibold m-0">Subscriptions</h2>

    <NCard class="!rounded-xl">
      <NSpace vertical :size="12">
        <div>
          <div class="text-xs uppercase opacity-60 mb-1">Clash Subscription URL</div>
          <NInput :value="clashUrl" readonly>
            <template #suffix>
              <NButton size="small" @click="copy(clashUrl)">Copy</NButton>
            </template>
          </NInput>
        </div>
        <div>
          <div class="text-xs uppercase opacity-60 mb-1">Plain Subscription URL</div>
          <NInput :value="baseUrl" readonly>
            <template #suffix>
              <NButton size="small" @click="copy(baseUrl)">Copy</NButton>
            </template>
          </NInput>
        </div>
        <NSpace>
          <NButton type="primary" @click="downloadClash()">Download Clash (all)</NButton>
          <NButton @click="copy(clashUrl)">Copy Clash URL</NButton>
        </NSpace>
      </NSpace>
    </NCard>

    <NCard class="!rounded-xl">
      <NSpace align="center" class="mb-3">
        <NInput v-model:value="groupFilter" placeholder="Group filter (e.g. US-fast)" style="width:240px" />
        <NButton size="small" @click="loadPreview">Preview</NButton>
        <NButton size="small" @click="downloadClash(groupFilter)">Download this group</NButton>
      </NSpace>
      <div class="text-xs uppercase opacity-60 mb-2">Generated Groups Preview</div>
      <div v-if="store.groups.length" class="flex flex-wrap gap-2 mb-3">
        <NButton
          v-for="g in store.groups"
          :key="`${g.country}-${g.tier}`"
          size="small"
          @click="groupFilter = `${g.country}-${g.tier}`; loadPreview()"
        >
          {{ g.country }}-{{ g.tier }} ({{ g.count }})
        </NButton>
      </div>
      <div v-if="preview" class="max-h-96 overflow-auto">
        <NCode :code="preview" language="yaml" word-wrap />
      </div>
      <NEmpty v-else description="No preview available" />
    </NCard>
  </NSpace>
</template>
