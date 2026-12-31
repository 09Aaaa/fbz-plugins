package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/cloud115"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

type fakeSearch struct {
	rows  []aiying.Candidate
	err   error
	quota aiying.Snapshot
	calls []resources.Query
}

func (f *fakeSearch) Search(_ context.Context, _ aiying.Config, q resources.Query) ([]aiying.Candidate, error) {
	f.calls = append(f.calls, q)
	return f.rows, f.err
}
func (f *fakeSearch) Status() (aiying.Snapshot, bool) { return f.quota, false }

type fakeTransfer struct {
	prepared  []cloud115.Plan
	submitted []cloud115.Plan
	only      []int
	ok        bool
	err       error
}

func (f *fakeTransfer) Prepare(_ context.Context, p cloud115.Plan) (cloud115.Plan, error) {
	f.prepared = append(f.prepared, p)
	if p.SelectEpisodes && f.only != nil {
		p.Episodes = intersect(p.Episodes, f.only)
		if len(p.Episodes) == 0 {
			return cloud115.Plan{}, cloud115.ErrShareMissingTargetEpisodes
		}
	}
	return p, nil
}

func (f *fakeTransfer) Submit(_ context.Context, p cloud115.Plan) (bool, error) {
	f.submitted = append(f.submitted, p)
	return f.ok, f.err
}

func fixtures(t *testing.T) (*Service, *store.Store, *fakeSearch, *fakeTransfer) {
	t.Helper()
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	tg := &fakeSearch{}
	cloud := &fakeTransfer{ok: true}
	s := &Service{db: db, search: tg, cloud: func(config) (transferer, error) { return cloud, nil },
		slot: make(chan struct{}, 1), now: func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }}
	return s, db, tg, cloud
}

func validConfig() map[string]any {
	key := append([]byte{2, 149, 154, 167, 51, 1, 187}, bytes.Repeat([]byte{19}, 256)...)
	return map[string]any{"tg_api_id": 123, "tg_api_hash": "fixture", "tg_session_string": "1" + base64.RawURLEncoding.EncodeToString(key),
		"cloud115_cookie": "UID=fixture", "cloud115_target_cid": "10"}
}

func callHTTP(t *testing.T, h http.Handler, fields map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/hook", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-FBZ-Plugin-Secret", "hook-fixture")
	if _, ok := fields["hostBaseUrl"]; ok {
		r.Header.Set("X-FBZ-Plugin-Token", "host-fixture")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
		t.Fatalf("unexpected hook response %d %s %v", rec.Code, rec.Body, err)
	}
	return out
}

func requestEnvelope(id, media string, config map[string]any) map[string]any {
	return map[string]any{"handler": "requests.dispatch", "config": config, "request": map[string]any{
		"requestId": id, "tmdbId": 42, "mediaType": media, "title": "Example", "year": 2026,
	}}
}

func TestDispatchSevenOutcomesAndIdempotency(t *testing.T) {
	tests := []struct {
		want  string
		setup func(*fakeSearch, *fakeTransfer, map[string]any)
	}{
		{"configuration", func(_ *fakeSearch, _ *fakeTransfer, in map[string]any) { delete(in, "config") }},
		{"scope", func(_ *fakeSearch, _ *fakeTransfer, in map[string]any) { in["request"].(map[string]any)["tmdbId"] = -1 }},
		{"accepted", func(tg *fakeSearch, _ *fakeTransfer, _ map[string]any) {
			tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/movie"}}
		}},
		{"partial", func(tg *fakeSearch, cloud *fakeTransfer, in map[string]any) {
			r := in["request"].(map[string]any)
			r["mediaType"], r["episodeTargets"] = "tv", map[string][]int{"2": {13, 14}}
			tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/pack", Season: 2, Through: 14}}
			cloud.only = []int{13}
		}},
		{"unconfirmed", func(tg *fakeSearch, cloud *fakeTransfer, _ map[string]any) {
			tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/movie"}}
			cloud.ok, cloud.err = false, context.DeadlineExceeded
		}},
		{"rejected", func(tg *fakeSearch, _ *fakeTransfer, _ map[string]any) { tg.err = resources.NoMatch }},
		{"unauthorized", func(tg *fakeSearch, _ *fakeTransfer, _ map[string]any) { tg.err = resources.Unauthorized }},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			s, db, tg, cloud := fixtures(t)
			h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
			in := requestEnvelope("1", "movie", validConfig())
			tc.setup(tg, cloud, in)
			out := callHTTP(t, h, in)
			if out["outcome"] != tc.want {
				t.Fatal(out)
			}
			if len(cloud.submitted) > 0 {
				if out := callHTTP(t, h, in); out["outcome"] != tc.want || len(cloud.submitted) != 1 || len(tg.calls) != 1 {
					t.Fatal(out, len(cloud.submitted))
				}
			}
			if tc.want == "unconfirmed" {
				status, err := db.TransferStatus(context.Background(), "115:movie")
				if status != "pending" || err != nil {
					t.Fatal(status, err)
				}
				overlap := requestEnvelope("2", "movie", validConfig())
				if out := callHTTP(t, h, overlap); out["outcome"] != "unconfirmed" || len(tg.calls) != 1 {
					t.Fatal(out, len(tg.calls))
				}
			}
		})
	}
}

