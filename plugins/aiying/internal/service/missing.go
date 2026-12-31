package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"dev.09a.aiying/internal/cloud115"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

var shanghai = time.FixedZone("Asia/Shanghai", 8*3600)

type seasonKey struct {
	series string
	number int
}

func parseMissing(raw json.RawMessage) ([]fbz.MissingEpisode, error) {
	var rows []fbz.MissingEpisode
	var visit func(json.RawMessage, fbz.MissingEpisode, int) error
	visit = func(raw json.RawMessage, defaults fbz.MissingEpisode, depth int) error {
		value := bytes.TrimSpace(raw)
		if len(value) == 0 || depth > 4 || len(rows) >= 1000 {
			return errors.New("invalid missing event scope")
		}
		switch value[0] {
		case '[':
			var children []json.RawMessage
			if err := json.Unmarshal(value, &children); err != nil {
				return err
			}
			for _, child := range children {
				if err := visit(child, defaults, depth+1); err != nil {
					return err
				}
			}
		case '{':
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(value, &fields); err != nil {
				return err
			}
			row := defaults
			if err := json.Unmarshal(value, &row); err != nil {
				return err
			}
			for _, key := range []string{"episodes", "items", "missingEpisodes", "episodeNumbers"} {
				if batch, ok := fields[key]; ok {
					return visit(batch, row, depth+1)
				}
			}
			rows = append(rows, row)
		default:
			row := defaults
			if err := json.Unmarshal(value, &row.Episode); err != nil {
				return err
			}
			rows = append(rows, row)
		}
		return nil
	}
	err := visit(raw, fbz.MissingEpisode{}, 0)
	return rows, err
}

func aired(date string, now time.Time) bool {
	if date == "" {
		return true
	}
	if timestamp, err := time.Parse(time.RFC3339, date); err == nil {
		return !timestamp.After(now)
	}
	dated, err := time.ParseInLocation(time.DateOnly, date, shanghai)
	return err == nil && !dated.After(now)
}

func missingStatus(status fbz.ID) bool {
	return status == "" || status == "0" || strings.EqualFold(string(status), "missing")
}

func (s *Service) enqueue(ctx context.Context, reader *inventoryReader, rows []fbz.MissingEpisode) ([]store.Task, error) {
	now := s.now()
	tasks := make([]store.Task, 0, len(rows))
	seen := make(map[store.EpisodeKey]bool)
	enriched := make(map[fbz.ID]fbz.MissingEpisode)
	for _, row := range rows {
		if row.SeriesID == "" || len(row.SeriesID) > 256 || row.Season == nil || *row.Season < 0 || *row.Season > 9999 ||
			row.Episode < 1 || row.Episode > 9999 || !missingStatus(row.Status) || !aired(row.AirDate, now) {
			continue
		}
		key := store.EpisodeKey{Series: string(row.SeriesID), Season: *row.Season, Episode: row.Episode}
		if seen[key] {
			continue
		}
		seen[key] = true
		if row.TMDBID == "" || row.SeriesTitle == "" {
			if value, ok := enriched[row.SeriesID]; ok {
				row.TMDBID, row.SeriesTitle = value.TMDBID, value.SeriesTitle
			} else {
				if err := reader.enrich(ctx, &row); err != nil {
					s.log(slog.LevelWarn, "FBZ 缺集缺少剧集资料，保留任务待后续核对")
				}
				enriched[row.SeriesID] = row
			}
		}
		tmdb, _ := strconv.ParseInt(string(row.TMDBID), 10, 32)
		tasks = append(tasks, store.Task{EpisodeKey: key, Library: string(row.LibraryID), TMDBID: int(tmdb), Title: row.SeriesTitle,
			Year: row.Year, AirDate: row.AirDate})
	}
	if len(tasks) > 0 {
		if err := s.db.Enqueue(ctx, tasks, now); err != nil {
			return nil, err
		}
	}
	return tasks, nil
}

