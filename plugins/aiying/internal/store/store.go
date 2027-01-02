package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"dev.09a.aiying/internal/aiying"
	_ "modernc.org/sqlite"
)

const (
	DefaultCacheTTL = 24 * time.Hour
	MaxCacheEntries = 5000
)

type Store struct {
	db        *sql.DB
	lock      *os.File
	closeOnce sync.Once
	closeErr  error
}

type CachedResource struct {
	Slug       string
	Kind       string
	PanType    string
	URL        string
	AccessCode string
	FullURL    string
	Title      string
	SizeText   string
	MediaType  string
	TMDBID     int
	RawText    string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

type CachedSearch struct {
	CacheKey  string
	MediaType string
	TMDBID    string
	ItemsJSON string
	Total     int
	CreatedAt time.Time
	ExpiresAt time.Time
}

type CachedPreview struct {
	Slug            string
	Provider        string
	ShareTitle      string
	ShareState      int
	ShareStateLabel string
	ValidateStatus  string
	ValidateMessage string
	FilesJSON       string
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

func Open(dir string) (*Store, error) {
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	dir = absolute
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "aiying.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, errors.New("爱影状态目录已由其他进程占用")
	}
	path := filepath.Join(dir, "aiying.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	info, err := file.Stat()
	_ = file.Close()
	if err != nil || !info.Mode().IsRegular() {
		_ = lock.Close()
		return nil, errors.New("爱影状态库不是常规文件")
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_txlock=immediate"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, lock: lock}
	if _, err := db.Exec(schema); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = errors.Join(s.db.Close(), s.lock.Close())
	})
	return s.closeErr
}

const schema = `
CREATE TABLE IF NOT EXISTS aiying_quota (
  id INTEGER PRIMARY KEY CHECK (id=1),
  snapshot TEXT NOT NULL,
  last_query_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS resource_cache (
  slug TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  pan_type TEXT NOT NULL,
  url TEXT NOT NULL,
  access_code TEXT NOT NULL DEFAULT '',
  full_url TEXT NOT NULL,
  title TEXT NOT NULL,
  size_text TEXT NOT NULL DEFAULT '',
  media_type TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL,
  raw_text TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_resource_cache_expires ON resource_cache(expires_at);
CREATE INDEX IF NOT EXISTS idx_resource_cache_created ON resource_cache(created_at);
CREATE TABLE IF NOT EXISTS search_cache (
  cache_key TEXT PRIMARY KEY,
  media_type TEXT NOT NULL,
  tmdb_id TEXT NOT NULL,
  items_json TEXT NOT NULL,
  total INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_search_cache_expires ON search_cache(expires_at);
CREATE INDEX IF NOT EXISTS idx_search_cache_created ON search_cache(created_at);
CREATE TABLE IF NOT EXISTS preview_cache (
  slug TEXT PRIMARY KEY,
  provider TEXT NOT NULL,
  share_title TEXT NOT NULL,
  share_state INTEGER NOT NULL,
  share_state_label TEXT NOT NULL,
  validate_status TEXT NOT NULL,
  validate_message TEXT NOT NULL,
  files_json TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_preview_cache_expires ON preview_cache(expires_at);
CREATE INDEX IF NOT EXISTS idx_preview_cache_created ON preview_cache(created_at);
`

func (s *Store) LoadQuota(ctx context.Context) (aiying.Snapshot, time.Time, error) {
	var state aiying.Snapshot
	var last time.Time
	var raw, date string
	err := s.db.QueryRowContext(ctx, "SELECT snapshot,last_query_at FROM aiying_quota WHERE id=1").Scan(&raw, &date)
	if errors.Is(err, sql.ErrNoRows) {
		return state, last, nil
	}
	if err != nil {
		return state, last, err
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return state, last, err
	}
	last, err = time.Parse(time.RFC3339Nano, date)
	return state, last, err
}

func (s *Store) SaveQuota(ctx context.Context, state aiying.Snapshot, last time.Time) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO aiying_quota VALUES (1,?,?) ON CONFLICT(id)
		DO UPDATE SET snapshot=excluded.snapshot,last_query_at=excluded.last_query_at`, string(raw), last.Format(time.RFC3339Nano))
	return err
}

func (s *Store) PutResources(ctx context.Context, items []CachedResource, now time.Time) error {
	return s.putResourcesWithLimit(ctx, items, now, MaxCacheEntries)
}

func (s *Store) putResourcesWithLimit(ctx context.Context, items []CachedResource, now time.Time, maxEntries int) error {
	if now.IsZero() {
		now = time.Now()
	}
	if maxEntries <= 0 {
		maxEntries = MaxCacheEntries
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM resource_cache WHERE expires_at <= ?`, now.Unix()); err != nil {
		return err
	}

	const upsertSQL = `
INSERT INTO resource_cache (
  slug, kind, pan_type, url, access_code, full_url, title, size_text,
  media_type, tmdb_id, raw_text, created_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(slug) DO UPDATE SET
  kind=excluded.kind,
  pan_type=excluded.pan_type,
  url=excluded.url,
  access_code=excluded.access_code,
  full_url=excluded.full_url,
  title=excluded.title,
  size_text=excluded.size_text,
  media_type=excluded.media_type,
  tmdb_id=excluded.tmdb_id,
  raw_text=excluded.raw_text,
  created_at=excluded.created_at,
  expires_at=MAX(resource_cache.expires_at, excluded.expires_at)`

	for _, item := range items {
		if item.Slug == "" {
			continue
		}
		created := item.CreatedAt
		if created.IsZero() {
			created = now
		}
		expires := item.ExpiresAt
		if expires.IsZero() {
			expires = created.Add(DefaultCacheTTL)
		}
		fullURL := item.FullURL
		if fullURL == "" {
			fullURL = item.URL
		}
		if _, err := tx.ExecContext(ctx, upsertSQL,
			item.Slug, item.Kind, item.PanType, item.URL, item.AccessCode, fullURL,
			item.Title, item.SizeText, item.MediaType, item.TMDBID, item.RawText,
			created.Unix(), expires.Unix(),
		); err != nil {
			return err
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM resource_cache WHERE slug IN (
		SELECT slug FROM resource_cache
		ORDER BY created_at DESC, slug DESC
		LIMIT -1 OFFSET ?
	)`, maxEntries); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) GetResource(ctx context.Context, slug string, now time.Time) (CachedResource, bool, error) {
	if slug == "" {
		return CachedResource{}, false, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var item CachedResource
	var createdUnix, expiresUnix int64
	err := s.db.QueryRowContext(ctx, `SELECT
		slug, kind, pan_type, url, access_code, full_url, title, size_text,
		media_type, tmdb_id, raw_text, created_at, expires_at
		FROM resource_cache WHERE slug = ?`, slug).Scan(
		&item.Slug, &item.Kind, &item.PanType, &item.URL, &item.AccessCode, &item.FullURL,
		&item.Title, &item.SizeText, &item.MediaType, &item.TMDBID, &item.RawText,
		&createdUnix, &expiresUnix,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedResource{}, false, nil
	}
	if err != nil {
		return CachedResource{}, false, err
	}
	item.CreatedAt = time.Unix(createdUnix, 0).UTC()
	item.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	if expiresUnix <= now.Unix() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM resource_cache WHERE slug = ? AND expires_at <= ?`, slug, now.Unix())
		return CachedResource{}, false, nil
	}
	return item, true, nil
}

