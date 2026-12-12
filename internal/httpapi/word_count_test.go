package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"digesterr/internal/feed"
	"digesterr/internal/store"
)

// The reading time the middle pane shows comes from the row's word_count, so
// EVERY list shape has to carry it: the four feed sorts, the multi-feed view,
// the saved view and the detail response each select their own column set, and
// one omitted projection is a missing label on exactly one view.
func TestItemListsCarryWordCount(t *testing.T) {
	server, queries := setupTestServer(t)
	user := createTestUser(t, queries, "wordcount@example.com", "password123")
	token := getTestToken(t, server.auth, &user)

	feedRow, err := queries.CreateFeed(t.Context(), store.CreateFeedParams{
		UserID: user.ID, Type: "rss", Name: "Count Feed", Url: "https://example.com/count",
		Config: "{}", Status: "active",
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}

	// A body with exactly five visible words, and the extract_content / status
	// pair that makes VisibleWords the authority: the extraction is complete, so
	// the EXTRACTED body is the one a reader sees and the one the count must
	// describe (eleven words below).
	body := "<p>one two three four five</p>"
	extracted := "<p>the extracted body is what the reader actually sees here</p>"
	// eleven words in the extracted body; the assertion is on the EXTRACTED
	// count so a regression that measures the feed body instead fails loudly.
	wantWords := feed.VisibleWords(body, extracted, "done")
	if wantWords != 10 || feed.WordsInBody(extracted) != 10 {
		t.Fatalf("fixture precondition: VisibleWords = %d, want 10", wantWords)
	}

	created, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-count", Title: "Counted item", Url: "https://example.com/count/1",
		Content: body, Status: "unread",
		WordCount: wordCountPtrTest(feed.VisibleWords(body, "", "")),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, err := queries.UpdateItemExtraction(t.Context(), store.UpdateItemExtractionParams{
		ID:             created.ID,
		ExtractContent: extracted,
		ExtractStatus:  "done",
		ExtractRetries: 0,
		WordCount:      wordCountPtrTest(wantWords),
	}); err != nil {
		t.Fatalf("set extraction: %v", err)
	}
	if _, err := queries.SetItemSaved(t.Context(), store.SetItemSavedParams{
		ID: created.ID, Saved: 1, MarkRead: 0,
	}); err != nil {
		t.Fatalf("save item: %v", err)
	}

	type row struct {
		ID        int64  `json:"id"`
		WordCount *int64 `json:"word_count"`
	}

	check := func(name, path string, unwrap func([]byte) []row) {
		t.Helper()
		rec := doAuthed(t, server, token, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, body %s", name, rec.Code, rec.Body.String())
		}
		rows := unwrap(rec.Body.Bytes())
		if len(rows) == 0 {
			t.Fatalf("%s: no rows in response: %s", name, rec.Body.String())
		}
		var found bool
		for _, r := range rows {
			if r.ID != created.ID {
				continue
			}
			found = true
			if r.WordCount == nil || *r.WordCount != int64(wantWords) {
				t.Errorf("%s: word_count = %v, want %d", name, r.WordCount, wantWords)
			}
		}
		if !found {
			t.Errorf("%s: item %d missing from the response", name, created.ID)
		}
	}

	list := func(b []byte) []row {
		var body struct {
			Items []row `json:"items"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatalf("decode list: %v", err)
		}
		return body.Items
	}

	feedBase := "/api/feeds/" + itoa(feedRow.ID) + "/items?limit=10"
	check("feed date_desc", feedBase, list)
	check("feed date_asc", feedBase+"&sort=date_asc", list)
	check("feed score_desc", feedBase+"&sort=score_desc", list)
	check("feed score_asc", feedBase+"&sort=score_asc", list)
	check("multi-feed", "/api/items/multi?feed_ids="+itoa(feedRow.ID)+"&limit=10", list)
	check("saved", "/api/saved?limit=10", list)

	// Detail response: store.Item carries the column directly.
	rec := doAuthed(t, server, token, http.MethodGet, "/api/items/"+itoa(created.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: status %d, body %s", rec.Code, rec.Body.String())
	}
	var detail row
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.WordCount == nil || *detail.WordCount != int64(wantWords) {
		t.Errorf("detail: word_count = %v, want %d", detail.WordCount, wantWords)
	}
}

// An unmeasured row must report NULL, not 0. The two states drive different UI
// (no label vs. "nothing to read"), and collapsing them would label a legacy row
// as a zero-word item.
func TestItemListReportsUnmeasuredWordCountAsNull(t *testing.T) {
	server, queries := setupTestServer(t)
	user := createTestUser(t, queries, "nullcount@example.com", "password123")
	token := getTestToken(t, server.auth, &user)

	feedRow, err := queries.CreateFeed(t.Context(), store.CreateFeedParams{
		UserID: user.ID, Type: "rss", Name: "Null Feed", Url: "https://example.com/null",
		Config: "{}", Status: "active",
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}
	if _, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-null", Title: "Unmeasured", Content: "<p>three words here</p>",
	}); err != nil {
		t.Fatalf("create item: %v", err)
	}

	rec := doAuthed(t, server, token, http.MethodGet, "/api/feeds/"+itoa(feedRow.ID)+"/items?limit=10")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Items []struct {
			WordCount *int64 `json:"word_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(body.Items))
	}
	if body.Items[0].WordCount != nil {
		t.Errorf("word_count = %d on an unmeasured row, want null", *body.Items[0].WordCount)
	}
}

// Deleting the extraction switches the reader's body back to the feed's own
// content, so the count has to be re-measured from that body — otherwise the
// label keeps describing the deleted extraction.
func TestDeletingExtractionRemeasuresWordCount(t *testing.T) {
	server, queries := setupTestServer(t)
	user := createTestUser(t, queries, "deletecount@example.com", "password123")
	token := getTestToken(t, server.auth, &user)

	feedRow, err := queries.CreateFeed(t.Context(), store.CreateFeedParams{
		UserID: user.ID, Type: "rss", Name: "Delete Feed", Url: "https://example.com/delete",
		Config: "{}", Status: "active", ExtractContent: 1,
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}
	body := "<p>original body has five words</p>"
	extracted := "<p>the longer extracted text the reader was shown before the delete</p>"
	item, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-del", Title: "Deletable", Url: "https://example.com/delete/1",
		Content: body, WordCount: wordCountPtrTest(5),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, err := queries.UpdateItemExtraction(t.Context(), store.UpdateItemExtractionParams{
		ID:             item.ID,
		ExtractContent: extracted,
		ExtractStatus:  "done",
		WordCount:      wordCountPtrTest(feed.VisibleWords(body, extracted, "done")),
	}); err != nil {
		t.Fatalf("set extraction: %v", err)
	}

	rec := doAuthed(t, server, token, http.MethodDelete, "/api/items/"+itoa(item.ID)+"/extract")
	if rec.Code != http.StatusOK {
		t.Fatalf("delete extraction: status %d, body %s", rec.Code, rec.Body.String())
	}
	stored, err := queries.GetItem(t.Context(), item.ID)
	if err != nil {
		t.Fatalf("re-read item: %v", err)
	}
	if stored.WordCount == nil || *stored.WordCount != 5 {
		t.Errorf("word_count = %v after deleting the extraction, want 5 (the feed body)", stored.WordCount)
	}
}

// Re-requesting an extraction sets the status to 'pending' before the background
// fetch runs, and 'pending' is not 'done' — so the reader's body falls back to
// the feed content and the count must be re-measured from it in that same write.
//
// The failure this pins is silent and self-inflicted: leaving word_count out of
// the pending write stores NULL, which the row renders as no label, which the
// digest list reads as "some linked item is unmeasured" and therefore reports no
// estimate at all — and which requeues the row for the backfill pass, so the
// poller redoes work for every re-extraction the user requests.
func TestReextractingKeepsWordCountMeasured(t *testing.T) {
	server, queries := setupTestServer(t)
	user := createTestUser(t, queries, "reextractcount@example.com", "password123")
	token := getTestToken(t, server.auth, &user)

	feedRow, err := queries.CreateFeed(t.Context(), store.CreateFeedParams{
		UserID: user.ID, Type: "rss", Name: "Re-extract Feed", Url: "https://example.com/reextract",
		Config: "{}", Status: "active", ExtractContent: 1,
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}
	body := "<p>the feed body has six visible words</p>"
	extracted := "<p>the extracted body is quite a bit longer than the feed one</p>"
	wantFeedWords := feed.VisibleWords(body, "", "")
	item, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-reextract", Title: "Re-extractable",
		Url: "https://example.com/reextract/1", Content: body,
		WordCount: wordCountPtrTest(wantFeedWords),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, err := queries.UpdateItemExtraction(t.Context(), store.UpdateItemExtractionParams{
		ID:             item.ID,
		ExtractContent: extracted,
		ExtractStatus:  "done",
		WordCount:      wordCountPtrTest(feed.VisibleWords(body, extracted, "done")),
	}); err != nil {
		t.Fatalf("set extraction: %v", err)
	}

	rec := doAuthed(t, server, token, http.MethodPost, "/api/items/"+itoa(item.ID)+"/extract")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("re-extract: status %d, body %s", rec.Code, rec.Body.String())
	}
	// Read the row directly rather than the response: the handler answers 202
	// and extracts in the background, and the assertion is on what the pending
	// write stored, not on whatever the fetch eventually produces.
	stored, err := queries.GetItem(t.Context(), item.ID)
	if err != nil {
		t.Fatalf("re-read item: %v", err)
	}
	if stored.WordCount == nil {
		t.Fatalf("word_count = NULL while the extraction is %q: the row would show no reading time", stored.ExtractStatus)
	}
	if *stored.WordCount != int64(wantFeedWords) {
		t.Errorf("word_count = %d while pending, want %d (the feed body the reader now sees)",
			*stored.WordCount, wantFeedWords)
	}
}

// The digest list carries the sum over the items the result links: one grouped
// query per page, and NULL when a linked item is still unmeasured (a partial sum
// would understate the digest).
func TestDigestResultListCarriesReadWords(t *testing.T) {
	server, queries := setupTestServer(t)
	user := createTestUser(t, queries, "readwords@example.com", "password123")
	token := getTestToken(t, server.auth, &user)

	feedRow, err := queries.CreateFeed(t.Context(), store.CreateFeedParams{
		UserID: user.ID, Type: "rss", Name: "Digest Feed", Url: "https://example.com/digest",
		Config: "{}", Status: "active",
	})
	if err != nil {
		t.Fatalf("create feed: %v", err)
	}

	measured, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-m1", Title: "Measured one", Content: "<p>a b c</p>",
		WordCount: wordCountPtrTest(300),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	measured2, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-m2", Title: "Measured two", Content: "<p>d e f</p>",
		WordCount: wordCountPtrTest(200),
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	unmeasured, err := queries.CreateItem(t.Context(), store.CreateItemParams{
		FeedID: feedRow.ID, Hash: "h-u1", Title: "Unmeasured", Content: "<p>g h i</p>",
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	config, err := queries.CreateDigestConfig(t.Context(), store.CreateDigestConfigParams{
		UserID: user.ID, Name: "Reading time", Schedule: "0 8 * * *", Config: "{}",
	})
	if err != nil {
		t.Fatalf("create digest config: %v", err)
	}
	mkResult := func(title string, itemIDs ...int64) int64 {
		t.Helper()
		res, err := queries.CreateDigestResult(t.Context(), store.CreateDigestResultParams{
			UserID: user.ID, ConfigID: config.ID, ConfigSnapshot: "{}",
			Content: `{"title":"` + title + `","summary":"s","highlights":[],"items":[]}`,
			Status:  "new",
		})
		if err != nil {
			t.Fatalf("create digest result: %v", err)
		}
		for _, id := range itemIDs {
			if _, err := queries.CreateDigestResultItem(t.Context(), store.CreateDigestResultItemParams{
				ResultID: res.ID, ItemID: id,
			}); err != nil {
				t.Fatalf("link item: %v", err)
			}
		}
		return res.ID
	}

	complete := mkResult("Complete", measured.ID, measured2.ID)
	partial := mkResult("Partial", measured.ID, unmeasured.ID)
	empty := mkResult("Empty")

	rec := doAuthed(t, server, token, http.MethodGet, "/api/digest-configs/"+itoa(config.ID)+"/results?limit=10")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Results []struct {
			ID        int64  `json:"id"`
			ReadWords *int64 `json:"read_words"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := map[int64]*int64{}
	for _, r := range body.Results {
		got[r.ID] = r.ReadWords
	}
	if v, ok := got[complete]; !ok || v == nil || *v != 500 {
		t.Errorf("complete digest read_words = %v, want 500", v)
	}
	if v, ok := got[partial]; !ok || v != nil {
		t.Errorf("partial digest read_words = %v, want null (one item unmeasured)", v)
	}
	if v, ok := got[empty]; !ok || v != nil {
		t.Errorf("empty digest read_words = %v, want null", v)
	}
}

// doAuthed issues an authenticated request through the server's real router and
// returns the recorder, so the tests above assert on the JSON the browser would
// actually receive (including that the route and the handler agree).
func doAuthed(t *testing.T, server *Server, token, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	return rec
}

// wordCountPtrTest is the test-side twin of the store's pointer helper.
func wordCountPtrTest(n int) *int64 {
	v := int64(n)
	return &v
}
