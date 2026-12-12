<script setup lang="ts">
import { computed } from 'vue'
import { useDigestStore } from '../stores/digest'
import FilterBar, { type FilterStatus } from './FilterBar.vue'
import Skeleton from './ui/Skeleton.vue'
import { Circle, CircleDot, LoaderCircle, CheckCircle2, ChevronsUp, ChevronsDown } from 'lucide-vue-next'
import { useInfiniteScroll } from '../composables/useInfiniteScroll'
import { absoluteTime, relativeTime, readingTime } from '../lib/format'
import type { DigestResult, DigestResultWithConfigName } from '../types/api'
import { scopeActionLabel, scopeEmptyLabel, markRelativeLabel } from '../lib/markAllRead'

const props = defineProps<{
  showingAll?: boolean
  // Stacked desktop layout: one-line rows (title then item count on the same
  // line) instead of the taller two-line block.
  compact?: boolean
}>()

const emit = defineEmits<{ (e: 'select', result: DigestResult): void; (e: 'markAllRead'): void }>()

const digestStore = useDigestStore()

// Infinite scroll: load more results as the list nears its bottom.
const { onScroll } = useInfiniteScroll({
  hasMore: () => !!digestStore.hasMore,
  loading: () => digestStore.loading,
  loadingMore: () => digestStore.loadingMore,
  loadMore: () => digestStore.fetchMoreResults(),
  threshold: 200,
})

// The status filter and sort order live in the digest store so the 'u'
// shortcut can reach them from HomeView; see resultFilter's comment in
// stores/digest.ts. Both are applied SERVER-side now: filtering or sorting only
// the loaded rows made "Oldest" the reverse of page one, and a match past page
// one was unreachable. Changing either re-queries page one.
const digestFilter = computed({
  get: () => digestStore.resultFilter,
  set: v => digestStore.setResultFilter(v),
})
const sortOrder = computed({
  get: () => digestStore.resultSort,
  set: v => digestStore.setResultSort(v),
})
const STATUS_OPTIONS: { value: FilterStatus; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'unread', label: 'Unread' },
  { value: 'read', label: 'Read' },
]

// Rendered in the order the server returned them. No client-side filter or
// sort: the query already applied both, and re-sorting here would only reorder
// the loaded page (undoing the server's work) and mis-handle the newest-first
// contract the store maintains.
const visibleResults = computed<DigestResultWithConfigName[]>(() => {
  return props.showingAll ? digestStore.allResults : digestStore.results
})

// The total the header pairs with the loaded count: the server's size for the
// CURRENT filtered set. Passing the loaded length as both numbers rendered
// "50/50" on a list the server knew held more, so the pair said nothing. Each
// list keeps its own total because their filters are independent.
//
// Guarded against being smaller than the loaded count: the two come from
// separate requests, so a page can arrive after a filter change the count has
// not caught up with, and a "120/50" would be nonsense.
const totalForView = computed(() => {
  const total = props.showingAll ? digestStore.allResultsTotal : digestStore.resultsTotal
  return Math.max(total, visibleResults.value.length)
})

function itemCount(result: DigestResult): number {
  return (result as any).item_count ?? 0
}

// Estimated reading time of the whole digest: the sum of its linked items'
// word counts, measured server-side (null while any item is unmeasured or when
// the digest links none). Same formatter as the item rows.
function digestReadingTime(result: DigestResult): string {
  return readingTime((result as any).read_words)
}

function resultTitle(result: DigestResult): string {
  const r = result as any
  if (r.title) return r.title
  return absoluteTime(result.created_at)
}

function isSelected(result: DigestResult): boolean {
  return result.id === digestStore.selectedResult?.id
}

const feedLabel = computed(() => {
  if (props.showingAll) return 'All Digests'
  return digestStore.activeConfig?.name ?? null
})

// Same rule as the item list and the sidebar: keep the control present while the
// list has rows and disable it once nothing is unread, so it never silently
// disappears.
const hasUnreadVisible = computed(() => visibleResults.value.some(r => r.status !== 'read'))
const showMarkAllRead = computed(() => visibleResults.value.length > 0)
const markAllReadDisabled = computed(() => !hasUnreadVisible.value)

