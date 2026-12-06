import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'
import FeedSidebar from './FeedSidebar.vue'
import FeedRow from './FeedRow.vue'
import type { Feed, DigestConfig } from '../types/api'

vi.mock('../services/api', () => ({
  feedApi: {
    list: vi.fn().mockResolvedValue([]),
    create: vi.fn(), update: vi.fn(), delete: vi.fn(),
    getItems: vi.fn().mockResolvedValue({ items: [] }),
    fetch: vi.fn(), markRead: vi.fn(), markAllRead: vi.fn(),
    unreadCounts: vi.fn().mockResolvedValue({}),
    savedCount: vi.fn().mockResolvedValue({ count: 0 }),
  },
  digestApi: {
    listConfigs: vi.fn().mockResolvedValue([]),
    createConfig: vi.fn(), updateConfig: vi.fn(), deleteConfig: vi.fn(), getConfig: vi.fn(),
    generate: vi.fn(),
    listResults: vi.fn().mockResolvedValue({ results: [], has_more: false }),
    getResult: vi.fn(), updateResultStatus: vi.fn(), deleteResult: vi.fn(),
    listResultItems: vi.fn().mockResolvedValue([]),
    unreadCounts: vi.fn().mockResolvedValue({}),
  },
  itemApi: { updateStatus: vi.fn(), getItem: vi.fn(), extract: vi.fn() },
  logsApi: { list: vi.fn().mockResolvedValue({ entries: [], total: 0, has_more: false }) },
  setAuthToken: vi.fn(), getAuthToken: vi.fn(() => null), setOnUnauthorized: vi.fn(),
  ApiError: class extends Error {},
}))

// jsdom lacks matchMedia (vueuse's useBreakpoints) and ResizeObserver (reka-ui).
window.matchMedia = window.matchMedia || ((query: string) => ({
  matches: false, media: query, onchange: null,
  addListener: () => {}, removeListener: () => {},
  addEventListener: () => {}, removeEventListener: () => {},
  dispatchEvent: () => false,
})) as MediaQueryList

class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
vi.stubGlobal('ResizeObserver', ResizeObserverStub)

const baseFeed: Feed = {
  id: 1, user_id: 1, category: '', type: 'rss', name: 'Uncategorised Busy', url: 'https://example.com/a',
  config: '', min_score: 0, last_fetched_at: null, status: 'ok', extract_content: 0,
  last_error: '', last_error_at: null, last_error_severity: '', created_at: '', updated_at: '',
}
const foodBusy: Feed = { ...baseFeed, id: 2, category: 'Food', name: 'Food Busy' }
const foodQuiet: Feed = { ...baseFeed, id: 3, category: 'Food', name: 'Food Quiet' }
const techQuiet: Feed = { ...baseFeed, id: 4, category: 'Tech', name: 'Tech Quiet' }
const uncategorisedQuiet: Feed = { ...baseFeed, id: 5, name: 'Uncategorised Quiet' }

const digestBusy: DigestConfig = {
  id: 7, user_id: 1, name: 'Busy Digest', schedule: '0 8 * * *', config: '{}',
  last_error: '', last_error_at: null, created_at: '', updated_at: '',
}
const digestQuiet: DigestConfig = { ...digestBusy, id: 8, name: 'Quiet Digest' }

async function mountSidebar() {
  const pinia = createPinia()
  setActivePinia(pinia)
  const { digestApi } = await import('../services/api')
  vi.mocked(digestApi.listConfigs).mockResolvedValue([digestBusy, digestQuiet])
  vi.mocked(digestApi.unreadCounts).mockResolvedValue({ [digestBusy.id]: 3, [digestQuiet.id]: 0 })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: FeedSidebar }] })
  const wrapper = mount(FeedSidebar, { global: { plugins: [pinia, router] } })
  await flushPromises()

  // FeedSidebar does not load feeds itself (HomeView calls fetchFeeds), so seed
  // the store directly, as the other sidebar tests do.
  const { useFeedStore } = await import('../stores/feed')
  const feedStore = useFeedStore(pinia)
  feedStore.feeds.push(baseFeed, foodBusy, foodQuiet, techQuiet, uncategorisedQuiet)
  feedStore.unreadCounts = {
    [baseFeed.id]: 2, [foodBusy.id]: 5, [foodQuiet.id]: 0, [techQuiet.id]: 0, [uncategorisedQuiet.id]: 0,
  }
  await flushPromises()
  return { wrapper, pinia }
}

const rowNames = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAllComponents(FeedRow).map(r => (r.props('feed') as Feed).name)

const sectionHeaders = (wrapper: ReturnType<typeof mount>) =>
  (wrapper.element as HTMLElement).querySelectorAll('button.uppercase').length

function text(root: HTMLElement, needle: string) {
  return (root.textContent ?? '').includes(needle)
}