func (s *Service) onMissing(ctx context.Context, in fbz.Invocation, cfg config) (any, error) {
	rows, err := parseMissing(in.Payload)
	if err != nil {
		return map[string]any{"ok": true, "outcome": "scope"}, nil
	}
	reader := &inventoryReader{host: in.Host, logger: s.logger}
	tasks, err := s.enqueue(ctx, reader, rows)
	if err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return map[string]any{"ok": true, "queued": 0}, nil
	}

	// Persist the whole event before competing with synchronous dispatch.
	unlock, ok := s.take(ctx)
	if !ok {
		return map[string]any{"ok": true, "queued": len(tasks)}, nil
	}
	defer unlock()
	if cfg.validate() == nil {
		if err := s.runMissing(ctx, reader, cfg, tasks); err != nil {
			return nil, err
		}
	}
	if ctx.Err() == nil {
		if _, err := s.publish(ctx, in.Host); err != nil {
			return nil, err
		}
	}
	return map[string]any{"ok": true, "queued": len(tasks)}, nil
}

func (s *Service) onTick(ctx context.Context, in fbz.Invocation, cfg config) (any, error) {
	unlock, ok := s.take(ctx)
	if !ok {
		return nil, ctx.Err()
	}
	defer unlock()
	if err := s.db.RecoverDispatches(ctx, s.now()); err != nil {
		return nil, err
	}
	reader := &inventoryReader{host: in.Host, logger: s.logger}
	if err := s.reconcile(ctx, reader); err != nil {
		return nil, err
	}
	if cfg.Fallback && cfg.FallbackURL != "" && cfg.FallbackToken != "" && ctx.Err() == nil {
		if err := s.pullFallback(ctx, reader, cfg); err != nil {
			s.log(slog.LevelWarn, "FBZ 历史缺集拉取失败")
		}
	}
	if cfg.validate() == nil && ctx.Err() == nil {
		tasks, err := s.db.Due(ctx, s.now(), 150)
		if err != nil {
			return nil, err
		}
		if err := s.runMissing(ctx, reader, cfg, tasks); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	summary, err := s.publish(ctx, in.Host)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "summary": summary}, nil
}

func (s *Service) pullFallback(ctx context.Context, reader *inventoryReader, cfg config) error {
	api, err := fbz.NewFallbackAPI(cfg.FallbackURL, cfg.FallbackToken)
	if err != nil {
		return err
	}
	pullCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	cursor, err := s.db.FallbackCursor(pullCtx)
	if err != nil {
		return err
	}
	seen := map[string]bool{cursor: true}
	for page := 0; page < 5; page++ {
		rows, next, err := api.Missing(pullCtx, cursor)
		if err != nil {
			return err
		}
		if _, err := s.enqueue(pullCtx, reader, rows); err != nil {
			return err
		}
		if next != "" && seen[next] {
			_ = s.db.SaveFallbackCursor(pullCtx, "")
			return errors.New("FBZ fallback cursor loop")
		}
		if err := s.db.SaveFallbackCursor(pullCtx, next); err != nil {
			return err
		}
		if next == "" {
			return nil
		}
		seen[next] = true
		cursor = next
	}
	return nil
}