func TestReadOnlyAndDryRunKeepAllStateUntouched(t *testing.T) {
	s, db, tg, cloud := fixtures(t)
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/movie"}}
	req := requestEnvelope("1", "movie", validConfig())
	req["dryRun"] = true
	if out := callHTTP(t, h, req); out["outcome"] != "accepted" || out["dryRun"] != true {
		t.Fatal(out)
	}
	delete(req, "dryRun")
	req["request"].(map[string]any)["readOnly"] = true
	if out := callHTTP(t, h, req); out["outcome"] != "accepted" || out["readOnly"] != true {
		t.Fatal(out)
	}
	var hostWrites atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostWrites.Add(1)
		t.Error("read-only called FBZ host")
	}))
	defer server.Close()
	for _, handler := range []string{"missing.onDetected", "scheduler.onTick"} {
		out := callHTTP(t, h, map[string]any{"handler": handler, "config": validConfig(), "hostBaseUrl": server.URL,
			"request": map[string]any{"readOnly": true, "seriesId": "s", "seasonNumber": 1, "episodeNumber": 13}})
		if out["readOnly"] != true {
			t.Fatal(out)
		}
		// Async dryRun without inline config must exit before calling Host.Config.
		outNoCfg := callHTTP(t, h, map[string]any{"handler": handler, "hostBaseUrl": server.URL, "dryRun": true,
			"request": map[string]any{"seriesId": "s", "seasonNumber": 1, "episodeNumber": 13}})
		if outNoCfg["dryRun"] != true || outNoCfg["ok"] != true {
			t.Fatal(outNoCfg)
		}
	}
	if got, err := db.Summary(context.Background()); err != nil || len(got) != 0 || hostWrites.Load() != 0 ||
		len(tg.calls) != 0 || len(cloud.submitted) != 0 {
		t.Fatal(got, err)
	}
	delete(req["request"].(map[string]any), "readOnly")
	if out := callHTTP(t, h, req); out["outcome"] != "accepted" || len(cloud.submitted) != 1 {
		t.Fatal(out)
	}
}

