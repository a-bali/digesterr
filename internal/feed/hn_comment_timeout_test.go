package feed

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"digesterr/internal/metrics"
	"digesterr/internal/store"
)

// stallTransport is an http.RoundTripper whose requests hang until their own
// context is cancelled. It is the transport-level reproduction of the
// production stall: the connection is accepted and nothing comes back.
type stallTransport struct {
	calls int
}

func (s *stallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls++
	<-req.Context().Done()
	return nil, req.Context().Err()
}

// TestHNCommentFetchHasItsOwnTimeout pins requirement 4 of the card: the
// comment-tree client must not share the 10 s enrichment budget. A 217-334 KB
// comment tree on a slow link is a different budget from a few-KB Firebase
// item.json lookup, and pinning them together is part of why one slow link
// cost a whole section its comments.
func TestHNCommentFetchHasItsOwnTimeout(t *testing.T) {
	e := NewHNEnricher()
	if e.client == nil || e.commentClient == nil {
		t.Fatal("expected both an enrichment client and a comment client")
	}
	if e.client == e.commentClient {
		t.Fatal("comment fetches share the enrichment client: the two budgets cannot be tuned independently")
	}
	if e.commentClient.Timeout <= e.client.Timeout {
		t.Errorf("comment client timeout %v is not larger than enrichment timeout %v; a full comment tree needs the bigger budget",
			e.commentClient.Timeout, e.client.Timeout)
	}
	if e.client.Timeout != 10*time.Second {
		t.Errorf("enrichment timeout = %v, want the historical 10s", e.client.Timeout)
	}
}

// TestHNCommentFetchTimesOutOnCommentBudget proves the two budgets are actually
// applied, not merely stored: with a stalling transport the comment fetch must
// fail after the COMMENT budget while the enrichment client's longer/shorter
// setting stays irrelevant.
func TestHNCommentFetchTimesOutOnCommentBudget(t *testing.T) {
	e := NewHNEnricher()
	e.algoliaURL = "https://hn.algolia.com"
	e.firebaseURL = "https://hacker-news.firebaseio.com"

	stall := &stallTransport{}
	// Give the comment client a short budget and the enrichment client a long
	// one. If the comment fetch were using the enrichment client it would hang
	// for the long budget instead.
	e.client.Timeout = 30 * time.Second
	e.commentClient.Transport = stall
	e.commentClient.Timeout = 120 * time.Millisecond

	item := store.Item{CommentUrl: "https://news.ycombinator.com/item?id=12345"}

	start := time.Now()
	_, err := e.FetchComments(context.Background(), item, 10)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected a timeout error from a stalled comment transport")
	}
	if elapsed > 5*time.Second {
		t.Errorf("comment fetch took %v: it used a budget other than the 120ms comment budget", elapsed)
	}
	if stall.calls != 1 {
		t.Errorf("transport calls = %d, want 1", stall.calls)
	}
}

// TestHNCommentFetchStatusIsTyped pins that a non-200 comment response carries
// its real status. Without this, metrics flatten every failure to 500 and the
// digest's retry policy cannot tell a deterministic 404 from a transient 503.
func TestHNCommentFetchStatusIsTyped(t *testing.T) {
	e := NewHNEnricher()
	srv := newStaticServer(t, http.StatusNotFound, `{}`)
	e.algoliaURL = srv

	item := store.Item{CommentUrl: "https://news.ycombinator.com/item?id=999"}
	_, err := e.FetchComments(context.Background(), item, 5)
	if err == nil {
		t.Fatal("expected an error for a 404 response")
	}
	if got := metrics.StatusCodeOf(err); got != http.StatusNotFound {
		t.Errorf("StatusCodeOf(err) = %d, want %d (metrics and the retry policy both read this)", got, http.StatusNotFound)
	}
}

// TestHNCommentFetch5xxIsTyped is the transient counterpart.
func TestHNCommentFetch5xxIsTyped(t *testing.T) {
	e := NewHNEnricher()
	srv := newStaticServer(t, http.StatusServiceUnavailable, `{}`)
	e.algoliaURL = srv

	item := store.Item{CommentUrl: "https://news.ycombinator.com/item?id=1000"}
	_, err := e.FetchComments(context.Background(), item, 5)
	if err == nil {
		t.Fatal("expected an error for a 503 response")
	}
	if got := metrics.StatusCodeOf(err); got != http.StatusServiceUnavailable {
		t.Errorf("StatusCodeOf(err) = %d, want %d", got, http.StatusServiceUnavailable)
	}
}

// TestHNCommentFetchStillParsesTree is the regression guard: the timeout split
// and the typed status must not disturb the happy path the digest depends on.
func TestHNCommentFetchStillParsesTree(t *testing.T) {
	e := NewHNEnricher()
	body := map[string]any{
		"id": 4242,
		"children": []map[string]any{
			{"id": 1, "author": "alice", "text": "top", "children": []map[string]any{
				{"id": 2, "author": "bob", "text": "reply", "children": []map[string]any{}},
			}},
			{"id": 3, "author": "carol", "text": "other", "children": []map[string]any{}},
		},
	}
	raw, _ := json.Marshal(body)
	e.algoliaURL = newStaticServer(t, http.StatusOK, string(raw))

	item := store.Item{CommentUrl: "https://news.ycombinator.com/item?id=4242"}
	comments, err := e.FetchComments(context.Background(), item, 10)
	if err != nil {
		t.Fatalf("FetchComments failed: %v", err)
	}
	if len(comments) != 3 {
		t.Fatalf("comments = %d, want 3", len(comments))
	}
	// Ranked by descendant count: the comment with a reply leads.
	if comments[0].Author != "alice" {
		t.Errorf("first comment author = %q, want alice (most descendants)", comments[0].Author)
	}
}

// TestHNSetTransportCoversCommentClient pins that the metrics transport reaches
// the comment client too. Result 81's five timed-out algolia calls were only
// attributable because comment traffic shows up in GET /api/metrics.
func TestHNSetTransportCoversCommentClient(t *testing.T) {
	e := NewHNEnricher()
	tr := metrics.NewTransport(http.DefaultTransport)
	e.setTransport(tr)

	if e.client.Transport != tr {
		t.Error("enrichment client did not receive the metrics transport")
	}
	if e.commentClient.Transport != tr {
		t.Error("comment client did not receive the metrics transport: digest comment traffic would be invisible in /api/metrics")
	}
}

// newStaticServer returns a URL serving the given status/body for every path.
func newStaticServer(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
