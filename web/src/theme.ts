import { computed, ref, watch } from 'vue'
import { darkTheme, type GlobalThemeOverrides } from 'naive-ui'

export type ThemeMode = 'dark' | 'light'

const STORAGE_KEY = 'proxypool-theme'

const mode = ref<ThemeMode>((localStorage.getItem(STORAGE_KEY) as ThemeMode) || 'dark')

watch(mode, (m) => {
  localStorage.setItem(STORAGE_KEY, m)
}, { immediate: true })

export function useTheme() {
  const naiveTheme = computed(() => (mode.value === 'dark' ? darkTheme : null))
  const isDark = computed(() => mode.value === 'dark')

  const overrides = computed<GlobalThemeOverrides>(() => ({
    common: {
      primaryColor: '#3b82f6',
      primaryColorHover: '#5aa0ff',
      primaryColorPressed: '#2563eb',
      borderRadius: '8px',
    },
  }))

  function toggle() {
    mode.value = mode.value === 'dark' ? 'light' : 'dark'
  }

  return { mode, naiveTheme, isDark, overrides, toggle }
}
