package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/resources"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db, dir
}

func TestWALFlockAndQuotaPersistenceAcrossRestart(t *testing.T) {
	s, dir := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	until := time.Date(2027, 1, 1, 0, 5, 0, 0, time.FixedZone("Asia/Shanghai", 8*3600))

	var mode string
	var busy int
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode=%q err=%v", mode, err)
	}
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("busy_timeout=%d err=%v", busy, err)
	}
	if duplicate, err := Open(dir); err == nil {
		duplicate.Close()
		t.Fatal("allowed two service owners on same directory")
	}

	remaining := 7
	state := aiying.Snapshot{
		Day:           "2026-12-31",
		Queries:       10,
		Remaining:     &remaining,
		BackoffUntil:  &until,
		BackoffReason: resources.MonthlyQuotaExhausted,
	}
	if err := s.SaveQuota(ctx, state, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	got, last, err := reopened.LoadQuota(ctx)
	if err != nil || got.BackoffUntil == nil || !got.BackoffUntil.Equal(until) ||
		got.BackoffReason != resources.MonthlyQuotaExhausted || !last.Equal(now) ||
		got.Remaining == nil || *got.Remaining != 7 {
		t.Fatalf("reloaded quota mismatch: got=%+v last=%v err=%v", got, last, err)
	}
}

func TestResourceCacheCRUDExpiryEvictionAndRestart(t *testing.T) {
	s, dir := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	items := []CachedResource{
		{
			Slug:       "aiying-115-aaa",
			Kind:       "115",
			PanType:    "115",
			URL:        "https://115cdn.com/s/aaa",
			AccessCode: "1234",
			FullURL:    "https://115cdn.com/s/aaa?password=1234",
			Title:      "三体 S01 4K",
			SizeText:   "42.5 GB",
			MediaType:  "tv",
			TMDBID:     108545,
			RawText:    "三体 S01 4K HDR",
			CreatedAt:  base,
			ExpiresAt:  base.Add(24 * time.Hour),
		},
		{
			Slug:      "aiying-ed2k-short",
			Kind:      "ed2k",
			PanType:   "ed2k",
			URL:       "ed2k://|file|Ep1.mkv|1000|0123456789abcdef0123456789abcdef|/",
			FullURL:   "ed2k://|file|Ep1.mkv|1000|0123456789abcdef0123456789abcdef|/",
			Title:     "Ep1.mkv",
			SizeText:  "1.00 GB",
			MediaType: "tv",
			TMDBID:    108545,
			CreatedAt: base,
			ExpiresAt: base.Add(1 * time.Hour),
		},
	}
	if err := s.PutResources(ctx, items, base); err != nil {
		t.Fatal(err)
	}

	// Verify read before expiry.
	got, ok, err := s.GetResource(ctx, "aiying-115-aaa", base.Add(30*time.Minute))
	if err != nil || !ok || got.AccessCode != "1234" || got.FullURL != "https://115cdn.com/s/aaa?password=1234" {
		t.Fatalf("get mismatch: got=%+v ok=%v err=%v", got, ok, err)
	}

	// Verify expired item returns not found and gets cleaned up.
	if _, ok, err := s.GetResource(ctx, "aiying-ed2k-short", base.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("expected expired resource to miss: ok=%v err=%v", ok, err)
	}

	// Close & reopen to verify durability across restart.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	got2, ok, err := reopened.GetResource(ctx, "aiying-115-aaa", base.Add(2*time.Hour))
	if err != nil || !ok || got2.Title != "三体 S01 4K" {
		t.Fatalf("restart lost cached resource: got=%+v ok=%v err=%v", got2, ok, err)
	}

	// Verify oldest-first eviction when exceeding maxEntries.
	batch := make([]CachedResource, 0, 8)
	for i := 0; i < 8; i++ {
		ts := base.Add(time.Duration(i+1) * time.Minute)
		batch = append(batch, CachedResource{
			Slug:      fmt.Sprintf("slug-%02d", i),
			Kind:      "115",
			PanType:   "115",
			URL:       fmt.Sprintf("https://115.com/s/item%d", i),
			FullURL:   fmt.Sprintf("https://115.com/s/item%d", i),
			Title:     fmt.Sprintf("Item %d", i),
			MediaType: "movie",
			TMDBID:    100 + i,
			CreatedAt: ts,
			ExpiresAt: ts.Add(24 * time.Hour),
		})
	}
	if err := reopened.putResourcesWithLimit(ctx, batch, base.Add(10*time.Minute), 5); err != nil {
		t.Fatal(err)
	}
	count, err := reopened.CountResources(ctx)
	if err != nil || count != 5 {
		t.Fatalf("expected 5 entries after eviction, got %d err=%v", count, err)
	}
	// Oldest entries (aiying-115-aaa, slug-00..02) should be evicted; newest (slug-03..07) kept.
	if _, ok, _ := reopened.GetResource(ctx, "slug-00", base.Add(10*time.Minute)); ok {
		t.Fatal("expected slug-00 to be evicted")
	}
	if _, ok, _ := reopened.GetResource(ctx, "slug-07", base.Add(10*time.Minute)); !ok {
		t.Fatal("expected newest slug-07 to remain")
	}
}