func (s *Service) reconcile(ctx context.Context, reader *inventoryReader) error {
	if reader.host == nil {
		return nil
	}
	rows, err := s.db.Waiting(ctx, 100)
	if err != nil {
		return err
	}
	var completed []store.Task
	for _, group := range groups(rows) {
		if ctx.Err() != nil {
			break
		}
		item := group[0]
		inv, err := reader.scan(ctx, item.TMDBID, "tv", item.Series, item.Library)
		if err != nil {
			continue
		}
		for _, task := range group {
			if inv.present[task.Season][task.Episode] {
				completed = append(completed, task)
			}
		}
	}
	if len(completed) == 0 {
		return nil
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	return s.db.SetTasks(save, completed, store.Completed, time.Time{}, s.now(), false)
}

func groups(tasks []store.Task) [][]store.Task {
	index := make(map[seasonKey]int)
	var out [][]store.Task
	for _, task := range tasks {
		key := seasonKey{task.Series, task.Season}
		pos, exists := index[key]
		if !exists {
			pos = len(out)
			index[key] = pos
			out = append(out, nil)
		}
		out[pos] = append(out[pos], task)
	}
	return out
}

func (s *Service) runMissing(ctx context.Context, reader *inventoryReader, cfg config, seeds []store.Task) error {
	confirmedCount := 0
	for _, group := range groups(seeds) {
		if ctx.Err() != nil {
			break
		}
		// A quota lock does not prevent the separate scheduler inventory reconciliation.
		if snapshot, _ := s.search.Status(); snapshot.BackoffUntil != nil && snapshot.BackoffUntil.After(s.now()) {
			s.alertLimit(ctx, reader.host, cfg, snapshot.BackoffReason)
			break
		}
		item := group[0]
		season, err := s.db.Season(ctx, item.Series, item.Season)
		if err != nil {
			return err
		}
		if len(season) == 0 {
			continue
		}
		item = season[0]
		if item.TMDBID <= 0 && item.Title == "" {
			continue
		}
		inv, err := reader.scan(ctx, item.TMDBID, "tv", item.Series, item.Library)
		if err != nil {
			continue
		}
		var ready, completed []store.Task
		want := make(map[int]bool)
		now := s.now()
		for _, task := range season {
			if inv.present[task.Season][task.Episode] {
				if task.Status != store.Completed {
					completed = append(completed, task)
				}
				continue
			}
			if task.Cooldown.After(now) || !aired(task.AirDate, now) || len(ready) >= 60 {
				continue
			}
			switch task.Status {
			case store.Pending, store.NoResource:
			case store.Waiting:
				if reader.host == nil {
					continue
				}
			default:
				continue
			}
			ready = append(ready, task)
			want[task.Episode] = true
		}
		if len(completed) > 0 {
			if err := s.db.SetTasks(ctx, completed, store.Completed, time.Time{}, now, false); err != nil {
				return err
			}
		}
		if len(ready) == 0 {
			continue
		}
		episodes := slices.Sorted(maps.Keys(want))
		if item.TMDBID > 0 {
			scope := store.Scope{TMDBID: item.TMDBID, MediaType: "tv", Seasons: map[int][]int{item.Season: episodes}}
			active, err := s.db.ActiveDispatch(ctx, scope, now)
			if err != nil {
				return err
			}
			if active {
				continue
			}
		}
		q := resources.Query{Title: item.Title, MediaType: "tv", TMDBID: item.TMDBID, Year: item.Year, SeriesID: item.Series,
			Season: item.Season, SeasonSpecified: true, Episodes: episodes}
		moved, err, internal := s.fill(ctx, cfg, q, ready, true)
		if internal != nil {
			return internal
		}
		confirmedCount += len(moved.covered)
		if resources.Reason(err).IsThrottle() {
			s.alertLimit(ctx, reader.host, cfg, err)
			break
		}
		if moved.uncertain || resources.Reason(err) == resources.Unauthorized || errors.Is(err, cloud115.ErrRiskControl) ||
			errors.Is(err, cloud115.ErrOfflineQuotaExhausted) || ctx.Err() != nil {
			break
		}
		if err == nil || resources.Reason(err) == resources.NoMatch {
			if err := s.delayMissing(ctx, cfg, ready, moved.covered); err != nil {
				return err
			}
		}
	}
	if confirmedCount > 0 && ctx.Err() == nil {
		s.notify(ctx, reader.host, cfg, "爱影缺集已提交", fmt.Sprintf("已提交 %d 集至 115，等待媒体库入库", confirmedCount))
	}
	return nil
}

func (s *Service) delayMissing(ctx context.Context, cfg config, ready []store.Task, covered []int) error {
	now := s.now()
	for _, task := range ready {
		if slices.Contains(covered, task.Episode) {
			continue
		}
		status := store.NoResource
		hours := cfg.Ended
		if task.Retries+1 >= cfg.MaxRetries {
			status = store.Manual
		}
		if task.AirDate != "" && !aired(task.AirDate, now.AddDate(0, 0, -14)) {
			hours = cfg.Airing
		}
		if err := s.db.SetTasks(ctx, []store.Task{task}, status, now.Add(time.Duration(hours)*time.Hour), now, true); err != nil {
			return err
		}
	}
	return nil
}
