package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/store"
)

type fakeSearcher struct {
	results  []aiying.Candidate
	err      error
	snapshot aiying.Snapshot
	calls    int
	lastCfg  aiying.Config
	lastQ    resources.Query
}

func (f *fakeSearcher) Search(_ context.Context, cfg aiying.Config, q resources.Query) ([]aiying.Candidate, error) {
	f.calls++
	f.lastCfg = cfg
	f.lastQ = q
	return f.results, f.err
}

func (f *fakeSearcher) Status() (aiying.Snapshot, bool) {
	return f.snapshot, false
}

func validTelethonSession() string {
	key := bytes.Repeat([]byte{0x42}, 256)
	raw := append([]byte{2}, net.ParseIP("192.0.2.10").To4()...)
	raw = append(raw, 1, 187) // port 443
	raw = append(raw, key...)
	return "1" + base64.URLEncoding.EncodeToString(raw)
}

func validConfigMap(overrides map[string]any) map[string]json.RawMessage {
	base := map[string]any{
		"tg_api_id":              123456,
		"tg_api_hash":            "0123456789abcdef0123456789abcdef",
		"tg_session_string":      validTelethonSession(),
		"bot_username":           "ayclub_bot",
		"search_timeout_seconds": 27,
		"max_pages":              3,
		"min_interval_seconds":   5,
		"enable_magnet":          true,
		"_proxyUrl":              "http://127.0.0.1:7890",
	}
	for k, v := range overrides {
		if v == nil {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	out := make(map[string]json.RawMessage, len(base))
	for k, v := range base {
		raw, _ := json.Marshal(v)
		out[k] = raw
	}
	return out
}

func newTestService(t *testing.T, search searcher) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := &Service{
		db:     db,
		search: search,
		now:    func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) },
	}
	return svc, dir
}

func invokeJSON(t *testing.T, svc *Service, cfg map[string]json.RawMessage, body any, dryRun, readOnly bool) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := svc.Handle(context.Background(), fbz.Invocation{
		Handler:  "aiying.action",
		Event:    "resource.source.action",
		Payload:  raw,
		Config:   cfg,
		DryRun:   dryRun,
		ReadOnly: readOnly,
	})
	if err != nil {
		t.Fatalf("Handle returned unexpected error: %v", err)
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestActorAuthorizationAndAuthActions(t *testing.T) {
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)

	// Missing actor -> unauthorized
	missingActor := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "auth_status",
	}, false, false)
	if missingActor["ok"] != false || missingActor["errorCode"] != "unauthorized" {
		t.Fatalf("expected unauthorized for missing actor, got %+v", missingActor)
	}

	// auth_status when unconfigured -> unbound
	unbound := invokeJSON(t, svc, map[string]json.RawMessage{}, map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	if unbound["ok"] != true {
		t.Fatalf("expected ok=true for unbound auth_status, got %+v", unbound)
	}
	data := unbound["data"].(map[string]any)
	if data["bound"] != false || data["connected"] != false || data["status"] != "unbound" {
		t.Fatalf("unexpected unbound data: %+v", data)
	}

	// auth_status when configured (points null)
	bound := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"userId": 42},
	}, false, false)
	data = bound["data"].(map[string]any)
	if data["bridgeReady"] != true || data["connected"] != true || data["bound"] != true || data["status"] != "active" {
		t.Fatalf("unexpected active auth_status: %+v", data)
	}
	profile := data["profile"].(map[string]any)
	if profile["id"] != "aiying-tg" || profile["username"] != "@ayclub_bot" || profile["nickname"] != "爱影 (@ayclub_bot)" || profile["points"] != nil {
		t.Fatalf("unexpected profile: %+v", profile)
	}

	// auth_status with monthly quota lock + remaining points
	rem := 0
	until := time.Date(2026, 8, 1, 0, 5, 0, 0, chinaTZ)
	fs.snapshot = aiying.Snapshot{
		Day:           "2026-07-01",
		Queries:       30,
		Remaining:     &rem,
		BackoffUntil:  &until,
		BackoffReason: resources.MonthlyQuotaExhausted,
	}
	locked := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	lData := locked["data"].(map[string]any)
	lProfile := lData["profile"].(map[string]any)
	if !strings.Contains(lProfile["nickname"].(string), "本月次数已用尽") || lProfile["points"] != float64(0) {
		t.Fatalf("expected monthly lock hint and points=0, got %+v", lProfile)
	}

	// me returns matching summary without secrets
	me := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "me",
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	meRaw, _ := json.Marshal(me)
	if me["ok"] != true || strings.Contains(string(meRaw), "0123456789abcdef") || strings.Contains(string(meRaw), "1BvX") {
		t.Fatalf("unexpected me response or credential leak: %s", meRaw)
	}

	// checkin
	checkin := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "checkin",
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	if checkin["ok"] != true || checkin["data"].(map[string]any)["message"] != "爱影渠道免签到，搜索免费（受月度次数限制）" {
		t.Fatalf("unexpected checkin: %+v", checkin)
	}

	// auth_start / auth_poll / auth_revoke -> unsupported_action
	for _, act := range []string{"auth_start", "auth_poll", "auth_revoke"} {
		res := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
			"action": act,
			"actor":  map[string]any{"fbzUserId": "u-1"},
		}, false, false)
		if res["ok"] != false || res["errorCode"] != "unsupported_action" {
			t.Fatalf("%s expected unsupported_action, got %+v", act, res)
		}
	}
}