// Hover actions: the two chevrons in the top right corner mark everything
// above or below a row as read. Identical to the item list — same icons, same
// corner, same labels, on every row whatever its status.
async function markAboveRead(result: DigestResult) {
  await digestStore.markReadAbove(result)
}

async function markBelowRead(result: DigestResult) {
  await digestStore.markReadBelow(result)
}

function onSelect(e: MouseEvent, result: DigestResult) {
  // Blur on mouse click so no focus outline lingers after selection moves.
  ;(e.currentTarget as HTMLElement).blur()
  if (result.status !== 'read') digestStore.updateResultStatus(result.id, 'read')
  digestStore.selectResult(result)
  emit('select', result)
}

</script>

<template>
  <div class="h-full overflow-y-auto overflow-x-hidden" @scroll="onScroll">
    <FilterBar
      :status-filter="digestFilter"
      :sort-value="sortOrder"
      :min-score="null"
      :score-supported="false"
      :loaded-count="visibleResults.length"
      :total-count="totalForView"
      :feed-name="feedLabel"
      :status-options="STATUS_OPTIONS"
      @update:status-filter="digestFilter = $event"
      @update:sort-value="sortOrder = $event"
    />
    <!-- Results load async; centered spinner while the list is empty. -->
    <div v-if="digestStore.loading && visibleResults.length === 0" class="flex justify-center py-10" data-loading-spinner>
      <LoaderCircle class="size-6 animate-spin text-muted-foreground" />
    </div>
    <div v-else>
      <div v-for="result in visibleResults" :key="result.id"
        role="button" tabindex="0"
        class="group w-full text-left border-b hover:bg-accent/10 transition-colors relative overflow-hidden cursor-pointer"
        :class="[
          compact ? 'h-7' : 'p-2',
          !compact && (showingAll ? 'min-h-[5.5rem]' : 'h-20'),
          { 'bg-accent/10': isSelected(result), 'text-foreground': result.status === 'unread', 'text-muted-foreground': result.status === 'read', 'opacity-50': digestStore.loadingMore },
        ]"
        @click="onSelect($event, result)"
        @keydown.enter.prevent="onSelect($event, result)"
        @keydown.space.prevent="onSelect($event, result)"
      >
        <!-- Stacked layout: one line — status, title, item count, time, and the
             same hover actions. The title and count are SIBLINGS so the count
             can only ever sit beside the title, never under it. The whole
             right-hand cluster (count + time) gives way to the two chevrons on
             hover, exactly like the item list. -->
        <div v-if="compact" class="flex items-center gap-1.5 h-full min-w-0 px-2 text-sm">
          <CircleDot v-if="result.status === 'unread'" class="size-3 shrink-0 text-accent" />
          <Circle v-else class="size-3 shrink-0 text-muted-foreground/40" />
          <!-- Title and reading time side by side; `truncate` on the TITLE only,
               so the label is never clipped — the title shortens instead. -->
          <span class="flex items-baseline gap-1 shrink-0 max-w-[55%] min-w-0">
            <span data-item-title class="font-semibold truncate min-w-0">{{ resultTitle(result) }}</span>
            <span
              v-if="digestReadingTime(result)"
              data-item-reading-time
              class="shrink-0 text-xs text-reading"
            >({{ digestReadingTime(result) }})</span>
          </span>
          <span class="flex-1 min-w-0" />
          <!-- Both hover states share one grid cell, so the slot is as wide as
               the wider of them and nothing resizes on hover. See ItemList.vue. -->
          <span class="shrink-0 relative grid items-center justify-items-end h-4">
            <span class="col-start-1 row-start-1 flex items-center gap-1.5 group-hover:invisible" data-item-meta>
              <span class="text-[10px] text-muted-foreground/70" data-item-count>{{ result.item_count }} items</span>
              <span class="leading-none text-[10px] text-muted-foreground/70" data-item-time :title="absoluteTime(result.created_at)">{{ relativeTime(result.created_at) }}</span>
            </span>
            <span class="col-start-1 row-start-1 hidden group-hover:flex items-center gap-0.5" data-mark-actions>
              <button
                class="text-muted-foreground/50 hover:text-accent p-0.5"
                :title="markRelativeLabel('above')"
                :aria-label="markRelativeLabel('above')"
                data-mark-above
                @click.stop="markAboveRead(result)"
              >
                <ChevronsUp class="size-3" />
              </button>
              <button
                class="text-muted-foreground/50 hover:text-accent p-0.5"
                :title="markRelativeLabel('below')"
                :aria-label="markRelativeLabel('below')"
                data-mark-below
                @click.stop="markBelowRead(result)"
              >
                <ChevronsDown class="size-3" />
              </button>
            </span>
          </span>
        </div>
        <template v-else>
        <div class="flex items-start gap-1 min-w-0">
          <CircleDot v-if="result.status === 'unread'" class="size-3 shrink-0 mt-0.5 text-accent" />
          <Circle v-else class="size-3 shrink-0 mt-0.5 text-muted-foreground/40" />
          <div class="flex-1 min-w-0">
            <p class="text-sm font-semibold flex items-baseline gap-1 min-w-0">
              <span class="truncate min-w-0">{{ resultTitle(result) }}</span>
              <span
                v-if="digestReadingTime(result)"
                data-item-reading-time
                class="shrink-0 text-xs text-reading"
              >({{ digestReadingTime(result) }})</span>
            </p>
            <p class="text-xs text-muted-foreground truncate" data-item-count>{{ result.item_count }} items</p>
          </div>
          <!-- Both hover states share one grid cell, so the slot is as wide as
               the wider of them and nothing resizes on hover. -->
          <span class="shrink-0 mt-1 relative grid items-center justify-items-end h-4">
            <span class="col-start-1 row-start-1 flex items-center gap-1.5 group-hover:invisible" data-item-meta>
              <span class="leading-none text-[10px] text-muted-foreground/70" data-item-time :title="absoluteTime(result.created_at)">{{ relativeTime(result.created_at) }}</span>
            </span>
            <span class="col-start-1 row-start-1 hidden group-hover:flex items-center gap-0.5" data-mark-actions>
              <button
                class="text-muted-foreground/50 hover:text-accent p-0.5"
                :title="markRelativeLabel('above')"
                :aria-label="markRelativeLabel('above')"
                data-mark-above
                @click.stop="markAboveRead(result)"
              >
                <ChevronsUp class="size-3.5" />
              </button>
              <button
                class="text-muted-foreground/50 hover:text-accent p-0.5"
                :title="markRelativeLabel('below')"
                :aria-label="markRelativeLabel('below')"
                data-mark-below
                @click.stop="markBelowRead(result)"
              >
                <ChevronsDown class="size-3.5" />
              </button>
            </span>
          </span>
        </div>
        <div v-if="showingAll && result.config_name" class="flex items-center justify-between mt-2">
          <span class="text-[10px] text-accent/70 truncate">{{ result.config_name }}</span>
        </div>
        </template>
      </div>
    </div>
    <!-- End-of-list mark-all-read button -->
    <div v-if="showMarkAllRead" class="px-4 py-6 flex items-center justify-center">
      <button
        class="inline-flex items-center gap-2 px-5 py-2.5 rounded-lg border border-accent/20 bg-accent/5 text-accent text-sm font-medium hover:bg-accent/10 active:bg-accent/20 transition-colors disabled:opacity-40 disabled:cursor-default disabled:hover:bg-accent/5"
        :disabled="markAllReadDisabled"
        :title="markAllReadDisabled ? scopeEmptyLabel({ kind: 'all-digests' }) : scopeActionLabel({ kind: 'all-digests' })"
        data-mark-all-read
        @click="emit('markAllRead')"
      >
        <CheckCircle2 class="size-4" />
        {{ scopeActionLabel({ kind: 'all-digests' }) }}
      </button>
    </div>
  </div>
</template>
