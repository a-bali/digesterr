import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

const STORAGE_KEY = 'digesterr-sidebar-filter'

// 'all'    — list every feed and digest config, as the sidebar always did
// 'unread' — list only rows that have unread items, and hide any section or
//            category left with nothing to show
export type SidebarFilter = 'all' | 'unread'

function loadFilter(): SidebarFilter {
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (saved === 'all' || saved === 'unread') return saved
  } catch { /* ignore */ }
  return 'all'
}

export const useSidebarStore = defineStore('sidebar', () => {
  const filter = ref<SidebarFilter>(loadFilter())
  const unreadOnly = computed(() => filter.value === 'unread')

  watch(filter, (f) => {
    try { localStorage.setItem(STORAGE_KEY, f) } catch { /* ignore */ }
  })

  function setFilter(f: SidebarFilter) { filter.value = f }
  function toggleUnreadOnly() { filter.value = unreadOnly.value ? 'all' : 'unread' }

  return { filter, unreadOnly, setFilter, toggleUnreadOnly }
})
