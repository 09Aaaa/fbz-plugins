package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"dev.09a.aiying/internal/aiying"
	_ "modernc.org/sqlite"
)

type Store struct {
	db        *sql.DB
	lock      *os.File
	closeOnce sync.Once
	closeErr  error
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
	if _, err := db.Exec(`ALTER TABLE request_dispatches ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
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
CREATE TABLE IF NOT EXISTS request_dispatches (
  request_id TEXT PRIMARY KEY,
  idempotency_key TEXT NOT NULL DEFAULT '',
  tmdb_id INTEGER NOT NULL,
  media_type TEXT NOT NULL,
  scope TEXT NOT NULL,
  status TEXT NOT NULL,
  response TEXT NOT NULL DEFAULT '',
  active_until INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS dispatch_media ON request_dispatches(tmdb_id,media_type,status);
CREATE TABLE IF NOT EXISTS missing_episode_tasks (
  series_id TEXT NOT NULL,
  season_number INTEGER NOT NULL,
  episode_number INTEGER NOT NULL,
  library_id TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL,
  title TEXT NOT NULL,
  year INTEGER NOT NULL,
  air_date TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  cooldown_until INTEGER NOT NULL DEFAULT 0,
  retries INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY(series_id,season_number,episode_number)
);
CREATE INDEX IF NOT EXISTS missing_due ON missing_episode_tasks(status,cooldown_until,updated_at);
CREATE INDEX IF NOT EXISTS missing_media ON missing_episode_tasks(tmdb_id,season_number,status);
CREATE TABLE IF NOT EXISTS transfer_marks (
  resource_key TEXT PRIMARY KEY,
  series_id TEXT NOT NULL,
  season_number INTEGER NOT NULL,
  episodes TEXT NOT NULL,
  status TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS fallback_sweep (
  id INTEGER PRIMARY KEY CHECK (id=1),
  cursor TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS limit_notices (
  reason TEXT NOT NULL,
  until_time INTEGER NOT NULL,
  PRIMARY KEY(reason,until_time)
);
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

func (s *Store) RecoverDispatches(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE request_dispatches SET status='unconfirmed',updated_at=?
		WHERE status='processing'`, now.Unix())
	return err
}

func (s *Store) ClaimNotice(ctx context.Context, reason string, until, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM limit_notices WHERE until_time<=?`, now.Unix()); err != nil {
		return false, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO limit_notices VALUES (?,?) ON CONFLICT DO NOTHING`, reason, until.Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, tx.Commit()
}

func (s *Store) FallbackCursor(ctx context.Context) (string, error) {
	var cursor string
	err := s.db.QueryRowContext(ctx, "SELECT cursor FROM fallback_sweep WHERE id=1").Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return cursor, err
}

func (s *Store) SaveFallbackCursor(ctx context.Context, cursor string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO fallback_sweep VALUES (1,?) ON CONFLICT(id) DO UPDATE SET cursor=excluded.cursor`, cursor)
	return err
}
