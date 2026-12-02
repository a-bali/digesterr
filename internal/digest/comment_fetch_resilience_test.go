package digest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"digesterr/internal/feed"
	"digesterr/internal/metrics"
	"digesterr/internal/store"
	"digesterr/internal/testutil"
)

// stallingCommentFetcher models the production failure shape: a provider that
// accepts the connection and then sends nothing until the CLIENT's own timeout
// fires. A stub that just returns an error cannot reproduce that, and the
// distinction matters — the client timeout is what produced result 81's five
// 10 s, 0-byte algolia records.
type stallingCommentFetcher struct {
	mu sync.Mutex
	// attempts counts calls, so a test can prove a retry happened.
	attempts int
	// stallAttempts is how many LEADING attempts hang until the client timeout
	// fires. -1 means every attempt hangs (the production shape).
	stallAttempts int
	// clientTimeout is the per-attempt budget; a hanging attempt waits this long
	// and then reports a deadline error, exactly as http.Client.Timeout does.
	clientTimeout time.Duration
	// comments is what a non-hanging attempt returns.
	comments []feed.Comment
}

func (f *stallingCommentFetcher) FetchComments(ctx context.Context, _ store.Item, _ int) ([]feed.Comment, error) {
	f.mu.Lock()
	f.attempts++
	n := f.attempts
	f.mu.Unlock()

	if f.stallAttempts < 0 || n <= f.stallAttempts {
		timer := time.NewTimer(f.clientTimeout)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		return nil, fmt.Errorf("fetching Algolia item: %w", context.DeadlineExceeded)
	}
	return f.comments, nil
}

func (f *stallingCommentFetcher) CommentTargetURL() string { return "https://stub.example/api" }

func (f *stallingCommentFetcher) Attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts
}

// errorCommentFetcher always fails with a fixed error and counts calls.
type errorCommentFetcher struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (f *errorCommentFetcher) FetchComments(_ context.Context, _ store.Item, _ int) ([]feed.Comment, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return nil, f.err
}

func (f *errorCommentFetcher) CommentTargetURL() string { return "https://stub.example/api" }

func (f *errorCommentFetcher) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// blockingCommentFetcher blocks until the caller's context ends, like a
// provider that accepts the TCP connection and then sends nothing.
type blockingCommentFetcher struct {
	calls atomic.Int64
}

func (f *blockingCommentFetcher) FetchComments(ctx context.Context, _ store.Item, _ int) ([]feed.Comment, error) {
	f.calls.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *blockingCommentFetcher) CommentTargetURL() string { return "https://blocked.example/api" }

