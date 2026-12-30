package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestProgressNanoPrecisionAndFutureClamp(t *testing.T) {
	d := openTestDB(t)
	if err := d.Ping(); err != nil {
		t.Fatalf("ping: %v", err)
	}

	// Same-second live write followed by an older sub-second offline replay must NOT clobber
	live := ProgressRow{
		UserID:      "alice@example.com",
		BookSlug:    "demo",
		ChapterFile: "02.md",
		SentenceID:  "p002-s0010",
		PositionMS:  50000,
	}
	if err := d.UpsertProgress(live); err != nil {
		t.Fatalf("upsert live: %v", err)
	}
	cur, err := d.GetProgress("alice@example.com", "demo")
	if err != nil || cur == nil {
		t.Fatalf("get progress: %v", err)
	}
	liveTS, err := time.Parse(time.RFC3339Nano, cur.UpdatedAt)
	if err != nil {
		t.Fatalf("expected RFC3339Nano timestamp, got %q: %v", cur.UpdatedAt, err)
	}

	olderSameSec := ProgressRow{
		UserID:      "alice@example.com",
		BookSlug:    "demo",
		ChapterFile: "01.md",
		SentenceID:  "p001-s0001",
		PositionMS:  1000,
		UpdatedAt:   liveTS.Add(-5 * time.Millisecond).Format(time.RFC3339Nano),
	}
	updated, kept, err := d.UpsertProgressIfNewer(olderSameSec)
	if err != nil {
		t.Fatalf("upsert if newer: %v", err)
	}
	if updated {
		t.Fatalf("expected older sub-second offline write to be skipped, got updated=true")
	}
	if kept.ChapterFile != "02.md" || kept.PositionMS != 50000 {
		t.Fatalf("expected live progress preserved, got %+v", kept)
	}

	// Far-future client clock gets clamped to now so it cannot lock out other devices
	future := ProgressRow{
		UserID:      "alice@example.com",
		BookSlug:    "demo",
		ChapterFile: "03.md",
		SentenceID:  "p003-s0001",
		PositionMS:  100,
		UpdatedAt:   time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339Nano),
	}
	updated, saved, err := d.UpsertProgressIfNewer(future)
	if err != nil || !updated {
		t.Fatalf("expected clamped future update to apply: updated=%v err=%v", updated, err)
	}
	savedTS, _ := time.Parse(time.RFC3339Nano, saved.UpdatedAt)
	if savedTS.After(time.Now().UTC().Add(5 * time.Second)) {
		t.Fatalf("future timestamp was not clamped: %s", saved.UpdatedAt)
	}
}

func TestDeleteBookDataAndDeleteUserCascade(t *testing.T) {
	d := openTestDB(t)
	if _, err := d.EnsureUser("bob@example.com", "Bob", "reader", []string{"kids"}, false); err != nil {
		t.Fatalf("ensure user: %v", err)
	}
	// Backdate last_seen_at directly in SQLite while the in-memory throttle window is still fresh:
	// a repeat EnsureUser within 5m must NOT issue an UPDATE to overwrite last_seen_at.
	const backdated = "2020-01-01T00:00:00Z"
	if _, err := d.sql.Exec(`UPDATE users SET last_seen_at = ? WHERE id = ?`, backdated, "bob@example.com"); err != nil {
		t.Fatalf("backdate last_seen_at: %v", err)
	}
	u2, err := d.EnsureUser("bob@example.com", "Bob", "reader", []string{"kids"}, false)
	if err != nil {
		t.Fatalf("ensure user repeat: %v", err)
	}
	if u2.LastSeenAt != backdated {
		t.Fatalf("expected repeat EnsureUser within 5m to skip last_seen_at write (want %q), got %q", backdated, u2.LastSeenAt)
	}

	if err := d.UpsertBook(BookRow{Slug: "book-a", Title: "Book A", Voice: "bm_lewis", Lang: "b", Speed: 1.0}); err != nil {
		t.Fatalf("upsert book: %v", err)
	}
	_ = d.UpsertProgress(ProgressRow{UserID: "bob@example.com", BookSlug: "book-a", ChapterFile: "01.md", PositionMS: 100})
	_ = d.CreateAnnotation(AnnotationRow{ID: "a1", UserID: "bob@example.com", BookSlug: "book-a", Kind: "highlight", SentenceID: "p001-s0001"})
	_ = d.MarkWatchSeen("deadbeef", "book-a.epub", "book-a")
	_ = d.CreateJob(JobRow{ID: "j1", BookSlug: "book-a", Kind: "render", Status: "done"})

	if err := d.DeleteBookData("book-a"); err != nil {
		t.Fatalf("delete book data: %v", err)
	}
	if b, _ := d.GetBook("book-a"); b != nil {
		t.Fatalf("expected book deleted")
	}
	if p, _ := d.GetProgress("bob@example.com", "book-a"); p != nil {
		t.Fatalf("expected progress deleted")
	}
	if anns, _ := d.ListAnnotations("book-a", "bob@example.com", true); len(anns) != 0 {
		t.Fatalf("expected annotations deleted for deleted book, got %d", len(anns))
	}
	if seen, _ := d.IsWatchSeen("deadbeef"); seen {
		t.Fatalf("expected watch_seen cleaned for deleted book")
	}
	if j, _ := d.GetJob("j1"); j != nil {
		t.Fatalf("expected jobs cleaned for deleted book")
	}

	// User deletion cascades progress & annotations
	_ = d.UpsertProgress(ProgressRow{UserID: "bob@example.com", BookSlug: "book-b", ChapterFile: "01.md", PositionMS: 50})
	_ = d.CreateAnnotation(AnnotationRow{ID: "a2", UserID: "bob@example.com", BookSlug: "book-b", Kind: "bookmark", SentenceID: "p001-s0002"})
	if err := d.DeleteUser("bob@example.com"); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if p, _ := d.GetProgress("bob@example.com", "book-b"); p != nil {
		t.Fatalf("expected user progress cleaned on DeleteUser")
	}
	anns, _ := d.ListAnnotations("book-b", "bob@example.com", false)
	if len(anns) != 0 {
		t.Fatalf("expected user annotations cleaned on DeleteUser, got %d", len(anns))
	}
}

func TestComputeChapterPercentage(t *testing.T) {
	book := &BookRow{
		ChaptersMeta: []BookChapterMeta{
			{File: "01-ch1.md", DurationMS: 100000},
			{File: "02-ch2.md", DurationMS: 100000},
		},
	}
	if pct := ComputeChapterPercentage(book, "01-ch1.md", 50000); pct < 0.24 || pct > 0.26 {
		t.Fatalf("expected ch1 midpoint ~0.25, got %v", pct)
	}
	if pct := ComputeChapterPercentage(book, "02-ch2.md", 50000); pct < 0.74 || pct > 0.76 {
		t.Fatalf("expected ch2 midpoint ~0.75, got %v", pct)
	}
	if pct := ComputeChapterPercentage(book, "02-ch2.md", 500000); pct != 1.0 {
		t.Fatalf("expected over-end position clamped to 1.0, got %v", pct)
	}
}

func TestOpenTightensDBPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "varrovox.db")
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("expected varrovox.db to not be group/world-accessible, got mode %o", perm)
	}
}