func TestInventoryMissingAndSchedulerHooks(t *testing.T) {
	s, db, tg, cloud := fixtures(t)
	var available, withFallback atomic.Bool
	var kv, notifications atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin/config":
			if r.Header.Get("X-FBZ-Plugin-Token") != "host-fixture" {
				t.Error("missing short-term token")
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"values": validConfig()})
		case "/api/plugin/libraries":
			fmt.Fprint(w, `{"items":[{"id":"library"}]}`)
		case "/api/plugin/libraries/library/items":
			switch r.URL.Query().Get("cursor") {
			case "":
				fmt.Fprint(w, `{"items":[{"id":"s","type":"Series","tmdbId":42}],"nextCursor":"p2"}`)
			case "p2":
				if available.Load() {
					fmt.Fprint(w, `{"items":[{"id":"a","type":"Episode","seriesId":"s","seasonNumber":2,"episodeNumber":12},
						{"id":"b","type":"Episode","seriesId":"s","seasonNumber":2,"episodeNumber":13}]}`)
				} else {
					fmt.Fprint(w, `{"items":[{"id":"a","type":"Episode","seriesId":"s","seasonNumber":2,"episodeNumber":12},
						{"id":"b","type":"Episode","seriesId":"s","seasonNumber":2,"episodeNumber":13,"locationType":"Virtual"}]}`)
				}
			default:
				t.Error(r.URL)
			}
		case "/api/plugin/kv/aiying.summary":
			if r.Method != "PUT" {
				t.Error(r.Method)
			}
			kv.Add(1)
			w.WriteHeader(204)
		case "/api/plugin/notifications":
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			notifications.Add(1)
			w.WriteHeader(204)
		case "/api/admin/missing-episodes":
			if !withFallback.Load() || r.Header.Get("X-Emby-Token") != "fallback-fixture" {
				t.Error("unexpected fallback request")
			}
			fmt.Fprint(w, `{"items":[{"seriesId":"history","seriesTitle":"Another","tmdbId":9,"seasonNumber":1,"episodeNumber":1,"status":"missing"}]}`)
		default:
			t.Errorf("unexpected host call %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
	already := requestEnvelope("present", "tv", validConfig())
	already["hostBaseUrl"] = server.URL
	already["request"].(map[string]any)["episodeTargets"] = map[string][]int{"2": {12}}
	if out := callHTTP(t, h, already); out["outcome"] != "accepted" || len(tg.calls) != 0 {
		t.Fatal(out)
	}

	tg.rows = []aiying.Candidate{
		{Kind: "115", URL: "https://115.com/s/out-of-scope", Season: 2, Episodes: []int{13, 14}},
		{Kind: "115", URL: "https://115.com/s/pack", Season: 2, Through: 14},
	}
	cloud.only = []int{13}
	hook := map[string]any{"hookEvent": "media.missing_episodes.detected", "hostBaseUrl": server.URL, "source": map[string]any{
		"payload": json.RawMessage(`{"seriesId":"s","seriesTitle":"Example","tmdbId":42,"libraryId":"library","seasonNumber":2,
			"episodes":[{"episodeNumber":12,"status":"missing"},{"episodeNumber":13,"status":0},
			{"episodeNumber":14,"airDate":"2099-01-01"},{"episodeNumber":15,"status":"ignored"}]}`),
	}}
	if out := callHTTP(t, h, hook); out["queued"] != float64(2) || len(tg.calls) != 1 || !slices.Equal(tg.calls[0].Episodes, []int{13}) {
		t.Fatal(out, tg.calls)
	}
	if len(cloud.submitted) != 1 || cloud.submitted[0].ShareURL != "https://115.com/s/pack" ||
		!cloud.submitted[0].SelectEpisodes || !slices.Equal(cloud.submitted[0].Episodes, []int{13}) {
		t.Fatal(cloud.submitted)
	}
	if out := callHTTP(t, h, hook); out["queued"] != float64(2) || len(cloud.submitted) != 1 || len(tg.calls) != 1 {
		t.Fatal(out)
	}
	active := requestEnvelope("overlap", "tv", validConfig())
	active["hostBaseUrl"] = server.URL
	active["request"].(map[string]any)["episodeTargets"] = map[string][]int{"2": {13}}
	if out := callHTTP(t, h, active); out["outcome"] != "unconfirmed" {
		t.Fatal(out)
	}

	available.Store(true)
	withFallback.Store(true)
	until := s.now().Add(24 * time.Hour)
	tg.quota = aiying.Snapshot{BackoffUntil: &until, BackoffReason: resources.MonthlyQuotaExhausted}
	cfg := validConfig()
	cfg["fbz_fallback_enabled"], cfg["fbz_api_base_url"], cfg["fbz_admin_api_token"] = true, server.URL, "fallback-fixture"
	tick := map[string]any{"handler": "scheduler.onTick", "hostBaseUrl": server.URL, "config": cfg}
	for range 2 {
		if out := callHTTP(t, h, tick); out["ok"] != true {
			t.Fatal(out)
		}
	}
	tasks, err := db.Summary(context.Background())
	if err != nil || tasks[store.Completed] != 2 || tasks[store.Pending] != 1 || len(tg.calls) != 1 ||
		kv.Load() != 4 || notifications.Load() != 2 {
		t.Fatal(tasks, err, len(tg.calls), kv.Load(), notifications.Load())
	}
}

func TestTransferMarkPreventsCrossRequestDuplicates(t *testing.T) {
	s, db, tg, cloud := fixtures(t)
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/key"}}
	cloud.ok, cloud.err = false, errors.New("receipt unknown")
	if out := callHTTP(t, h, requestEnvelope("1", "movie", validConfig())); out["outcome"] != "unconfirmed" {
		t.Fatal(out)
	}
	next := requestEnvelope("2", "movie", validConfig())
	next["request"].(map[string]any)["tmdbId"] = 47
	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115cdn.com/s/key"}}
	if out := callHTTP(t, h, next); out["outcome"] != "unconfirmed" || len(cloud.submitted) != 1 {
		t.Fatal(out)
	}
	if mark, err := db.TransferStatus(context.Background(), "115:key"); mark != "pending" || err != nil {
		t.Fatal(mark, err)
	}
}