// digestTestFeed creates a feed of the given type and returns its owner.
func digestTestFeed(t *testing.T, queries *store.Queries, feedType, name string) (store.User, store.Feed) {
	t.Helper()
	ctx := context.Background()
	user, err := queries.CreateUser(ctx, store.CreateUserParams{
		Email:        name + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "@example.com",
		PasswordHash: "hash",
		ApiKey:       "",
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	f, err := queries.CreateFeed(ctx, store.CreateFeedParams{
		UserID:   user.ID,
		Category: "Tech",
		Type:     feedType,
		Name:     name,
		Url:      "https://example.com/" + name,
		Config:   "{}",
		Status:   "active",
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}
	return user, f
}

func createDigestItem(t *testing.T, queries *store.Queries, feedID int64, title string, points int64) store.Item {
	t.Helper()
	item, err := queries.CreateItem(context.Background(), store.CreateItemParams{
		FeedID:        feedID,
		Hash:          "hash-" + title,
		Title:         title,
		Url:           "https://example.com/item/" + title,
		CommentUrl:    "https://news.ycombinator.com/item?id=" + strconv.FormatInt(points, 10),
		Content:       "body for " + title,
		Points:        points,
		CommentsCount: 12,
		Status:        "unread",
	})
	if err != nil {
		t.Fatalf("create item %q: %v", title, err)
	}
	return item
}

// numberedReply builds an LLM reply with one entry per article, keyed by the
// article number so alignment is unambiguous.
func numberedReply(n int) string {
	parts := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		parts = append(parts, fmt.Sprintf(`{"article":%d,"title":"t%d","summary":"s%d"}`, i, i, i))
	}
	return `{"title":"T","summary":"overall","highlights":[` + strings.Join(parts, ",") + `]}`
}

// newDigestGenerator builds a Generator whose feed providers are all stubs, so a
// test exercises the digest's own logic and never the network.
func newDigestGenerator(t *testing.T, db *sql.DB, queries *store.Queries, llm llmChatter) *Generator {
	t.Helper()
	gen := NewGenerator(db, queries, llm, feed.NewPoller(queries))
	// The real enrichers reach upstream (HN BulkEnrich hits algolia). Enrichment
	// is not what these tests are about, so make it a no-op for every type.
	noop := &feed.NoopEnricher{}
	gen.enrichers = map[string]feed.Enricher{
		"hn":       noop,
		"lobsters": noop,
		"reddit":   noop,
		"rss":      noop,
		"atom":     noop,
		"twitter":  noop,
	}
	return gen
}

// TestFetchCommentsStalledProviderStillYieldsDigest is the acceptance test for
// production result 81: a comment provider that accepts the connection and then
// stalls past the client timeout must not blank the digest.
//
// It asserts all four things the card asks for:
//
//	(a) the digest is still produced,
//	(b) a Warn line carries the item id,
//	(c) a retry is attempted,
//	(d) the pass does not take N × timeout serially.
func TestFetchCommentsStalledProviderStillYieldsDigest(t *testing.T) {
	db, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	user, hnFeed := digestTestFeed(t, queries, "hn", "HN")
	const itemCount = 5
	items := make([]store.Item, 0, itemCount)
	for i := 1; i <= itemCount; i++ {
		items = append(items, createDigestItem(t, queries, hnFeed.ID, fmt.Sprintf("story-%d", i), int64(100*i)))
	}

	// A 100 ms client budget against a provider that never answers, on every
	// attempt. Serially this is 5 × (2×100ms + 500ms backoff) = 3.5 s of dead
	// time; concurrent it is about one item's worth.
	const budget = 100 * time.Millisecond
	fetcher := &stallingCommentFetcher{
		clientTimeout: budget,
		stallAttempts: -1, // every attempt hangs, like the production stall
	}

	gen := newDigestGenerator(t, db, queries, fakeLLM{resp: numberedReply(itemCount)})
	gen.commentFetchers = map[string]feed.CommentFetcher{"hn": fetcher}
	gen.commentConcurrency = itemCount

	cfg, err := queries.CreateDigestConfig(ctx, store.CreateDigestConfigParams{
		UserID:   user.ID,
		Name:     "Stall Digest",
		Schedule: "0 5 * * *",
		Config:   `{"feeds":[{"id":` + strconv.FormatInt(hnFeed.ID, 10) + `,"highlights":5,"comments":10}]}`,
	})
	if err != nil {
		t.Fatalf("create digest config: %v", err)
	}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)

	start := time.Now()
	result, err := gen.Generate(ctx, cfg)
	elapsed := time.Since(start)
	// (a) a stalled provider must not fail the digest.
	if err != nil {
		t.Fatalf("Generate failed: %v (a stalled comment provider must not fail the digest)", err)
	}
	if result == nil || result.ID == 0 {
		t.Fatal("expected a persisted digest result")
	}

	// (d) Serial cost is itemCount × (2 × budget + backoff) = 3.5 s. With
	// concurrency == itemCount the pass should cost roughly one item's worth.
	serialFloor := time.Duration(itemCount) * (2*budget + commentRetryBackoff)
	if elapsed >= serialFloor {
		t.Errorf("comment pass took %v, which is at least the serial cost %v — the fetches were not concurrent", elapsed, serialFloor)
	}

	// (c) every item attempted twice: one try plus one retry on a timeout.
	if got := fetcher.Attempts(); got != 2*itemCount {
		t.Errorf("fetch attempts = %d, want %d (a retry per item on a transient timeout)", got, 2*itemCount)
	}

	// (b) a Warn per failed highlight, at info level, naming the item id.
	warns := capture.Warns()
	if len(warns) == 0 {
		t.Fatal("no Warn records emitted: a digest that shipped without comments must be visible at LOGGING_LEVEL=info")
	}
	seen := make(map[string]bool)
	for _, w := range warns {
		if id := testutil.AttrMap(w)["item_id"]; id != "" {
			seen[id] = true
		}
	}
	for _, it := range items {
		id := strconv.FormatInt(it.ID, 10)
		if !seen[id] {
			t.Errorf("no Warn line carried item_id=%s; the missing-comments failure is invisible for that highlight", id)
		}
	}

	// The run's summary line must state how many highlights lost their comments.
	genRec, ok := capture.Find("digest generated")
	if !ok {
		t.Fatal("missing 'digest generated' record")
	}
	genAttrs := testutil.AttrMap(genRec)
	if genAttrs["comments_missing"] != strconv.Itoa(itemCount) {
		t.Errorf("digest generated comments_missing = %q, want %d", genAttrs["comments_missing"], itemCount)
	}
	if genAttrs["comments_fetched"] != "0" {
		t.Errorf("digest generated comments_fetched = %q, want 0", genAttrs["comments_fetched"])
	}

	// And the digest content itself shows the highlights with no comments,
	// which is the symptom the user noticed.
	var content digestResultContent
	if err := json.Unmarshal([]byte(result.Content), &content); err != nil {
		t.Fatalf("unmarshal digest content: %v", err)
	}
	if len(content.Highlights) != itemCount {
		t.Fatalf("highlights = %d, want %d", len(content.Highlights), itemCount)
	}
	for _, h := range content.Highlights {
		if len(h.TopComments) != 0 {
			t.Errorf("highlight %d unexpectedly has comments: the fetcher never succeeded", h.ItemID)
		}
	}
	testutil.AssertAllCategorized(t, capture)
}

// TestFetchCommentsRetryRecoversAfterOneStall proves the retry is not just
// attempted but useful: a provider that stalls once and then answers must end
// up with its comments in the digest, not blank.
func TestFetchCommentsRetryRecoversAfterOneStall(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-retry")
	item := createDigestItem(t, queries, hnFeed.ID, "recovering-story", 42)

	fetcher := &stallingCommentFetcher{
		clientTimeout: 100 * time.Millisecond,
		stallAttempts: 1, // the first attempt times out, the second answers
		comments:      []feed.Comment{{Author: "alice", Text: "insight", Points: 9, ValidPoints: true}},
	}
	gen := &Generator{queries: queries, commentFetchers: map[string]feed.CommentFetcher{"hn": fetcher}}
	highlights := []digestItem{{Item: item, Highlights: 1, Comments: 10}}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	fetched, missing := gen.fetchCommentsForHighlights(ctx, highlights, slog.Default())

	if fetched != 1 || missing != 0 {
		t.Fatalf("fetched=%d missing=%d, want 1 and 0 — the retry should have recovered the comments", fetched, missing)
	}
	if len(highlights[0].FetchedComments) != 1 {
		t.Fatalf("FetchedComments = %d, want 1", len(highlights[0].FetchedComments))
	}
	if got := fetcher.Attempts(); got != 2 {
		t.Errorf("attempts = %d, want 2 (one retry)", got)
	}
	if _, ok := capture.Find("failed to fetch comments for highlight"); ok {
		t.Error("emitted a failure Warn even though the retry succeeded")
	}
}

// TestCommentFailureDoesNotBlankAnotherFeedsComments is the second acceptance
// test: a failure in one section must not cost a different section its
// comments. Production got this right (Lobsters kept its comments while HN lost
// all five) and a shared failure path would silently break it.
func TestCommentFailureDoesNotBlankAnotherFeedsComments(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-broken")
	_, lobstersFeed := digestTestFeed(t, queries, "lobsters", "Lobsters-healthy")

	hnItem := createDigestItem(t, queries, hnFeed.ID, "hn-story", 500)
	lobstersItem := createDigestItem(t, queries, lobstersFeed.ID, "lobsters-story", 400)

	gen := &Generator{
		queries: queries,
		commentFetchers: map[string]feed.CommentFetcher{
			"hn":       &errorCommentFetcher{err: metrics.StatusErrorf(http.StatusInternalServerError, "algolia 500")},
			"lobsters": &fakeCommentFetcher{},
		},
		commentConcurrency: 4,
	}

	highlights := []digestItem{
		{Item: hnItem, Highlights: 1, Comments: 10},
		{Item: lobstersItem, Highlights: 1, Comments: 10},
	}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	fetched, missing := gen.fetchCommentsForHighlights(ctx, highlights, slog.Default())

	if fetched != 1 {
		t.Errorf("fetched = %d, want 1 (the healthy feed's highlight)", fetched)
	}
	if missing != 1 {
		t.Errorf("missing = %d, want 1 (only the broken feed's highlight)", missing)
	}
	if len(highlights[0].FetchedComments) != 0 {
		t.Errorf("broken feed's highlight unexpectedly has %d comments", len(highlights[0].FetchedComments))
	}
	if len(highlights[1].FetchedComments) == 0 {
		t.Fatal("healthy feed's comments were blanked by another feed's failure")
	}

	// Exactly one Warn, naming the broken item — not the healthy one.
	warns := capture.Warns()
	if len(warns) != 1 {
		t.Fatalf("Warn count = %d, want 1 (one failed highlight)", len(warns))
	}
	attrs := testutil.AttrMap(warns[0])
	if attrs["item_id"] != strconv.FormatInt(hnItem.ID, 10) {
		t.Errorf("Warn item_id = %q, want the broken HN item %d", attrs["item_id"], hnItem.ID)
	}
	if attrs["feed_name"] != "HN-broken" {
		t.Errorf("Warn feed_name = %q, want HN-broken", attrs["feed_name"])
	}
}

// TestCommentFetchNoRetryOn4xx pins the other half of the retry policy: a 4xx
// is a deterministic answer about the request, so retrying it only holds the
// pass open for the same outcome.
func TestCommentFetchNoRetryOn4xx(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-404")
	item := createDigestItem(t, queries, hnFeed.ID, "gone-story", 10)

	fetcher := &errorCommentFetcher{err: metrics.StatusErrorf(http.StatusNotFound, "algolia 404")}
	gen := &Generator{queries: queries, commentFetchers: map[string]feed.CommentFetcher{"hn": fetcher}}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	fetched, missing := gen.fetchCommentsForHighlights(ctx,
		[]digestItem{{Item: item, Highlights: 1, Comments: 10}}, slog.Default())

	if fetched != 0 || missing != 1 {
		t.Fatalf("fetched=%d missing=%d, want 0 and 1", fetched, missing)
	}
	if got := fetcher.Calls(); got != 1 {
		t.Errorf("calls = %d, want 1 — a 4xx must not be retried", got)
	}
	if _, ok := capture.Find("failed to fetch comments for highlight"); !ok {
		t.Error("a 4xx failure still needs its Warn line")
	}
}

// TestCommentFetchTransientClassification keeps the retry policy honest at the
// unit level: only failures that can plausibly change on a second try count.
func TestCommentFetchTransientClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"transport error", errors.New("dial tcp: connection reset by peer"), true},
		{"context deadline", context.DeadlineExceeded, true},
		{"context canceled", context.Canceled, true},
		{"500", metrics.StatusErrorf(500, "boom"), true},
		{"502", metrics.StatusErrorf(502, "bad gateway"), true},
		{"503", metrics.StatusErrorf(503, "unavailable"), true},
		{"429", metrics.StatusErrorf(429, "slow down"), true},
		{"408", metrics.StatusErrorf(408, "timeout"), true},
		{"400", metrics.StatusErrorf(400, "bad request"), false},
		{"404", metrics.StatusErrorf(404, "not found"), false},
		{"403", metrics.StatusErrorf(403, "forbidden"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := commentErrorIsTransient(tc.err); got != tc.want {
				t.Errorf("commentErrorIsTransient(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestCommentPassDeadlineCapsThePass proves the whole-pass deadline bounds the
// damage even when every attempt hangs: the pass returns within its budget
// instead of waiting out N × attempts × timeout.
func TestCommentPassDeadlineCapsThePass(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, hnFeed := digestTestFeed(t, queries, "hn", "HN-slow")
	const n = 6
	highlights := make([]digestItem, 0, n)
	for i := 0; i < n; i++ {
		highlights = append(highlights, digestItem{
			Item:       createDigestItem(t, queries, hnFeed.ID, fmt.Sprintf("slow-%d", i), int64(10+i)),
			Highlights: 1,
			Comments:   10,
		})
	}

	gen := &Generator{
		queries:            queries,
		commentFetchers:    map[string]feed.CommentFetcher{"hn": &blockingCommentFetcher{}},
		commentConcurrency: 2,
		commentPassTimeout: 300 * time.Millisecond,
	}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	start := time.Now()
	fetched, missing := gen.fetchCommentsForHighlights(ctx, highlights, slog.Default())
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Errorf("pass took %v against a 300ms budget — the pass deadline is not enforced", elapsed)
	}
	if fetched != 0 {
		t.Errorf("fetched = %d, want 0", fetched)
	}
	if missing == 0 {
		t.Error("missing = 0: highlights that never got comments must be counted missing")
	}
	if len(capture.Warns()) == 0 {
		t.Error("no Warn line for a pass that hit its deadline")
	}
	// Every highlight the deadline never reached must still be NAMED. A lost
	// highlight with no per-item trace is exactly the blind spot this change
	// exists to close.
	named := make(map[string]bool)
	for _, w := range capture.Warns() {
		if id := testutil.AttrMap(w)["item_id"]; id != "" {
			named[id] = true
		}
	}
	for _, h := range highlights {
		id := strconv.FormatInt(h.ID, 10)
		if !named[id] {
			t.Errorf("no Warn named item_id=%s after the pass deadline: its lost comments left no trace", id)
		}
	}
}

// TestDigestCommentsSkippedForNoCommentFeedType pins that an RSS/Atom highlight
// is not counted as a failed comment fetch: those feeds have no comment
// endpoint, and counting them would make every digest with a plain feed look
// broken.
func TestDigestCommentsSkippedForNoCommentFeedType(t *testing.T) {
	_, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	_, rssFeed := digestTestFeed(t, queries, "rss", "Plain RSS")
	item := createDigestItem(t, queries, rssFeed.ID, "rss-story", 0)

	gen := &Generator{
		queries:         queries,
		commentFetchers: map[string]feed.CommentFetcher{"rss": &feed.NoopEnricher{}},
	}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	fetched, missing := gen.fetchCommentsForHighlights(ctx,
		[]digestItem{{Item: item, Highlights: 1, Comments: 5}}, slog.Default())

	if fetched != 0 || missing != 0 {
		t.Fatalf("fetched=%d missing=%d, want 0 and 0 (RSS has no comment endpoint)", fetched, missing)
	}
	if len(capture.Warns()) != 0 {
		t.Error("warned about a feed type that simply has no comments")
	}
}

// TestDigestGeneratedLineCarriesCommentCounts is the greppability contract: the
// run's summary line must say how many highlights kept their comments, so a
// digest that shipped without them is visible without per-item log archaeology.
func TestDigestGeneratedLineCarriesCommentCounts(t *testing.T) {
	db, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	user, hnFeed := digestTestFeed(t, queries, "hn", "HN-counts")
	createDigestItem(t, queries, hnFeed.ID, "count-story", 100)

	gen := newDigestGenerator(t, db, queries, fakeLLM{resp: numberedReply(1)})
	gen.commentFetchers = map[string]feed.CommentFetcher{"hn": &fakeCommentFetcher{}}

	cfg, err := queries.CreateDigestConfig(ctx, store.CreateDigestConfigParams{
		UserID:   user.ID,
		Name:     "Counts Digest",
		Schedule: "0 5 * * *",
		Config:   `{"feeds":[{"id":` + strconv.FormatInt(hnFeed.ID, 10) + `,"highlights":1,"comments":5}]}`,
	})
	if err != nil {
		t.Fatalf("create digest config: %v", err)
	}

	capture := testutil.CaptureSlog(t, slog.LevelInfo)
	if _, err := gen.Generate(ctx, cfg); err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	rec, ok := capture.Find("digest generated")
	if !ok {
		t.Fatal("missing 'digest generated' record")
	}
	attrs := testutil.AttrMap(rec)
	if attrs["comments_fetched"] != "1" {
		t.Errorf("comments_fetched = %q, want 1", attrs["comments_fetched"])
	}
	if attrs["comments_missing"] != "0" {
		t.Errorf("comments_missing = %q, want 0", attrs["comments_missing"])
	}
}

// TestDigestContentStillCarriesCommentsAfterFix guards the schema the card says
// not to change: a successful fetch must still land in the persisted
// top_comments array, ordered by points.
func TestDigestContentStillCarriesCommentsAfterFix(t *testing.T) {
	db, queries, cleanup := setupDigestTest(t)
	defer cleanup()
	ctx := context.Background()

	user, hnFeed := digestTestFeed(t, queries, "hn", "HN-schema")
	createDigestItem(t, queries, hnFeed.ID, "schema-story", 100)

	gen := newDigestGenerator(t, db, queries, fakeLLM{resp: numberedReply(1)})
	gen.commentFetchers = map[string]feed.CommentFetcher{"hn": &fakeCommentFetcher{}}

	cfg, err := queries.CreateDigestConfig(ctx, store.CreateDigestConfigParams{
		UserID:   user.ID,
		Name:     "Schema Digest",
		Schedule: "0 5 * * *",
		Config:   `{"feeds":[{"id":` + strconv.FormatInt(hnFeed.ID, 10) + `,"highlights":1,"comments":5}]}`,
	})
	if err != nil {
		t.Fatalf("create digest config: %v", err)
	}

	result, err := gen.Generate(ctx, cfg)
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}

	var content struct {
		Highlights []struct {
			TopComments []struct {
				Author string `json:"author"`
				Text   string `json:"text"`
			} `json:"top_comments"`
		} `json:"highlights"`
	}
	if err := json.Unmarshal([]byte(result.Content), &content); err != nil {
		t.Fatalf("unmarshal digest content: %v", err)
	}
	if len(content.Highlights) != 1 {
		t.Fatalf("highlights = %d, want 1", len(content.Highlights))
	}
	if got := len(content.Highlights[0].TopComments); got != 2 {
		t.Fatalf("top_comments = %d, want 2", got)
	}
	if content.Highlights[0].TopComments[0].Author != "alice" {
		t.Errorf("first comment author = %q, want alice (order by points)", content.Highlights[0].TopComments[0].Author)
	}
}