func (s *Store) CountResources(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM resource_cache`).Scan(&count)
	return count, err
}

func (s *Store) HasAllResources(ctx context.Context, slugs []string, now time.Time) (bool, error) {
	if len(slugs) == 0 {
		return true, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	unique := make([]string, 0, len(slugs))
	seen := make(map[string]bool, len(slugs))
	for _, slug := range slugs {
		if slug == "" {
			return false, nil
		}
		if !seen[slug] {
			seen[slug] = true
			unique = append(unique, slug)
		}
	}
	const chunkSize = 400
	nowUnix := now.Unix()
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		args := make([]any, 0, len(chunk)+1)
		query := "SELECT COUNT(*) FROM resource_cache WHERE slug IN ("
		for i, slug := range chunk {
			if i > 0 {
				query += ","
			}
			query += "?"
			args = append(args, slug)
		}
		query += ") AND expires_at > ?"
		args = append(args, nowUnix)

		var found int
		if err := s.db.QueryRowContext(ctx, query, args...).Scan(&found); err != nil {
			return false, err
		}
		if found != len(chunk) {
			return false, nil
		}
	}
	return true, nil
}

func (s *Store) PutSearchCache(ctx context.Context, entry CachedSearch, now time.Time) error {
	return s.putSearchCacheWithLimit(ctx, entry, now, MaxCacheEntries)
}

func (s *Store) putSearchCacheWithLimit(ctx context.Context, entry CachedSearch, now time.Time, maxEntries int) error {
	if entry.CacheKey == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if maxEntries <= 0 {
		maxEntries = MaxCacheEntries
	}
	created := entry.CreatedAt
	if created.IsZero() {
		created = now
	}
	expires := entry.ExpiresAt
	if expires.IsZero() {
		expires = created.Add(DefaultCacheTTL)
	}
	itemsJSON := entry.ItemsJSON
	if itemsJSON == "" {
		itemsJSON = "[]"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM search_cache WHERE expires_at <= ?`, now.Unix()); err != nil {
		return err
	}

	const upsertSQL = `
INSERT INTO search_cache (
  cache_key, media_type, tmdb_id, items_json, total, created_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(cache_key) DO UPDATE SET
  media_type=excluded.media_type,
  tmdb_id=excluded.tmdb_id,
  items_json=excluded.items_json,
  total=excluded.total,
  created_at=excluded.created_at,
  expires_at=excluded.expires_at`

	if _, err := tx.ExecContext(ctx, upsertSQL,
		entry.CacheKey, entry.MediaType, entry.TMDBID, itemsJSON, entry.Total,
		created.Unix(), expires.Unix(),
	); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM search_cache WHERE cache_key IN (
		SELECT cache_key FROM search_cache
		ORDER BY created_at DESC, cache_key DESC
		LIMIT -1 OFFSET ?
	)`, maxEntries); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) GetSearchCache(ctx context.Context, cacheKey string, now time.Time) (CachedSearch, bool, error) {
	if cacheKey == "" {
		return CachedSearch{}, false, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var entry CachedSearch
	var createdUnix, expiresUnix int64
	err := s.db.QueryRowContext(ctx, `SELECT
		cache_key, media_type, tmdb_id, items_json, total, created_at, expires_at
		FROM search_cache WHERE cache_key = ?`, cacheKey).Scan(
		&entry.CacheKey, &entry.MediaType, &entry.TMDBID, &entry.ItemsJSON, &entry.Total,
		&createdUnix, &expiresUnix,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedSearch{}, false, nil
	}
	if err != nil {
		return CachedSearch{}, false, err
	}
	entry.CreatedAt = time.Unix(createdUnix, 0).UTC()
	entry.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	if expiresUnix <= now.Unix() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM search_cache WHERE cache_key = ? AND expires_at <= ?`, cacheKey, now.Unix())
		return CachedSearch{}, false, nil
	}
	return entry, true, nil
}

