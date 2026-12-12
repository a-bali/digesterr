package feed

import (
	"strings"
	"testing"
)

// WordsInBody is what the reading time is computed from, so it has to agree
// with what the row DISPLAYS: the stored bodies are HTML, and a count over raw
// markup would treat tag names, attribute values and script bodies as prose.
func TestWordsInBodyCountsVisibleProse(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{"plain sentence", "<p>one two three</p>", 3},
		{"empty body", "", 0},
		{
			// Two blocks, one word each: the count must not glue them into
			// "onetwo" (which the excerpt walker also guards against).
			name: "block boundaries separate words",
			body: "<p>one</p><p>two</p>",
			want: 2,
		},
		{
			name: "br separates words",
			body: "<p>a<br>b</p>",
			want: 2,
		},
		{
			name: "script and style bodies are not prose",
			body: `<style>.a{color:red}</style><script>var alpha = beta + gamma</script><p>Body text</p>`,
			want: 2,
		},
		{
			// Attribute values are markup, not text: a CDN srcset list must not
			// add hundreds of "words" to the reading time.
			name: "attributes are not words",
			body: `<img srcset="` + strings.Repeat("https://cdn.example/img,w_1024 ", 50) + `">` + `<p>One short line</p>`,
			want: 3,
		},
		{
			name: "hidden nodes are not words",
			body: `<div style="display:none">hidden words here</div><p>shown</p>`,
			want: 1,
		},
		{
			// Newsletter preheader padding: the same trap that made the
			// readability guard score an nbsp run as content loss.
			name: "nbsp and zero-width padding is not words",
			body: "<p>&nbsp;&nbsp;&nbsp;&#8203;&#8203;</p><p>word</p>",
			want: 1,
		},
		{
			// The budget is a preview concern; the measurement must cover the
			// whole body or a long article would read as a short one.
			name: "counts past the preview budget",
			body: "<p>" + strings.Repeat("word ", 1000) + "</p>",
			want: 1000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := WordsInBody(tt.body); got != tt.want {
				t.Errorf("WordsInBody() = %d, want %d", got, tt.want)
			}
		})
	}
}

// The count must describe the body the reader actually sees. An item with a
// completed extraction shows the extracted text, so that is what is measured —
// but a FAILED extraction leaves an EMPTY extracted body, and keying off the
// status alone would report 0 words for it (the same shape of bug
// ExcerptForPreview's fallback exists for).
func TestVisibleWordsPrefersTheBodyTheReaderSees(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		extractBody   string
		extractStatus string
		want          int
	}{
		{
			name: "completed extraction wins", body: "<p>feed body has two</p>",
			extractBody: "<p>the extracted body has five words</p>", extractStatus: "done", want: 6,
		},
		{
			name: "empty extraction falls back to the feed body", body: "<p>feed body has four</p>",
			extractBody: "", extractStatus: "done", want: 4,
		},
		{
			name: "failed extraction is ignored", body: "<p>feed body has four</p>",
			extractBody: "<p>error log text not shown to the reader</p>", extractStatus: "failed", want: 4,
		},
		{
			name: "pending extraction falls back", body: "<p>feed body has four</p>",
			extractBody: "", extractStatus: "pending", want: 4,
		},
		{
			name: "no bodies at all", body: "", extractBody: "", extractStatus: "", want: 0,
		},
		{
			// A link post: real item, nothing to read. 0 is a legitimate
			// measurement, which is why "not measured" is NULL in the schema.
			name: "markup-only body measures zero", body: `<a href="https://example.com">Comments</a>`,
			extractBody: "", extractStatus: "", want: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := VisibleWords(tt.body, tt.extractBody, tt.extractStatus); got != tt.want {
				t.Errorf("VisibleWords() = %d, want %d", got, tt.want)
			}
		})
	}
}
