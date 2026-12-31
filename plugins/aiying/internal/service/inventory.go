package service

import (
	"context"
	"errors"
	"strconv"

	"dev.09a.aiying/internal/fbz"
)

type inventory struct {
	movie   bool
	any     bool
	present map[int]map[int]bool
}

type inventoryReader struct {
	host      *fbz.HostAPI
	libraries []fbz.Library
	items     map[string][]fbz.Item
}

func (r *inventoryReader) load(ctx context.Context, library string) ([]fbz.Item, error) {
	if r.items == nil {
		r.items = make(map[string][]fbz.Item)
	}
	if items, ok := r.items[library]; ok {
		return items, nil
	}
	var items []fbz.Item
	seen := make(map[string]bool)
	cursor := ""
	for page := 0; page < 100; page++ {
		rows, next, err := r.host.Items(ctx, library, cursor)
		if err != nil {
			return nil, err
		}
		items = append(items, rows...)
		if next == "" {
			r.items[library] = items
			return items, nil
		}
		if seen[next] {
			return nil, errors.New("FBZ library cursor loop")
		}
		seen[next] = true
		cursor = next
	}
	return nil, errors.New("FBZ library scan exceeded page limit")
}

func (r *inventoryReader) scan(ctx context.Context, tmdb int, media, series, library string) (inventory, error) {
	result := inventory{present: make(map[int]map[int]bool)}
	if r.host == nil {
		return result, nil
	}
	if library == "" && r.libraries == nil {
		libs, err := r.host.Libraries(ctx)
		if err != nil {
			return result, err
		}
		r.libraries = libs
	}
	var ids []string
	if library != "" {
		ids = []string{library}
	} else {
		for _, lib := range r.libraries {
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
		items, err := r.load(ctx, id)
		if err != nil {
			return result, err
		}
		seriesIDs := make(map[fbz.ID]bool)
		if series != "" {
			seriesIDs[fbz.ID(series)] = true
		}
		for _, item := range items {
			if !item.Present() || item.TMDB() != tmdb || tmdb <= 0 {
				continue
			}
			switch item.Kind() {
			case "movie", "film":
				if media == "movie" {
					result.movie = true
					return result, nil
				}
			case "tv", "series", "show":
				if item.ID != "" {
					seriesIDs[item.ID] = true
				}
			}
		}
		if media != "tv" {
			continue
		}
		for _, item := range items {
			if !item.Present() {
				continue
			}
			switch item.Kind() {
			case "episode", "tv", "":
			default:
				continue
			}
			if !seriesIDs[item.SeriesID] {
				continue
			}
			season, ep, ok := item.EpisodeKey()
			if !ok {
				continue
			}
			if result.present[season] == nil {
				result.present[season] = make(map[int]bool)
			}
			result.present[season][ep] = true
			result.any = true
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
