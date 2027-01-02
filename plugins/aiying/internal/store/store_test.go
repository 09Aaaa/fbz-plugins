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

func TestSearchCacheCRUDExpiryEvictionHasAllResourcesAndRestart(t *testing.T) {
	s, dir := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	// Put resources and verify HasAllResources checks every slug + expiry.
	resItems := []CachedResource{
		{
			Slug:      "slug-a",
			Kind:      "115",
			PanType:   "115",
			URL:       "https://115cdn.com/s/a",
			Title:     "A",
			MediaType: "movie",
			TMDBID:    27205,
			CreatedAt: base,
			ExpiresAt: base.Add(25 * time.Hour),
		},
		{
			Slug:      "slug-b",
			Kind:      "115",
			PanType:   "115",
			URL:       "https://115cdn.com/s/b",
			Title:     "B",
			MediaType: "movie",
			TMDBID:    27205,
			CreatedAt: base,
			ExpiresAt: base.Add(1 * time.Hour),
		},
	}
	if err := s.PutResources(ctx, resItems, base); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.HasAllResources(ctx, []string{"slug-a", "slug-b"}, base.Add(30*time.Minute)); err != nil || !ok {
		t.Fatalf("expected all resources present before expiry: ok=%v err=%v", ok, err)
	}
	if ok, err := s.HasAllResources(ctx, []string{"slug-a", "slug-b"}, base.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("expected expired slug-b to fail HasAllResources: ok=%v err=%v", ok, err)
	}
	if ok, err := s.HasAllResources(ctx, []string{"slug-a", "slug-missing"}, base.Add(30*time.Minute)); err != nil || ok {
		t.Fatalf("expected missing slug to fail HasAllResources: ok=%v err=%v", ok, err)
	}

	// Put search cache entries (one hit, one short empty) and test read/expiry/restart.
	if err := s.PutSearchCache(ctx, CachedSearch{
		CacheKey:  "movie:27205:m=true:bot=ayclub_bot",
		MediaType: "movie",
		TMDBID:    "27205",
		ItemsJSON: `[{"slug":"slug-a","title":"盗梦空间"}]`,
		Total:     1,
		CreatedAt: base,
		ExpiresAt: base.Add(24 * time.Hour),
	}, base); err != nil {
		t.Fatal(err)
	}
	if err := s.PutSearchCache(ctx, CachedSearch{
		CacheKey:  "movie:999:m=true:bot=ayclub_bot",
		MediaType: "movie",
		TMDBID:    "999",
		ItemsJSON: `[]`,
		Total:     0,
		CreatedAt: base,
		ExpiresAt: base.Add(1 * time.Hour),
	}, base); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.GetSearchCache(ctx, "movie:27205:m=true:bot=ayclub_bot", base.Add(30*time.Minute))
	if err != nil || !ok || got.Total != 1 || got.TMDBID != "27205" {
		t.Fatalf("GetSearchCache mismatch: got=%+v ok=%v err=%v", got, ok, err)
	}
	// Expired entry misses and gets cleaned up with conditional WHERE expires_at <= ?.
	if _, ok, err := s.GetSearchCache(ctx, "movie:999:m=true:bot=ayclub_bot", base.Add(2*time.Hour)); err != nil || ok {
		t.Fatalf("expected expired search cache to miss: ok=%v err=%v", ok, err)
	}

	// Durability across restart.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got2, ok, err := reopened.GetSearchCache(ctx, "movie:27205:m=true:bot=ayclub_bot", base.Add(2*time.Hour))
	if err != nil || !ok || got2.Total != 1 {
		t.Fatalf("search cache lost across restart: got=%+v ok=%v err=%v", got2, ok, err)
	}

	// Oldest-first eviction keeping maxEntries.
	for i := 0; i < 7; i++ {
		ts := base.Add(time.Duration(i+1) * time.Minute)
		if err := reopened.putSearchCacheWithLimit(ctx, CachedSearch{
			CacheKey:  fmt.Sprintf("key-%02d", i),
			MediaType: "movie",
			TMDBID:    fmt.Sprintf("%d", 1000+i),
			ItemsJSON: "[]",
			Total:     0,
			CreatedAt: ts,
			ExpiresAt: ts.Add(24 * time.Hour),
		}, ts, 4); err != nil {
			t.Fatal(err)
		}
	}
	cnt, err := reopened.CountSearchCache(ctx)
	if err != nil || cnt != 4 {
		t.Fatalf("expected 4 search_cache rows after eviction, got %d err=%v", cnt, err)
	}
	if _, ok, _ := reopened.GetSearchCache(ctx, "key-00", base.Add(10*time.Minute)); ok {
		t.Fatal("expected oldest key-00 to be evicted")
	}
	if _, ok, _ := reopened.GetSearchCache(ctx, "key-06", base.Add(10*time.Minute)); !ok {
		t.Fatal("expected newest key-06 to remain")
	}
}

