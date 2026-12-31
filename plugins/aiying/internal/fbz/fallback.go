package fbz

import (
	"context"
	"net/http"
	"net/url"
)

type MissingEpisode struct {
	SeriesID    ID     `json:"seriesId"`
	SeriesTitle string `json:"seriesTitle"`
	Season      *int   `json:"seasonNumber"`
	Episode     int    `json:"episodeNumber"`
	AirDate     string `json:"airDate"`
	Status      ID     `json:"status"`
	TMDBID      ID     `json:"tmdbId"`
	LibraryID   ID     `json:"libraryId"`
	Year        int    `json:"year"`
}

type FallbackAPI struct{ api }

func NewFallbackAPI(base, token string) (*FallbackAPI, error) {
	a, err := newAPI(base, token, "X-Emby-Token", true)
	if err != nil {
		return nil, err
	}
	return &FallbackAPI{api: a}, nil
}

func (f *FallbackAPI) Missing(ctx context.Context, cursor string) ([]MissingEpisode, string, error) {
	query := url.Values{"status": {"missing"}, "limit": {"200"}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var result page[MissingEpisode]
	err := f.json(ctx, http.MethodGet, "/api/admin/missing-episodes?"+query.Encode(), nil, &result)
	return result.Items, result.Next, err
}
