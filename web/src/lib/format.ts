// Shared date/time formatting helpers.
// Accepts the Go `time.Time` JSON shape ({ Time, Valid }) as well as raw
// ISO strings, so callers can pass API fields directly.

function unwrap(val: any): any {
  if (val && typeof val === 'object' && !Array.isArray(val)) {
    if (val.Valid === false) return null
    if (val.Time !== undefined) return val.Time
  }
  return val
}

export function parseDate(val: any): Date | null {
  if (!val) return null
  const v = unwrap(val)
  if (typeof v !== 'string') return null
  const d = new Date(v)
  return isNaN(d.getTime()) ? null : d
}

export function relativeTime(val: any): string {
  const d = parseDate(val)
  if (!d) return ''
  const diff = Date.now() - d.getTime()
  const sec = Math.floor(diff / 1000)
  if (sec < 60) return 'now'
  const min = Math.floor(sec / 60)
  if (min < 60) return `${min}m`
  const h = Math.floor(min / 60)
  if (h < 24) return `${h}h`
  const d2 = Math.floor(h / 24)
  if (d2 < 30) return `${d2}d`
  const m = Math.floor(d2 / 30)
  if (m < 12) return `${m}mo`
  return `${Math.floor(m / 12)}y`
}

// Same buckets as relativeTime, phrased as a past interval ("2h ago"). The item
// header reads as a sentence, where a bare "2h" next to an author name does not.
// The sub-minute bucket reads "just now" rather than "now ago". Left separate
// from relativeTime so the denser list rows keep their short form.
export function relativeTimeAgo(val: any): string {
  const rel = relativeTime(val)
  if (!rel) return ''
  return rel === 'now' ? 'just now' : `${rel} ago`
}

export function absoluteTime(val: any): string {
  const d = parseDate(val)
  if (!d) return ''
  return d.toLocaleString(undefined, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

// Reading time, from a word count measured server-side (see items.word_count).
//
// The row renders this in parentheses straight after the title, so it stays as
// short as the row's density allows: '3m', then '1h+' once the estimate passes
// the hour. Minutes beyond the hour are deliberately dropped: the row is narrow,
// and an hour-reading is already a category, not a measurement.
//
// Returns '' when the count is unknown (null/undefined) or zero — a row with
// nothing measured, or nothing to read, must show no label at all, never '0m'.
//
// 200 wpm is the common default. It is a constant here rather than a setting:
// the server stores the word count, so making the rate user-configurable later
// is a pure display change with no schema or backfill consequence.
export const WORDS_PER_MINUTE = 200

export function readingTime(wordCount?: number | null): string {
  if (!wordCount || wordCount <= 0) return ''
  const minutes = Math.max(1, Math.ceil(wordCount / WORDS_PER_MINUTE))
  if (minutes < 60) return `${minutes}m`
  return `${Math.floor(minutes / 60)}h+`
}

// Feed favicon URL; returns '' when none can be derived.
export function feedIcon(feed: { type: string; url: string }): string {
  if (feed.type === 'hn') return 'https://news.ycombinator.com/favicon.ico'
  if (feed.type === 'lobsters') return 'https://lobste.rs/favicon.ico'
  try {
    const domain = new URL(feed.url).hostname
    return `https://icons.duckduckgo.com/ip3/${domain}.ico`
  } catch {
    return ''
  }
}