func TestSearchTaggingRankingProxyDryRunAndQuotaErrors(t *testing.T) {
	ed2kMulti := strings.Join([]string{
		"ed2k://|file|Three.Body.S01E01.1080p.mkv|1073741824|0123456789abcdef0123456789abcdef|/",
		"ed2k://|file|Three.Body.S01E03.1080p.mkv|2147483648|fedcba9876543210fedcba9876543210|/",
		"ed2k://|file|Three.Body.S01E05.1080p.mkv|1073741824|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/",
	}, "\n")
	fs := &fakeSearcher{
		results: []aiying.Candidate{
			{
				Title:   "三体 S01 全集 1080p",
				URL:     "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
				Kind:    "magnet",
				Size:    "18 GB",
				Season:  1,
				RawText: "三体 S01 全集 1080p WEBRip",
			},
			{
				Title:    "三体 S01 电驴 (3 个文件)",
				URL:      ed2kMulti,
				Kind:     "ed2k",
				Size:     "4.00 GB",
				Season:   1,
				Episodes: []int{1, 3, 5},
				RawText:  "三体 S01 1080p WEB-DL 中字",
			},
			{
				Title:   "三体 S01 1080p 普通版",
				URL:     "https://115.com/s/low115",
				Kind:    "115",
				Size:    "20 GB",
				Season:  1,
				RawText: "三体 S01 1080p",
			},
			{
				Title:    "三体 S01 更至14集 4K 杜比视界 REMUX Atmos 国粤双语 简繁 特效 内封",
				URL:      "https://115cdn.com/s/top115",
				Password: "ab12",
				Kind:     "115",
				Size:     "88.5 GB",
				Season:   1,
				Through:  14,
				RawText:  "三体 S01 更至14集 4K 杜比视界 REMUX Atmos 国粤双语 简繁 特效 内封",
			},
			{
				Title:    "三体 S01 1080p 同分第二条",
				URL:      "https://115.com/s/low115b",
				Kind:     "115",
				Size:     "21 GB",
				Season:   1,
				RawText:  "三体 S01 1080p",
			},
		},
	}
	svc, dir := newTestService(t, fs)

	// 1. Invalid arguments
	bad := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "anime", "tmdbId": 108545},
	}, false, false)
	if bad["ok"] != false || bad["errorCode"] != "invalid_argument" {
		t.Fatalf("expected invalid_argument, got %+v", bad)
	}

	// 2. dryRun never invokes Telegram
	dry := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": "108545"},
	}, true, false)
	if dry["ok"] != true || dry["data"].(map[string]any)["dryRun"] != true || fs.calls != 0 {
		t.Fatalf("dryRun called telegram or bad payload: calls=%d resp=%+v", fs.calls, dry)
	}

	// 3. Real full-TV search (string tmdbId, no title/season/episodes), reuses _proxyUrl and clamps timeout <= 25s
	res := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": "108545"},
	}, false, false)
	if res["ok"] != true {
		t.Fatalf("search failed: %+v", res)
	}
	if fs.lastCfg.Proxy != "http://127.0.0.1:7890" {
		t.Fatalf("did not reuse _proxyUrl: got %q", fs.lastCfg.Proxy)
	}
	if fs.lastCfg.Timeout != 25*time.Second {
		t.Fatalf("expected search timeout clamped to 25s, got %v", fs.lastCfg.Timeout)
	}
	if fs.lastQ.MediaType != "tv" || fs.lastQ.TMDBID != 108545 || fs.lastQ.Title != "" || fs.lastQ.Season != 0 {
		t.Fatalf("unexpected query passed to engine: %+v", fs.lastQ)
	}

	data := res["data"].(map[string]any)
	panCounts := data["panCounts"].(map[string]any)
	if panCounts["115"] != float64(3) || panCounts["ed2k"] != float64(1) || panCounts["magnet"] != float64(1) {
		t.Fatalf("unexpected panCounts: %+v", panCounts)
	}
	items := data["items"].([]any)
	if len(items) != 5 {
		t.Fatalf("expected 5 items, got %d", len(items))
	}

	// Ranking order: top115 (4K DV REMUX) -> low115 -> low115b (stable tie order!) -> ed2k -> magnet
	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	third := items[2].(map[string]any)
	fourth := items[3].(map[string]any)
	fifth := items[4].(map[string]any)

	if first["panType"] != "115" || !strings.Contains(first["title"].(string), "杜比视界") {
		t.Fatalf("expected 4K DV 115 first, got %+v", first)
	}
	if second["title"] != "三体 S01 1080p 普通版" || third["title"] != "三体 S01 1080p 同分第二条" {
		t.Fatalf("tie order not preserved: 2nd=%v 3rd=%v", second["title"], third["title"])
	}
	if fourth["panType"] != "ed2k" || fourth["canPreviewFiles"] != true || fifth["panType"] != "magnet" || fifth["canPreviewFiles"] != false {
		t.Fatalf("expected ed2k before magnet with preview flags: 4th=%+v 5th=%+v", fourth, fifth)
	}
	// Check contract fields on first item
	if first["unlockPoints"] != float64(0) || first["effectivePoints"] != float64(0) || first["isUnlocked"] != true ||
		first["pointsLabel"] != "免费 · 0 积分" || first["pointsTone"] != "success" || first["validateStatus"] != "valid" ||
		first["panLabel"] != "115 网盘" || first["panTone"] != "info" || first["supportedByFbz"] != true {
		t.Fatalf("contract fields mismatch: %+v", first)
	}
	tagsRaw := first["tags"].([]any)
	tagSet := map[string]bool{}
	for _, tv := range tagsRaw {
		tagSet[tv.(string)] = true
	}
	for _, wantTag := range []string{"4K", "杜比视界", "REMUX", "Atmos", "国粤双语", "简繁", "特效", "内封", "S01 更至14集"} {
		if !tagSet[wantTag] {
			t.Fatalf("missing expected tag %q in %v", wantTag, tagsRaw)
		}
	}

	// 4. preview_files on ED2K (0ms local parse + missing episode highlight & sort first)
	ed2kSlug := fourth["slug"].(string)
	prev := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": ed2kSlug, "missingEpisodes": []int{3, 5}},
	}, false, false)
	if prev["ok"] != true {
		t.Fatalf("preview_files failed: %+v", prev)
	}
	pData := prev["data"].(map[string]any)
	if pData["provider"] != "ed2k" || pData["fileCount"] != float64(3) || pData["videoCount"] != float64(3) ||
		pData["matchedMissingCount"] != float64(2) {
		t.Fatalf("unexpected preview summary: %+v", pData)
	}
	pFiles := pData["files"].([]any)
	if pFiles[0].(map[string]any)["matchesMissing"] != true || pFiles[1].(map[string]any)["matchesMissing"] != true ||
		pFiles[2].(map[string]any)["matchesMissing"] != false {
		t.Fatalf("missing episodes not sorted first: %+v", pFiles)
	}

	// 5. preview_files on 115 -> preview_unsupported
	slug115 := first["slug"].(string)
	prev115 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if prev115["ok"] != false || prev115["errorCode"] != "preview_unsupported" {
		t.Fatalf("expected preview_unsupported for 115, got %+v", prev115)
	}

	// 6. unlock on 115 appends ?password=ab12 & survives restart!
	if err := svc.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopenedDB, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedDB.Close()
	svc.db = reopenedDB

	unlock115 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if unlock115["ok"] != true {
		t.Fatalf("unlock 115 failed: %+v", unlock115)
	}
	uData := unlock115["data"].(map[string]any)
	if uData["url"] != "https://115cdn.com/s/top115" || uData["accessCode"] != "ab12" ||
		uData["fullUrl"] != "https://115cdn.com/s/top115?password=ab12" ||
		uData["alreadyOwned"] != true || uData["pointsCost"] != float64(0) {
		t.Fatalf("unexpected unlock 115 data: %+v", uData)
	}

	// 7. unlock on ED2K
	unlockED2K := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": ed2kSlug},
	}, false, false)
	if unlockED2K["ok"] != true || unlockED2K["data"].(map[string]any)["fullUrl"] != ed2kMulti {
		t.Fatalf("unexpected unlock ED2K: %+v", unlockED2K)
	}

	// 8. Expired / unknown slug returns not_found
	svc.now = func() time.Time { return time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC) }
	expired := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if expired["ok"] != false || expired["errorCode"] != "not_found" {
		t.Fatalf("expected not_found for expired slug, got %+v", expired)
	}

	// 9. Monthly quota exhausted -> structured rate_limited error
	fs.err = resources.MonthlyQuotaExhausted
	until := time.Date(2026, 8, 1, 0, 5, 0, 0, chinaTZ)
	fs.snapshot = aiying.Snapshot{BackoffReason: resources.MonthlyQuotaExhausted, BackoffUntil: &until}
	quotaErr := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 693134},
	}, false, false)
	if quotaErr["ok"] != false || quotaErr["errorCode"] != "rate_limited" || !strings.Contains(quotaErr["error"].(string), "本月") {
		t.Fatalf("expected rate_limited for monthly quota, got %+v", quotaErr)
	}

	// 10. NoMatch returns ok:true with empty list
	fs.err = resources.NoMatch
	noMatch := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 693134},
	}, false, false)
	if noMatch["ok"] != true || noMatch["data"].(map[string]any)["total"] != float64(0) {
		t.Fatalf("expected ok:true total:0 on NoMatch, got %+v", noMatch)
	}
}