func TestRejectedTransferReleasesMarkForCorrectedRetry(t *testing.T) {
	s, _, tg, cloud := fixtures(t)
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/retry"}}
	cloud.ok, cloud.err = false, cloud115.ErrShareReceiveNotStarted
	req := requestEnvelope("1", "movie", validConfig())
	if out := callHTTP(t, h, req); out["outcome"] != "rejected" {
		t.Fatal(out)
	}
	cloud.ok, cloud.err = true, nil
	if out := callHTTP(t, h, req); out["outcome"] != "accepted" || len(cloud.submitted) != 2 {
		t.Fatal(out)
	}
}

func TestOfflineDryRunSkipsOfflineSubmissions(t *testing.T) {
	s, _, tg, cloud := fixtures(t)
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)
	tg.rows = []aiying.Candidate{{Kind: "magnet", URL: "magnet:?xt=urn:btih:" + strings.Repeat("1", 40)}}
	cfg := validConfig()
	cfg["cloud115_offline_dry_run"] = true
	if out := callHTTP(t, h, requestEnvelope("1", "movie", cfg)); out["outcome"] != "rejected" || len(cloud.submitted) != 0 {
		t.Fatal(out)
	}
}

func TestWholeSeasonSkipsSingleEpisodeAndPartialRetriesAfterCooldown(t *testing.T) {
	s, _, tg, cloud := fixtures(t)
	h := fbz.NewServer(fbz.ServerOptions{PluginSecret: "hook-fixture"}, s.Handle)

	// Whole-season TV request: single-episode S01E08 listed before S01 pack must be skipped.
	tg.rows = []aiying.Candidate{
		{Kind: "115", URL: "https://115.com/s/single-e08", Season: 1, Episodes: []int{8}},
		{Kind: "115", URL: "https://115.com/s/season1-full", Season: 1},
	}
	whole := requestEnvelope("whole-s1", "tv", validConfig())
	whole["request"].(map[string]any)["seasonNumbers"] = []int{1}
	if out := callHTTP(t, h, whole); out["outcome"] != "accepted" {
		t.Fatalf("expected accepted for whole season, got %v", out)
	}
	if len(cloud.submitted) != 1 || cloud.submitted[0].ShareURL != "https://115.com/s/season1-full" {
		t.Fatalf("expected season pack transfer only, got %+v", cloud.submitted)
	}

	// Partial request: cached during cooldown, allowed to complete missing episode after cooldown expires.
	baseNow := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	currentNow := baseNow
	s.now = func() time.Time { return currentNow }

	part := requestEnvelope("partial-tv", "tv", validConfig())
	part["idempotencyKey"] = "idem-p1"
	part["request"].(map[string]any)["tmdbId"] = 777
	part["request"].(map[string]any)["episodeTargets"] = map[string][]int{"1": {1, 2}}

	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/pack-part1", Season: 1, Through: 2}}
	cloud.only = []int{1}
	if out := callHTTP(t, h, part); out["outcome"] != "partial" {
		t.Fatalf("expected partial, got %v", out)
	}
	callsAfterFirst := len(tg.calls)

	// Within 6h cooldown with a new idempotency key: still returns cached partial without re-searching.
	currentNow = baseNow.Add(2 * time.Hour)
	part["idempotencyKey"] = "idem-p2"
	if out := callHTTP(t, h, part); out["outcome"] != "partial" || len(tg.calls) != callsAfterFirst {
		t.Fatalf("expected cached partial during cooldown, got %v calls=%d", out, len(tg.calls))
	}

	// After 6h cooldown expires: re-runs search and transfers newly available pack covering ep 2.
	currentNow = baseNow.Add(7 * time.Hour)
	part["idempotencyKey"] = "idem-p3"
	tg.rows = []aiying.Candidate{{Kind: "115", URL: "https://115.com/s/pack-part2", Season: 1, Through: 2}}
	cloud.only = []int{1, 2}
	if out := callHTTP(t, h, part); out["outcome"] != "accepted" || len(tg.calls) != callsAfterFirst+1 {
		t.Fatalf("expected expired partial to complete and return accepted, got %v calls=%d", out, len(tg.calls))
	}
}