func (s *Store) DeleteSearchCache(ctx context.Context, cacheKey string) error {
	if cacheKey == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM search_cache WHERE cache_key = ?`, cacheKey)
	return err
}

func (s *Store) CountSearchCache(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_cache`).Scan(&count)
	return count, err
}

func (s *Store) PutPreviewCache(ctx context.Context, entry CachedPreview, now time.Time) error {
	return s.putPreviewCacheWithLimit(ctx, entry, now, MaxCacheEntries)
}

func (s *Store) putPreviewCacheWithLimit(ctx context.Context, entry CachedPreview, now time.Time, maxEntries int) error {
	if entry.Slug == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	if maxEntries <= 0 {
		maxEntries = MaxCacheEntries
	}
	created := entry.CreatedAt
	if created.IsZero() {
		created = now
	}
	expires := entry.ExpiresAt
	if expires.IsZero() {
		expires = created.Add(30 * time.Minute)
	}
	filesJSON := entry.FilesJSON
	if filesJSON == "" {
		filesJSON = "[]"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM preview_cache WHERE expires_at <= ?`, now.Unix()); err != nil {
		return err
	}

	const upsertSQL = `
INSERT INTO preview_cache (
  slug, provider, share_title, share_state, share_state_label,
  validate_status, validate_message, files_json, created_at, expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(slug) DO UPDATE SET
  provider=excluded.provider,
  share_title=excluded.share_title,
  share_state=excluded.share_state,
  share_state_label=excluded.share_state_label,
  validate_status=excluded.validate_status,
  validate_message=excluded.validate_message,
  files_json=excluded.files_json,
  created_at=excluded.created_at,
  expires_at=excluded.expires_at`

	if _, err := tx.ExecContext(ctx, upsertSQL,
		entry.Slug, entry.Provider, entry.ShareTitle, entry.ShareState, entry.ShareStateLabel,
		entry.ValidateStatus, entry.ValidateMessage, filesJSON, created.Unix(), expires.Unix(),
	); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM preview_cache WHERE slug IN (
		SELECT slug FROM preview_cache
		ORDER BY created_at DESC, slug DESC
		LIMIT -1 OFFSET ?
	)`, maxEntries); err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) GetPreviewCache(ctx context.Context, slug string, now time.Time) (CachedPreview, bool, error) {
	if slug == "" {
		return CachedPreview{}, false, nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	var entry CachedPreview
	var createdUnix, expiresUnix int64
	err := s.db.QueryRowContext(ctx, `SELECT
		slug, provider, share_title, share_state, share_state_label,
		validate_status, validate_message, files_json, created_at, expires_at
		FROM preview_cache WHERE slug = ?`, slug).Scan(
		&entry.Slug, &entry.Provider, &entry.ShareTitle, &entry.ShareState, &entry.ShareStateLabel,
		&entry.ValidateStatus, &entry.ValidateMessage, &entry.FilesJSON,
		&createdUnix, &expiresUnix,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedPreview{}, false, nil
	}
	if err != nil {
		return CachedPreview{}, false, err
	}
	entry.CreatedAt = time.Unix(createdUnix, 0).UTC()
	entry.ExpiresAt = time.Unix(expiresUnix, 0).UTC()
	if expiresUnix <= now.Unix() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM preview_cache WHERE slug = ? AND expires_at <= ?`, slug, now.Unix())
		return CachedPreview{}, false, nil
	}
	return entry, true, nil
}

func (s *Store) DeletePreviewCache(ctx context.Context, slug string) error {
	if slug == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM preview_cache WHERE slug = ?`, slug)
	return err
}

func (s *Store) CountPreviewCache(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM preview_cache`).Scan(&count)
	return count, err
}