func TestDeleteSearchCacheAndResourceCacheMaxExpiryRetention(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	// 1. SaveResourceCache / PutResources ON CONFLICT(slug) DO UPDATE keeps MAX(expires_at).
	slug := "aiying-115-ttlmax"
	longExp := base.Add(169 * time.Hour)
	shortExp := base.Add(24 * time.Hour)
	longerExp := base.Add(200 * time.Hour)

	if err := s.PutResources(ctx, []CachedResource{{
		Slug:       slug,
		Kind:       "115",
		PanType:    "115",
		URL:        "https://115cdn.com/s/ttlmax",
		AccessCode: "ab12",
		FullURL:    "https://115cdn.com/s/ttlmax?password=ab12",
		Title:      "First Write",
		MediaType:  "movie",
		TMDBID:     27205,
		CreatedAt:  base,
		ExpiresAt:  longExp,
	}}, base); err != nil {
		t.Fatal(err)
	}

	// Re-writing same slug with a SHORTER TTL must NOT shorten existing 169h expiry!
	if err := s.PutResources(ctx, []CachedResource{{
		Slug:       slug,
		Kind:       "115",
		PanType:    "115",
		URL:        "https://115cdn.com/s/ttlmax",
		AccessCode: "ab12",
		FullURL:    "https://115cdn.com/s/ttlmax?password=ab12",
		Title:      "Second Shorter Write",
		MediaType:  "movie",
		TMDBID:     27205,
		CreatedAt:  base.Add(time.Hour),
		ExpiresAt:  shortExp,
	}}, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.GetResource(ctx, slug, base.Add(50*time.Hour))
	if err != nil || !ok || !got.ExpiresAt.Equal(longExp) || got.Title != "Second Shorter Write" {
		t.Fatalf("short TTL overwrote longer TTL: got=%+v ok=%v err=%v wantExp=%v", got, ok, err, longExp)
	}

	// Re-writing same slug with an EVEN LONGER TTL extends expiry to 200h.
	if err := s.PutResources(ctx, []CachedResource{{
		Slug:       slug,
		Kind:       "115",
		PanType:    "115",
		URL:        "https://115cdn.com/s/ttlmax",
		AccessCode: "ab12",
		FullURL:    "https://115cdn.com/s/ttlmax?password=ab12",
		Title:      "Third Longer Write",
		MediaType:  "movie",
		TMDBID:     27205,
		CreatedAt:  base.Add(2 * time.Hour),
		ExpiresAt:  longerExp,
	}}, base.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got2, ok, err := s.GetResource(ctx, slug, base.Add(180*time.Hour))
	if err != nil || !ok || !got2.ExpiresAt.Equal(longerExp) {
		t.Fatalf("longer TTL did not extend expiry: got=%+v ok=%v err=%v wantExp=%v", got2, ok, err, longerExp)
	}

	// 2. DeleteSearchCache removes targeted key without touching sibling keys.
	for _, k := range []string{"k-del", "k-keep"} {
		if err := s.PutSearchCache(ctx, CachedSearch{
			CacheKey:  k,
			MediaType: "movie",
			TMDBID:    "27205",
			ItemsJSON: "[]",
			Total:     0,
			CreatedAt: base,
			ExpiresAt: base.Add(24 * time.Hour),
		}, base); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteSearchCache(ctx, "k-del"); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := s.GetSearchCache(ctx, "k-del", base); found {
		t.Fatal("expected k-del to be deleted")
	}
	if _, found, _ := s.GetSearchCache(ctx, "k-keep", base); !found {
		t.Fatal("expected sibling k-keep to remain")
	}
}

func TestPreviewCacheCRUDExpiryEvictionSanitizedAndRestart(t *testing.T) {
	s, dir := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)

	// Verify schema has no URL or passcode columns on preview_cache.
	rows, err := s.db.QueryContext(ctx, `PRAGMA table_info(preview_cache)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			t.Fatal(err)
		}
		cols[name] = true
	}
	for _, wantCol := range []string{
		"slug", "provider", "share_title", "share_state", "share_state_label",
		"validate_status", "validate_message", "files_json", "created_at", "expires_at",
	} {
		if !cols[wantCol] {
			t.Fatalf("preview_cache missing expected column %q (cols=%v)", wantCol, cols)
		}
	}
	for _, forbiddenCol := range []string{"url", "full_url", "access_code", "receive_code", "share_code", "password"} {
		if cols[forbiddenCol] {
			t.Fatalf("preview_cache must not store sensitive column %q", forbiddenCol)
		}
	}

	validEntry := CachedPreview{
		Slug:            "aiying-115-valid",
		Provider:        "115",
		ShareTitle:      "三体 S02",
		ShareState:      1,
		ShareStateLabel: "正常",
		ValidateStatus:  "valid",
		ValidateMessage: "",
		FilesJSON:       `[{"fileId":"101","name":"05.mkv","path":"Season 2/05.mkv","size":1024,"extension":"mkv","sha1":"abcdef"}]`,
		CreatedAt:       base,
		ExpiresAt:       base.Add(30 * time.Minute),
	}
	invalidEntry := CachedPreview{
		Slug:            "aiying-115-dead",
		Provider:        "115",
		ShareTitle:      "Dead Share",
		ShareState:      0,
		ShareStateLabel: "已失效",
		ValidateStatus:  "invalid",
		ValidateMessage: "115 分享链接已失效或不存在",
		FilesJSON:       "[]",
		CreatedAt:       base,
		ExpiresAt:       base.Add(60 * time.Minute),
	}
	if err := s.PutPreviewCache(ctx, validEntry, base); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPreviewCache(ctx, invalidEntry, base); err != nil {
		t.Fatal(err)
	}

	got, ok, err := s.GetPreviewCache(ctx, validEntry.Slug, base.Add(15*time.Minute))
	if err != nil || !ok || got.Provider != "115" || got.ShareState != 1 || got.ValidateStatus != "valid" {
		t.Fatalf("GetPreviewCache mismatch: got=%+v ok=%v err=%v", got, ok, err)
	}

	// Valid entry expires after 30m, while invalid entry stays cached until 60m.
	if _, ok, err := s.GetPreviewCache(ctx, validEntry.Slug, base.Add(31*time.Minute)); err != nil || ok {
		t.Fatalf("expected valid preview_cache entry to expire at +31m: ok=%v err=%v", ok, err)
	}
	gotDead, ok, err := s.GetPreviewCache(ctx, invalidEntry.Slug, base.Add(45*time.Minute))
	if err != nil || !ok || gotDead.ValidateStatus != "invalid" || gotDead.ShareState != 0 {
		t.Fatalf("expected invalid entry to remain at +45m: got=%+v ok=%v err=%v", gotDead, ok, err)
	}

	// Durability across WAL restart + DeletePreviewCache.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	if _, ok, err := reopened.GetPreviewCache(ctx, invalidEntry.Slug, base.Add(50*time.Minute)); err != nil || !ok {
		t.Fatalf("preview_cache lost across restart: ok=%v err=%v", ok, err)
	}
	if err := reopened.DeletePreviewCache(ctx, invalidEntry.Slug); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := reopened.GetPreviewCache(ctx, invalidEntry.Slug, base.Add(50*time.Minute)); err != nil || ok {
		t.Fatalf("DeletePreviewCache failed: ok=%v err=%v", ok, err)
	}

	// Bounded eviction keeps newest maxEntries rows.
	for i := 0; i < 6; i++ {
		ts := base.Add(time.Duration(i+1) * time.Minute)
		if err := reopened.putPreviewCacheWithLimit(ctx, CachedPreview{
			Slug:            fmt.Sprintf("prev-%02d", i),
			Provider:        "115",
			ShareTitle:      fmt.Sprintf("Title %d", i),
			ShareState:      1,
			ShareStateLabel: "正常",
			ValidateStatus:  "valid",
			ValidateMessage: "",
			FilesJSON:       "[]",
			CreatedAt:       ts,
			ExpiresAt:       ts.Add(30 * time.Minute),
		}, ts, 3); err != nil {
			t.Fatal(err)
		}
	}
	cnt, err := reopened.CountPreviewCache(ctx)
	if err != nil || cnt != 3 {
		t.Fatalf("expected 3 preview_cache rows after eviction, got %d err=%v", cnt, err)
	}
	if _, ok, _ := reopened.GetPreviewCache(ctx, "prev-00", base.Add(10*time.Minute)); ok {
		t.Fatal("expected oldest prev-00 to be evicted")
	}
	if _, ok, _ := reopened.GetPreviewCache(ctx, "prev-05", base.Add(10*time.Minute)); !ok {
		t.Fatal("expected newest prev-05 to remain")
	}
}
