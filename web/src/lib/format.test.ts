import { describe, it, expect, vi, afterEach } from 'vitest'
import { parseDate, relativeTime, absoluteTime, feedIcon, readingTime, WORDS_PER_MINUTE } from './format'

afterEach(() => {
  vi.useRealTimers()
})

describe('parseDate', () => {
  it('parses ISO strings', () => {
    const d = parseDate('2026-01-15T10:00:00Z')
    expect(d).toBeInstanceOf(Date)
    expect(d!.getUTCFullYear()).toBe(2026)
  })

  it('unwraps Go time.Time object shape', () => {
    const d = parseDate({ Time: '2026-01-15T10:00:00Z', Valid: true })
    expect(d!.getUTCFullYear()).toBe(2026)
  })

  it('returns null for invalid/null', () => {
    expect(parseDate(null)).toBeNull()
    expect(parseDate(undefined)).toBeNull()
    expect(parseDate({ Valid: false })).toBeNull()
    expect(parseDate('not-a-date')).toBeNull()
  })
})

describe('relativeTime', () => {
  it('returns now for < 60s', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-15T10:00:00Z'))
    expect(relativeTime('2026-01-15T09:59:30Z')).toBe('now')
  })

  it('formats minutes/hours/days', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-01-15T10:00:00Z'))
    expect(relativeTime('2026-01-15T09:00:00Z')).toBe('1h')
    expect(relativeTime('2026-01-14T10:00:00Z')).toBe('1d')
    expect(relativeTime('2026-01-15T09:58:00Z')).toBe('2m')
  })

  it('returns empty for invalid', () => {
    expect(relativeTime(null)).toBe('')
  })
})

describe('absoluteTime', () => {
  it('formats full date', () => {
    const s = absoluteTime('2026-01-15T10:00:00Z')
    expect(s).toContain('2026')
    expect(s).toContain('Jan')
  })

  it('returns empty for invalid', () => {
    expect(absoluteTime('')).toBe('')
  })
})

describe('feedIcon', () => {
  it('maps hn and lobsters', () => {
    expect(feedIcon({ type: 'hn', url: 'x' })).toContain('ycombinator')
    expect(feedIcon({ type: 'lobsters', url: 'x' })).toContain('lobste.rs')
  })

  it('derives domain favicon', () => {
    expect(feedIcon({ type: 'rss', url: 'https://example.com/feed' })).toContain('example.com')
  })

  it('returns empty for bad url', () => {
    expect(feedIcon({ type: 'rss', url: 'not a url' })).toBe('')
  })
})

describe('readingTime', () => {
  // The label renders as `title (3m)`, so the empty cases matter as much as the
  // formatted ones: '' must mean "render nothing", never '0m' or '(NaN) (m)'.
  it('renders nothing for an unmeasured or empty body', () => {
    expect(readingTime(undefined)).toBe('')
    expect(readingTime(null)).toBe('')
    expect(readingTime(0)).toBe('')
    expect(readingTime(-5)).toBe('')
  })

  it('never rounds a short read down to zero minutes', () => {
    expect(readingTime(1)).toBe('1m')
    expect(readingTime(WORDS_PER_MINUTE)).toBe('1m')
    expect(readingTime(WORDS_PER_MINUTE + 1)).toBe('2m')
  })

  it('formats minutes up to an hour', () => {
    expect(readingTime(600)).toBe('3m')            // 3 minutes
    expect(readingTime(2000)).toBe('10m')
    expect(readingTime(WORDS_PER_MINUTE * 59)).toBe('59m')
    expect(readingTime(WORDS_PER_MINUTE * 60)).toBe('1h+')
  })

  it('collapses anything over an hour into a whole hours-plus label', () => {
    // The user's chosen format: no minutes past the hour, just a lower bound.
    expect(readingTime(WORDS_PER_MINUTE * 61)).toBe('1h+')
    expect(readingTime(WORDS_PER_MINUTE * 119)).toBe('1h+')
    expect(readingTime(WORDS_PER_MINUTE * 120)).toBe('2h+')
  })
})
