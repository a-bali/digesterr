package digest

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"digesterr/internal/feed"
	"digesterr/internal/metrics"
	"digesterr/internal/store"
)

// peakConcurrencyFetcher records the maximum number of fetches in flight at
// once. This is the non-timing way to prove the pass is concurrent: a serial
// implementation can never exceed 1 no matter how slow the machine is, so this
// assertion does not depend on wall-clock thresholds.
type peakConcurrencyFetcher struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	holdFor  time.Duration
}

func (f *peakConcurrencyFetcher) FetchComments(ctx context.Context, _ store.Item, _ int) ([]feed.Comment, error) {
	f.mu.Lock()
	f.inFlight++
	if f.inFlight > f.peak {
		f.peak = f.inFlight
	}
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(f.holdFor):
	}
	return []feed.Comment{{Author: "a", Text: "t", Points: 1, ValidPoints: true}}, nil
}

func (f *peakConcurrencyFetcher) CommentTargetURL() string { return "https://stub.example/api" }

func (f *peakConcurrencyFetcher) Peak() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}

// TestCommentPassIsConcurrent pins requirement 2 of the card — "don't let one
// section's stall eat the whole pass" — without relying on a wall-clock
// threshold: five items are fetched with a bound of five, so a concurrent pass
// must have all five in flight simultaneously. The pre-fix loop was strictly
// sequential and could never exceed a peak of 1.
func TestCommentPassIsConcurrent(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-concurrency")
	const n = 5
	highlights := make([]digestItem, 0, n)
	for i := 0; i < n; i++ {
		highlights = append(highlights, digestItem{
			Item:       createDigestItem(t, queries, hnFeed.ID, fmt.Sprintf("c-%d", i), int64(10+i)),
			Highlights: 1,
			Comments:   10,
		})
	}

	fetcher := &peakConcurrencyFetcher{holdFor: 100 * time.Millisecond}
	gen := &Generator{
		queries:            queries,
		commentFetchers:    map[string]feed.CommentFetcher{"hn": fetcher},
		commentConcurrency: n,
	}

	fetched, missing := gen.fetchCommentsForHighlights(ctx, highlights, slog.Default())
	_ = fetched
	_ = missing

	if got := fetcher.Peak(); got < n {
		t.Errorf("peak in-flight comment fetches = %d, want %d — the pass is not fully concurrent", got, n)
	}
}

// TestCommentPassRespectsConcurrencyBound is the safety half: concurrency must
// be bounded, not unbounded fan-out. A large highlight set must not open one
// upstream connection per item.
func TestCommentPassRespectsConcurrencyBound(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-bound")
	const n = 12
	highlights := make([]digestItem, 0, n)
	for i := 0; i < n; i++ {
		highlights = append(highlights, digestItem{
			Item:       createDigestItem(t, queries, hnFeed.ID, fmt.Sprintf("b-%d", i), int64(10+i)),
			Highlights: 1,
			Comments:   10,
		})
	}

	const bound = 3
	fetcher := &peakConcurrencyFetcher{holdFor: 40 * time.Millisecond}
	gen := &Generator{
		queries:            queries,
		commentFetchers:    map[string]feed.CommentFetcher{"hn": fetcher},
		commentConcurrency: bound,
	}

	gen.fetchCommentsForHighlights(ctx, highlights, slog.Default())

	if got := fetcher.Peak(); got > bound {
		t.Errorf("peak in-flight = %d, want at most %d — concurrency bound not enforced", got, bound)
	}
	if got := fetcher.Peak(); got < 2 {
		t.Errorf("peak in-flight = %d, want more than 1 — the bound is not being used", got)
	}
}

// TestCommentPassCountsSkippedSeparatelyFromFailed guards the distinction the
// digest-generated line depends on: a feed with no comment source must not be
// counted as "missing", or every digest containing a plain RSS feed would look
// like it lost comments.
func TestCommentPassCountsSkippedSeparatelyFromFailed(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-mixed")
	_, rssFeed := digestTestFeed(t, queries, "rss", "RSS-mixed")

	okItem := createDigestItem(t, queries, hnFeed.ID, "ok", 100)
	skipItem := createDigestItem(t, queries, rssFeed.ID, "skip", 300)

	// HN resolves comments; RSS has no comment endpoint at all.
	gen := &Generator{
		queries: queries,
		commentFetchers: map[string]feed.CommentFetcher{
			"hn":  &fakeCommentFetcher{},
			"rss": &feed.NoopEnricher{},
		},
		commentConcurrency: 4,
	}

	fetched, missing := gen.fetchCommentsForHighlights(ctx, []digestItem{
		{Item: okItem, Highlights: 1, Comments: 5},
		{Item: skipItem, Highlights: 1, Comments: 5},
	}, nil)

	if fetched != 1 {
		t.Errorf("fetched = %d, want 1", fetched)
	}
	if missing != 0 {
		t.Errorf("missing = %d, want 0 — the RSS highlight has no comment endpoint, it did not fail", missing)
	}
}

// TestCommentFetchMetricsRecordRetries pins that the metrics recorder sees one
// record per ATTEMPT. The production evidence that cracked result 81 was five
// 10 s, 0-byte records; dropping the retry attempt from the recorder would make
// that same evidence disappear for future incidents.
func TestCommentFetchMetricsRecordRetries(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-metrics")
	item := createDigestItem(t, queries, hnFeed.ID, "metric-story", 77)

	fetcher := &stallingCommentFetcher{
		clientTimeout: 50 * time.Millisecond,
		stallAttempts: -1,
	}

	var mu sync.Mutex
	var records []struct {
		status int
		reqs   int
	}
	gen := &Generator{
		queries:         queries,
		commentFetchers: map[string]feed.CommentFetcher{"hn": fetcher},
	}
	gen.recordFn = func(rec metrics.Record) {
		mu.Lock()
		records = append(records, struct {
			status int
			reqs   int
		}{status: rec.StatusCode, reqs: rec.Requests})
		mu.Unlock()
	}

	gen.fetchCommentsForHighlights(ctx, []digestItem{{Item: item, Highlights: 1, Comments: 5}}, slog.Default())

	mu.Lock()
	defer mu.Unlock()
	if len(records) != 2 {
		t.Fatalf("metric records = %d, want 2 (one per attempt, including the retry)", len(records))
	}
	for i, rec := range records {
		if rec.status == 200 {
			t.Errorf("record %d status = 200, want a failure status (the fetch timed out)", i)
		}
	}
}
