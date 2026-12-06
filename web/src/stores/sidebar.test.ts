import { describe, it, expect, beforeEach } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useSidebarStore } from './sidebar'

describe('useSidebarStore', () => {
  beforeEach(() => { setActivePinia(createPinia()); localStorage.clear() })

  it('defaults to showing everything', () => {
    const store = useSidebarStore()
    expect(store.filter).toBe('all')
    expect(store.unreadOnly).toBe(false)
  })

  it('restores a persisted unread-only choice', () => {
    localStorage.setItem('digesterr-sidebar-filter', 'unread')
    const store = useSidebarStore()
    expect(store.filter).toBe('unread')
    expect(store.unreadOnly).toBe(true)
  })

  it('ignores a garbage stored value', () => {
    localStorage.setItem('digesterr-sidebar-filter', 'nonsense')
    expect(useSidebarStore().filter).toBe('all')
  })

  it('persists the choice on toggle', async () => {
    const store = useSidebarStore()
    store.toggleUnreadOnly()
    await Promise.resolve()
    expect(store.filter).toBe('unread')
    expect(localStorage.getItem('digesterr-sidebar-filter')).toBe('unread')
    store.toggleUnreadOnly()
    await Promise.resolve()
    expect(store.filter).toBe('all')
    expect(localStorage.getItem('digesterr-sidebar-filter')).toBe('all')
  })

  it('setFilter persists an explicit choice', async () => {
    const store = useSidebarStore()
    store.setFilter('unread')
    await Promise.resolve()
    expect(localStorage.getItem('digesterr-sidebar-filter')).toBe('unread')
  })
})
