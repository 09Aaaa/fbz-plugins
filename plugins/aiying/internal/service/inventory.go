package service

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
)

const maxInventoryPages = 2000

type inventory struct {
	movie   bool
	any     bool
	present map[int]map[int]bool
}

type inventoryReader struct {
	host      *fbz.HostAPI
	logger    *logx.Logger
	libraries []fbz.Library
}

func (r *inventoryReader) warn(ctx context.Context, key, msg string, args ...any) {
	if r.logger != nil {
		r.logger.WarnRateLimited(ctx, key, msg, args...)
	}
}

func libraryMatchesMedia(libType, media string) bool {
	t := strings.ToLower(strings.TrimSpace(libType))
	switch t {
	case "", "mixed", "all", "video", "videos":
		return true
	case "music", "audio", "audiobook", "audiobooks", "book", "books", "photo", "photos",
		"image", "images", "podcast", "podcasts", "musicvideo", "musicvideos", "music_videos",
		"homevideos", "home_videos", "boxsets", "playlists", "livetv":
		return false
	case "movie", "movies", "film", "films":
		return media != "tv"
	case "tv", "tvshow", "tvshows", "tv_show", "tv_shows", "tv-show", "tv-shows", "series", "show", "shows":
		return media != "movie"
	default:
		return true
	}
}

func (r *inventoryReader) streamLibrary(ctx context.Context, library string, maxPages int, visit func(page int, rows []fbz.Item) (stop bool)) error {
	if maxPages <= 0 {
		maxPages = maxInventoryPages
	}
	seen := make(map[string]bool)
	cursor := ""
	for page := 0; page < maxPages; page++ {
		rows, next, err := r.host.Items(ctx, library, cursor)
		if err != nil {
			r.warn(ctx, "fbz_inventory_scan_failed:"+library, "FBZ 媒体库分页扫描失败", "library_id", library, "page", page, "err", err)
			return err
		}
		if visit(page, rows) {
			return nil
		}
		if next == "" {
			return nil
		}
		if seen[next] {
			err := errors.New("FBZ library cursor loop")
			r.warn(ctx, "fbz_inventory_cursor_loop:"+library, "FBZ 媒体库分页游标循环", "library_id", library, "page", page)
			return err
		}
		seen[next] = true
		cursor = next
	}
	err := errors.New("FBZ library scan exceeded page limit")
	r.warn(ctx, "fbz_inventory_scan_truncated:"+library, "FBZ 媒体库扫描超过最大页数上限", "library_id", library, "max_pages", maxPages)
	return err
}

func recordEpisode(result *inventory, item fbz.Item) {
	season, ep, ok := item.EpisodeKey()
	if !ok {
		return
	}
	if result.present[season] == nil {
		result.present[season] = make(map[int]bool)
	}
	result.present[season][ep] = true
	result.any = true
}

func isEpisodeKind(kind string) bool {
	switch kind {
	case "episode", "tv", "":
		return true
	default:
		return false
	}
}

func (r *inventoryReader) scan(ctx context.Context, tmdb int, media, series, library string) (inventory, error) {
	result := inventory{present: make(map[int]map[int]bool)}
	if r.host == nil {
		return result, nil
	}
	if library == "" && r.libraries == nil {
		libs, err := r.host.Libraries(ctx)
		if err != nil {
			r.warn(ctx, "fbz_inventory_libraries_failed", "FBZ 媒体库列表拉取失败", "err", err)
			return result, err
		}
		r.libraries = libs
	}
	var ids []string
	if library != "" {
		ids = []string{library}
	} else {
		for _, lib := range r.libraries {
			if !libraryMatchesMedia(lib.Type, media) {
				continue
			}
			id := lib.ID
			if id == "" {
				id = lib.LibraryID
			}
			if id == "" {
				return result, errors.New("FBZ library ID absent")
			}
			ids = append(ids, string(id))
		}
	}
	for _, id := range ids {
		seriesIDs := make(map[fbz.ID]bool)
		if series != "" {
			seriesIDs[fbz.ID(series)] = true
		}
		lastNewSeriesPage := -1
		err := r.streamLibrary(ctx, id, maxInventoryPages, func(page int, rows []fbz.Item) bool {
			for _, item := range rows {
				if !item.Present() || tmdb <= 0 || item.TMDB() != tmdb {
					continue
				}
				switch item.Kind() {
				case "movie", "film":
					if media == "movie" {
						result.movie = true
						return true
					}
				case "tv", "series", "show":
					if item.ID != "" && !seriesIDs[item.ID] {
						seriesIDs[item.ID] = true
						if page > lastNewSeriesPage {
							lastNewSeriesPage = page
						}
					}
				}
			}
			if media == "tv" && len(seriesIDs) > 0 {
				for _, item := range rows {
					if item.Present() && isEpisodeKind(item.Kind()) && seriesIDs[item.SeriesID] {
						recordEpisode(&result, item)
					}
				}
			}
			return false
		})
		if err != nil {
			return result, err
		}
		if result.movie {
			return result, nil
		}
		// If a matching Series appeared after page 0, rescan only the earlier pages
		// in streaming mode so episodes ordered before their Series item are never missed
		// while keeping memory O(matched episodes) instead of O(library size).
		if media == "tv" && lastNewSeriesPage > 0 {
			err := r.streamLibrary(ctx, id, lastNewSeriesPage, func(page int, rows []fbz.Item) bool {
				for _, item := range rows {
					if !item.Present() || !isEpisodeKind(item.Kind()) {
						continue
					}
					if seriesIDs[item.SeriesID] {
						recordEpisode(&result, item)
					}
				}
				return page+1 >= lastNewSeriesPage
			})
			if err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

func (r *inventoryReader) enrich(ctx context.Context, task *fbz.MissingEpisode) error {
	if r.host == nil || (task.TMDBID != "" && task.SeriesTitle != "") {
		return nil
	}
	data, err := r.host.Item(ctx, string(task.SeriesID))
	if err != nil {
		return err
	}
	if data.ID != task.SeriesID || (data.Kind() != "series" && data.Kind() != "tv" && data.Kind() != "show") {
		return errors.New("FBZ series identity mismatch")
	}
	if task.SeriesTitle == "" {
		task.SeriesTitle = data.Title
		if task.SeriesTitle == "" {
			task.SeriesTitle = data.Name
		}
	}
	if task.TMDBID == "" && data.TMDB() > 0 {
		task.TMDBID = fbz.ID(strconv.Itoa(data.TMDB()))
	}
	return nil
}