func TestPreviewED2KEpisodeFormats(t *testing.T) {
	raw := strings.Join([]string{
		"ed2k://|file|Show.1x02.1080p.mkv|2000000000|0123456789abcdef0123456789abcdef|/",
		"ed2k://|file|Show.EP04.mp4|1500000000|11111111111111111111111111111111|/",
		"ed2k://|file|剧名.第06集.mkv|1800000000|22222222222222222222222222222222|/",
		"ed2k://|file|Show.S01E08.1920x1080.ass|50000|33333333333333333333333333333333|/",
	}, "\n")
	res := previewED2K("aiying-ed2k-demo", raw, []int{4, 6})
	if res.FileCount != 4 || res.VideoCount != 3 || res.TotalBytes != 5300050000 {
		t.Fatalf("counts/bytes mismatch: %+v", res)
	}
	if !reflect.DeepEqual(res.AllDetectedEpisodes, []int{2, 4, 6, 8}) {
		t.Fatalf("allDetectedEpisodes=%v", res.AllDetectedEpisodes)
	}
	if !reflect.DeepEqual(res.MatchedMissingEpisodes, []int{4, 6}) || res.MatchedMissingCount != 2 {
		t.Fatalf("matchedMissing=%v count=%d", res.MatchedMissingEpisodes, res.MatchedMissingCount)
	}
	if !res.Files[0].MatchesMissing || !res.Files[1].MatchesMissing || res.Files[2].MatchesMissing || res.Files[3].MatchesMissing {
		t.Fatalf("files ordering unexpected: %+v", res.Files)
	}
	// Check subtitle extension marked non-video
	foundAss := false
	for _, f := range res.Files {
		if f.Extension == "ass" {
			foundAss = true
			if f.IsVideo || f.Season != 1 || f.Episode == nil || *f.Episode != 8 {
				t.Fatalf("unexpected ass file entry: %+v", f)
			}
		}
	}
	if !foundAss {
		t.Fatal("missing ass subtitle entry")
	}
}