describe('FeedSidebar unread-only filter', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    localStorage.clear()
    vi.clearAllMocks()
  })

  it('lists every feed and digest by default', async () => {
    const { wrapper } = await mountSidebar()
    const root = wrapper.element as HTMLElement

    expect(rowNames(wrapper).sort()).toEqual(
      ['Uncategorised Busy', 'Food Busy', 'Food Quiet', 'Tech Quiet', 'Uncategorised Quiet'].sort())
    expect(text(root, 'Busy Digest')).toBe(true)
    expect(text(root, 'Quiet Digest')).toBe(true)
    expect(text(root, 'Tech')).toBe(true)
    wrapper.unmount()
  })

  it('hides rows without unread items, and the categories they left empty', async () => {
    localStorage.setItem('digesterr-sidebar-filter', 'unread')
    const { wrapper } = await mountSidebar()
    const root = wrapper.element as HTMLElement

    expect(rowNames(wrapper).sort()).toEqual(['Uncategorised Busy', 'Food Busy'].sort())
    expect(text(root, 'Busy Digest')).toBe(true)

    // A digest config with zero unread, and a category whose only feed is read,
    // both disappear entirely — the section/category header goes with them.
    expect(text(root, 'Quiet Digest')).toBe(false)
    expect(text(root, 'Tech')).toBe(false)
    // Food still has one unread feed, so its header stays.
    expect(text(root, 'Food')).toBe(true)
    wrapper.unmount()
  })

  it('hides a whole section when it has nothing unread', async () => {
    localStorage.setItem('digesterr-sidebar-filter', 'unread')
    const { wrapper, pinia } = await mountSidebar()
    const { useDigestStore } = await import('../stores/digest')
    const root = wrapper.element as HTMLElement

    // Every digest read → the Digests header (and its + button) goes away too.
    useDigestStore(pinia).unreadCounts = { [digestBusy.id]: 0, [digestQuiet.id]: 0 }
    await flushPromises()
    expect(text(root, 'Digests')).toBe(false)
    expect(root.querySelector('button[title="Create digest config"]')).toBeNull()

    // Every feed read → the Feeds header goes away, and the list is empty.
    const { useFeedStore } = await import('../stores/feed')
    useFeedStore(pinia).unreadCounts = {
      [baseFeed.id]: 0, [foodBusy.id]: 0, [foodQuiet.id]: 0, [techQuiet.id]: 0, [uncategorisedQuiet.id]: 0,
    }
    await flushPromises()
    expect(text(root, 'Feeds')).toBe(false)
    expect(wrapper.findAllComponents(FeedRow)).toHaveLength(0)
    wrapper.unmount()
  })

  it('keeps rows visible while the unread counts are still unknown', async () => {
    // A missing count means "not asked yet", not zero. Filtering on unknown would
    // blank the sidebar on first paint and leave it blank after a failed call.
    localStorage.setItem('digesterr-sidebar-filter', 'unread')
    const { wrapper, pinia } = await mountSidebar()
    const { useFeedStore } = await import('../stores/feed')
    const { useDigestStore } = await import('../stores/digest')
    useFeedStore(pinia).unreadCounts = {}
    useDigestStore(pinia).unreadCounts = {}
    await flushPromises()

    expect(rowNames(wrapper)).toHaveLength(5)
    expect(text(wrapper.element as HTMLElement, 'Quiet Digest')).toBe(true)
    wrapper.unmount()
  })

  it('toggles the mode from the sidebar corner button and persists it', async () => {
    const { wrapper } = await mountSidebar()
    const root = wrapper.element as HTMLElement
    const toggle = root.querySelector('[data-sidebar-unread-toggle]') as HTMLButtonElement
    expect(toggle).toBeTruthy()
    expect(toggle.getAttribute('aria-pressed')).toBe('false')

    await wrapper.find('[data-sidebar-unread-toggle]').trigger('click')
    await flushPromises()

    expect(toggle.getAttribute('aria-pressed')).toBe('true')
    expect(localStorage.getItem('digesterr-sidebar-filter')).toBe('unread')
    expect(rowNames(wrapper).sort()).toEqual(['Uncategorised Busy', 'Food Busy'].sort())

    await wrapper.find('[data-sidebar-unread-toggle]').trigger('click')
    await flushPromises()

    expect(toggle.getAttribute('aria-pressed')).toBe('false')
    expect(localStorage.getItem('digesterr-sidebar-filter')).toBe('all')
    expect(rowNames(wrapper)).toHaveLength(5)
    wrapper.unmount()
  })

  // The control is an ICON on the first row, not a labelled control of its own.
  // jsdom does no layout, so the "same row" part is pinned structurally: the
  // toggle must be a sibling of the Saved button inside one flex row, and it must
  // carry no text — a label was tried and made the row read as two controls.
  it('is an icon-only control sharing the Saved row', async () => {
    const { wrapper } = await mountSidebar()
    const root = wrapper.element as HTMLElement
    const toggle = root.querySelector('[data-sidebar-unread-toggle]') as HTMLButtonElement

    const saved = Array.from(root.querySelectorAll('button'))
      .find(b => (b.textContent ?? '').includes('Saved items')) as HTMLButtonElement
    expect(saved).toBeDefined()
    expect(toggle.parentElement).toBe(saved.parentElement)
    expect(toggle.parentElement?.className).toContain('flex')

    // No visible text of its own — the accessible name comes from aria-label.
    expect((toggle.textContent ?? '').trim()).toBe('')
    expect(toggle.getAttribute('aria-label')).toBeTruthy()
    expect(toggle.querySelector('svg')).not.toBeNull()

    // The label states the current mode, the tooltip the action.
    expect(toggle.getAttribute('aria-label')).toContain('Showing all')
    expect(toggle.getAttribute('title')).toContain('show unread only')
    wrapper.unmount()
  })

  it('keeps one action-reveal group per visible row', async () => {
    // The filter must not break the reveal contract: a hidden row is not
    // rendered, so the number of reveal groups tracks the visible rows.
    localStorage.setItem('digesterr-sidebar-filter', 'unread')
    const { wrapper } = await mountSidebar()
    const groups = (wrapper.element as HTMLElement).querySelectorAll('[data-row-actions]')
    expect(groups.length).toBe(wrapper.findAllComponents(FeedRow).length)
    wrapper.unmount()
  })
})