func TestInventorySkipsMismatchedLibrariesAndStreamsLargeLibrary(t *testing.T) {
	var scannedLibs []string
	var pagesServed atomic.Int32
	const totalPages = 115 // 115 * 200 = 23,000 items (> 20,000 old limit)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin/libraries":
			fmt.Fprint(w, `{"items":[
				{"id":"lib-music","type":"music"},
				{"id":"lib-photos","type":"photos"},
				{"id":"lib-movies","type":"movies"},
				{"id":"lib-tv","type":"tvshows"},
				{"id":"lib-custom","type":"custom_mixed"}
			]}`)
		case "/api/plugin/libraries/lib-music/items",
			"/api/plugin/libraries/lib-photos/items",
			"/api/plugin/libraries/lib-movies/items":
			scannedLibs = append(scannedLibs, r.URL.Path)
			t.Errorf("should have skipped mismatched library %s for tv scan", r.URL.Path)
			fmt.Fprint(w, `{"items":[]}`)
		case "/api/plugin/libraries/lib-tv/items":
			cursor := r.URL.Query().Get("cursor")
			page := 0
			if cursor != "" {
				_, _ = fmt.Sscanf(cursor, "p%d", &page)
			}
			pagesServed.Add(1)
			var next string
			if page+1 < totalPages {
				next = fmt.Sprintf("p%d", page+1)
			}
			// Put matching Episode on page 5, and on page 110 put an Episode BEFORE its parent Series
			// (tests >20k streaming + same-page Episode-before-Series + earlier-page episode rescan!)
			var items []map[string]any
			if page == 5 {
				items = append(items, map[string]any{
					"id": "ep-target", "type": "Episode", "seriesId": "series-big",
					"seasonNumber": 1, "episodeNumber": 9,
				})
			}
			if page == 110 {
				items = append(items,
					map[string]any{
						"id": "ep-same-page-before-series", "type": "Episode", "seriesId": "series-big",
						"seasonNumber": 1, "episodeNumber": 10,
					},
					map[string]any{
						"id": "series-big", "type": "Series", "tmdbId": 5555,
					},
				)
			}
			// Pad page with unrelated items (200 items/page total)
			for len(items) < 200 {
				items = append(items, map[string]any{
					"id": fmt.Sprintf("other-%d-%d", page, len(items)), "type": "Episode",
					"seriesId": "other-series", "seasonNumber": 1, "episodeNumber": 1,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "nextCursor": next})
		case "/api/plugin/libraries/lib-custom/items":
			scannedLibs = append(scannedLibs, "lib-custom")
			fmt.Fprint(w, `{"items":[]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	host, err := fbz.NewHostAPI(server.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	reader := &inventoryReader{host: host, logger: logx.New(logx.Options{Writer: &logBuf})}
	inv, err := reader.scan(context.Background(), 5555, "tv", "", "")
	if err != nil {
		t.Fatalf("large library streaming scan failed: %v", err)
	}
	if !inv.present[1][9] || !inv.present[1][10] {
		t.Fatalf("expected S01E09 (earlier page) and S01E10 (same page before Series) to be found, got %+v", inv)
	}
	if !slices.Contains(scannedLibs, "lib-custom") {
		t.Fatalf("expected unknown/custom library type to be retained, scanned=%v", scannedLibs)
	}
	if pagesServed.Load() < totalPages {
		t.Fatalf("expected at least %d pages streamed, got %d", totalPages, pagesServed.Load())
	}
}

func TestInventoryEpisodeBeforeSeriesOnSinglePage(t *testing.T) {
	var pageCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin/libraries":
			fmt.Fprint(w, `{"items":[{"id":"lib-single","type":"tvshows"}]}`)
		case "/api/plugin/libraries/lib-single/items":
			pageCalls.Add(1)
			// Page 0 (single-page library): Episodes precede their parent Series item.
			fmt.Fprint(w, `{"items":[
				{"id":"ep3","type":"Episode","seriesId":"series-p0","seasonNumber":1,"episodeNumber":3},
				{"id":"ep4","type":"Episode","seriesId":"series-p0","seasonNumber":1,"episodeNumber":4},
				{"id":"series-p0","type":"Series","tmdbId":6666}
			]}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()

	host, err := fbz.NewHostAPI(server.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	reader := &inventoryReader{host: host}
	inv, err := reader.scan(context.Background(), 6666, "tv", "", "")
	if err != nil {
		t.Fatalf("single-page scan failed: %v", err)
	}
	if !inv.any || !inv.present[1][3] || !inv.present[1][4] {
		t.Fatalf("expected S01E03 and S01E04 to be found on page 0 before Series, got %+v", inv)
	}
	if pageCalls.Load() != 1 {
		t.Fatalf("expected single page fetch with no Pass 2 rescan, got %d", pageCalls.Load())
	}
}
