package migrate

import (
	"strings"
	"testing"
)

// items.word_count is added by ALTER TABLE, so the case that matters is an
// upgrade: existing rows must gain the column as NULL (not 0, which is a real
// measurement) and keep their data, and a second Run must not replay the ALTER.
func TestMigration46AddsWordCountAsNull(t *testing.T) {
	db := openTestDB(t)
	if err := Run(db); err != nil {
		t.Fatalf("initial Run: %v", err)
	}
	// Simulate the pre-v46 shape: drop the version record and the column.
	if _, err := db.Exec("DELETE FROM schema_migrations WHERE version = 46"); err != nil {
		t.Fatalf("clear version: %v", err)
	}
	if _, err := db.Exec("ALTER TABLE items DROP COLUMN word_count"); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, email, password_hash) VALUES (1, 'a@x', 'h')`); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO feeds (user_id, type, name, url) VALUES (1, 'rss', 'Kept Feed', 'https://example.com/feed')`); err != nil {
		t.Fatalf("seed feed: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO items (feed_id, hash, title, content) VALUES (1, 'h1', 'Kept Item', '<p>body</p>')`); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	if err := Run(db); err != nil {
		t.Fatalf("upgrade Run: %v", err)
	}

	// NULL, not 0: the backfill selects exactly the unmeasured rows, and it
	// could not tell a legacy row from one whose body genuinely has no words.
	var wordCount interface{}
	var title string
	if err := db.QueryRow("SELECT word_count, title FROM items WHERE hash = 'h1'").Scan(&wordCount, &title); err != nil {
		t.Fatalf("read item: %v", err)
	}
	if wordCount != nil {
		t.Errorf("word_count = %v on an upgraded row, want NULL", wordCount)
	}
	if title != "Kept Item" {
		t.Errorf("existing row was altered: title=%q", title)
	}

	// A second Run: the version is recorded, so the ALTER is not replayed.
	if err := Run(db); err != nil {
		t.Fatalf("second Run must be a no-op, got: %v", err)
	}
}

// The table-rebuild migration carries its own column list and CREATE TABLE. A
// column missing from either is silently dropped by the next rebuild, which is
// how a schema change half-lands on exactly the legacy databases the rebuild
// exists to fix.
func TestItemsRebuildKnowsWordCount(t *testing.T) {
	found := false
	for _, c := range itemsColumns {
		if c == "word_count" {
			found = true
		}
	}
	if !found {
		t.Fatal("itemsColumns omits word_count: a table rebuild would drop the column")
	}
	ddl := makeItemsTableDDL("items_new")
	if !containsColumn(ddl, "word_count") {
		t.Fatalf("makeItemsTableDDL omits word_count:\n%s", ddl)
	}
}

func containsColumn(ddl, column string) bool {
	for _, line := range strings.Split(ddl, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == column {
			return true
		}
	}
	return false
}
