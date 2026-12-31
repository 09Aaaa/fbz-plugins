package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

const (
	Pending           = "pending"
	Waiting           = "waiting_library"
	NoResource        = "no_resource"
	Manual            = "manual_required"
	Completed         = "completed"
	SubmissionPending = "submission_pending"
)

type EpisodeKey struct {
	Series  string
	Season  int
	Episode int
}

type Task struct {
	EpisodeKey
	Library  string
	TMDBID   int
	Title    string
	Year     int
	AirDate  string
	Status   string
	Cooldown time.Time
	Retries  int
}

func (s *Store) Enqueue(ctx context.Context, episodes []Task, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range episodes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO missing_episode_tasks
			(series_id,season_number,episode_number,library_id,tmdb_id,title,year,air_date,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(series_id,season_number,episode_number) DO UPDATE SET
			library_id=CASE WHEN excluded.library_id<>'' THEN excluded.library_id ELSE library_id END,
			tmdb_id=CASE WHEN excluded.tmdb_id>0 THEN excluded.tmdb_id ELSE tmdb_id END,
			title=CASE WHEN excluded.title<>'' THEN excluded.title ELSE title END,
			year=CASE WHEN excluded.year>0 THEN excluded.year ELSE year END,
			air_date=CASE WHEN excluded.air_date<>'' THEN excluded.air_date ELSE air_date END`,
			e.Series, e.Season, e.Episode, e.Library, e.TMDBID, e.Title, e.Year, e.AirDate, now.Unix()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hasActiveEpisodes(ctx context.Context, tx *sql.Tx, scope Scope, now time.Time) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT season_number,episode_number FROM missing_episode_tasks
		WHERE tmdb_id=? AND (status='submission_pending' OR (status='waiting_library' AND cooldown_until>?))`, scope.TMDBID, now.Unix())
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var season, ep int
		if err := rows.Scan(&season, &ep); err != nil {
			return false, err
		}
		if scope.Covers(season, ep) {
			return true, nil
		}
	}
	return false, rows.Err()
}

const columns = "series_id,season_number,episode_number,library_id,tmdb_id,title,year,air_date,status,cooldown_until,retries"

func (s *Store) tasks(ctx context.Context, query string, args ...any) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+" FROM missing_episode_tasks "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var task Task
		var cooldown int64
		if err := rows.Scan(&task.Series, &task.Season, &task.Episode, &task.Library, &task.TMDBID, &task.Title, &task.Year,
			&task.AirDate, &task.Status, &cooldown, &task.Retries); err != nil {
			return nil, err
		}
		task.Cooldown = time.Unix(cooldown, 0)
		out = append(out, task)
	}
	return out, rows.Err()
}

func (s *Store) Due(ctx context.Context, now time.Time, limit int) ([]Task, error) {
	return s.tasks(ctx, `WHERE status IN ('pending','no_resource','waiting_library')
		AND cooldown_until<=? ORDER BY updated_at,series_id,season_number,episode_number LIMIT ?`, now.Unix(), limit)
}

func (s *Store) Waiting(ctx context.Context, limit int) ([]Task, error) {
	return s.tasks(ctx, `WHERE status IN ('waiting_library','submission_pending') ORDER BY updated_at,series_id,season_number,episode_number LIMIT ?`, limit)
}

func (s *Store) Season(ctx context.Context, series string, season int) ([]Task, error) {
	return s.tasks(ctx, "WHERE series_id=? AND season_number=? ORDER BY episode_number", series, season)
}

func (s *Store) SetTasks(ctx context.Context, tasks []Task, status string, cooldown, now time.Time, increaseRetries bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range tasks {
		res, err := tx.ExecContext(ctx, `UPDATE missing_episode_tasks
			SET status=?,cooldown_until=?,updated_at=?,retries=retries+?
			WHERE series_id=? AND season_number=? AND episode_number=? AND status=?`,
			status, cooldown.Unix(), now.Unix(), increaseRetries, e.Series, e.Season, e.Episode, e.Status)
		if err := changed(res, err); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type Transfer struct {
	Key      string
	Series   string
	Season   int
	Episodes []int
	Tasks    []Task
}

func (s *Store) ReserveTransfer(ctx context.Context, t Transfer, now time.Time) error {
	if t.Key == "" {
		return ErrConflict
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	eps, err := json.Marshal(t.Episodes)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO transfer_marks VALUES (?,?,?,?,'pending',?) ON CONFLICT DO NOTHING`, t.Key, t.Series, t.Season, string(eps), now.Unix())
	if err := changed(res, err); err != nil {
		return err
	}
	for _, task := range t.Tasks {
		res, err := tx.ExecContext(ctx, `UPDATE missing_episode_tasks SET status='submission_pending',updated_at=? WHERE
			series_id=? AND season_number=? AND episode_number=? AND status=?
			AND status IN ('pending','waiting_library','no_resource') AND cooldown_until<=?`,
			now.Unix(), task.Series, task.Season, task.Episode, task.Status, now.Unix())
		if err := changed(res, err); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// FinishTransfer releases only no-effect reservations, keeps unknown outcomes
// pending, and commits confirmed transfers and their task states together.
func (s *Store) FinishTransfer(ctx context.Context, t Transfer, confirmed, release bool, waitingUntil, now time.Time) error {
	if !confirmed && !release {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, task := range t.Tasks {
		status, cooldown := task.Status, task.Cooldown
		if confirmed {
			status, cooldown = Waiting, waitingUntil
		}
		res, err := tx.ExecContext(ctx, `UPDATE missing_episode_tasks SET status=?,cooldown_until=?,updated_at=?
			WHERE series_id=? AND season_number=? AND episode_number=? AND status='submission_pending'`,
			status, cooldown.Unix(), now.Unix(), task.Series, task.Season, task.Episode)
		if err := changed(res, err); err != nil {
			return err
		}
	}
	var res sql.Result
	if confirmed {
		res, err = tx.ExecContext(ctx, `UPDATE transfer_marks SET status='confirmed',updated_at=? WHERE resource_key=? AND status='pending'`, now.Unix(), t.Key)
	} else {
		res, err = tx.ExecContext(ctx, `DELETE FROM transfer_marks WHERE resource_key=? AND status='pending'`, t.Key)
	}
	if err := changed(res, err); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) TransferStatus(ctx context.Context, key string) (string, error) {
	var status string
	err := s.db.QueryRowContext(ctx, "SELECT status FROM transfer_marks WHERE resource_key=?", key).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return status, err
}

func (s *Store) Summary(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT status,count(*) FROM missing_episode_tasks GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		out[status] = count
	}
	return out, rows.Err()
}
