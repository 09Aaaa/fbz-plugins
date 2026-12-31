package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type Scope struct {
	TMDBID    int
	MediaType string
	// A nil map covers all seasons. A nil slice covers its entire season.
	Seasons map[int][]int
}

func (s Scope) Covers(season, episode int) bool {
	episodes, ok := s.Seasons[season]
	return len(s.Seasons) == 0 || (ok && (len(episodes) == 0 || slices.Contains(episodes, episode)))
}

func overlap(a, b Scope) bool {
	if a.TMDBID != b.TMDBID || a.MediaType != b.MediaType {
		return false
	}
	if len(a.Seasons) == 0 || len(b.Seasons) == 0 {
		return true
	}
	for season, eps := range a.Seasons {
		other, ok := b.Seasons[season]
		if !ok {
			continue
		}
		if len(eps) == 0 || len(other) == 0 {
			return true
		}
		for _, ep := range eps {
			if slices.Contains(other, ep) {
				return true
			}
		}
	}
	return false
}

type Dispatch struct {
	Status         string
	Response       json.RawMessage
	ActiveUntil    int64
	IdempotencyKey string
}

func reusable(state Dispatch, idempotencyKey string, now time.Time) bool {
	switch state.Status {
	case "accepted", "processing", "unconfirmed":
		return true
	case "partial":
		return state.ActiveUntil > now.Unix() ||
			(idempotencyKey != "" && state.IdempotencyKey != "" && state.IdempotencyKey == idempotencyKey)
	}
	return false
}

func findDispatch(ctx context.Context, tx *sql.Tx, id string) (Dispatch, error) {
	var state Dispatch
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT status,response,active_until,idempotency_key FROM request_dispatches WHERE request_id=?`, id).
		Scan(&state.Status, &raw, &state.ActiveUntil, &state.IdempotencyKey)
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, nil
	}
	state.Response = json.RawMessage(raw)
	return state, err
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func hasActiveDispatch(ctx context.Context, db queryer, id string, scope Scope, now time.Time) (bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT scope FROM request_dispatches WHERE request_id<>? AND tmdb_id=? AND media_type=?
		AND (status IN ('processing','unconfirmed') OR (status IN ('accepted','partial') AND active_until>?))`,
		id, scope.TMDBID, scope.MediaType, now.Unix())
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var other Scope
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		if err := json.Unmarshal([]byte(raw), &other); err != nil {
			return false, err
		}
		if overlap(scope, other) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) ActiveDispatch(ctx context.Context, scope Scope, now time.Time) (bool, error) {
	return hasActiveDispatch(ctx, s.db, "", scope, now)
}

// BeginDispatch checks and reserves a dispatch under the same SQLite write lock.
func (s *Store) BeginDispatch(ctx context.Context, id, idempotencyKey string, scope Scope, now time.Time) (state Dispatch, blocked bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return state, false, err
	}
	defer tx.Rollback()
	state, err = findDispatch(ctx, tx, id)
	if err != nil || reusable(state, idempotencyKey, now) {
		return state, false, err
	}
	blocked, err = hasActiveDispatch(ctx, tx, id, scope, now)
	if err != nil || blocked {
		return state, blocked, err
	}
	if scope.MediaType == "tv" {
		blocked, err = hasActiveEpisodes(ctx, tx, scope, now)
		if err != nil || blocked {
			return state, blocked, err
		}
	}
	data, err := json.Marshal(scope)
	if err != nil {
		return state, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO request_dispatches(request_id,idempotency_key,tmdb_id,media_type,scope,status,updated_at)
		VALUES (?,?,?,?,?,'processing',?) ON CONFLICT(request_id) DO UPDATE SET idempotency_key=excluded.idempotency_key,
		tmdb_id=excluded.tmdb_id,media_type=excluded.media_type,scope=excluded.scope,status='processing',response='',active_until=0,updated_at=excluded.updated_at`,
		id, idempotencyKey, scope.TMDBID, scope.MediaType, string(data), now.Unix())
	if err != nil {
		return state, false, err
	}
	return Dispatch{}, false, tx.Commit()
}

func (s *Store) FinishDispatch(ctx context.Context, id, status string, response any, activeUntil, now time.Time) error {
	raw, err := json.Marshal(response)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE request_dispatches SET status=?,response=?,active_until=?,updated_at=?
		WHERE request_id=? AND status='processing'`, status, string(raw), activeUntil.Unix(), now.Unix(), id)
	return changed(res, err)
}

var ErrConflict = errors.New("state reservation conflict")

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrConflict
	}
	return nil
}
