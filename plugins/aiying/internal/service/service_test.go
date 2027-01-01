package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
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

func invokeJSONCtx(t *testing.T, ctx context.Context, svc *Service, inv fbz.Invocation, body any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	inv.Handler = "aiying.action"
	inv.Event = "resource.source.action"
	inv.Payload = raw
	resp, err := svc.Handle(ctx, inv)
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

func invokeJSON(t *testing.T, svc *Service, cfg map[string]json.RawMessage, body any, dryRun, readOnly bool) map[string]any {
	return invokeJSONCtx(t, context.Background(), svc, fbz.Invocation{
		Config:   cfg,
		DryRun:   dryRun,
		ReadOnly: readOnly,
	}, body)
}

func TestActorAuthorizationAuthActionsAndNoEcho(t *testing.T) {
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
	if data["bound"] != false || data["connected"] != false || data["status"] != "unbound" ||
		data["authMode"] != "session_configured" || data["sessionVerified"] != false {
		t.Fatalf("unexpected unbound data: %+v", data)
	}

	// auth_status when configured (explicit avatarUrl/points/level/checkedInToday null + verification fields)
	bound := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"userId": 42},
	}, false, false)
	data = bound["data"].(map[string]any)
	if data["bridgeReady"] != true || data["connected"] != true || data["bound"] != true || data["status"] != "active" ||
		data["authMode"] != "session_configured" || data["sessionVerified"] != false {
		t.Fatalf("unexpected active auth_status: %+v", data)
	}
	profile := data["profile"].(map[string]any)
	if profile["id"] != "aiying-tg" || profile["username"] != "@ayclub_bot" || profile["nickname"] != "爱影 (@ayclub_bot)" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	for _, nullField := range []string{"avatarUrl", "points", "level", "checkedInToday"} {
		val, exists := profile[nullField]
		if !exists || val != nil {
			t.Fatalf("profile.%s expected explicit null, exists=%v val=%v", nullField, exists, val)
		}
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

	// me returns matching summary with explicit null fields and without secrets
	me := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "me",
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	meRaw, _ := json.Marshal(me)
	if me["ok"] != true || strings.Contains(string(meRaw), "0123456789abcdef") || strings.Contains(string(meRaw), "1BvX") {
		t.Fatalf("unexpected me response or credential leak: %s", meRaw)
	}
	meData := me["data"].(map[string]any)
	for _, nullField := range []string{"avatarUrl", "level", "checkedInToday"} {
		val, exists := meData[nullField]
		if !exists || val != nil {
			t.Fatalf("me.%s expected explicit null, exists=%v val=%v", nullField, exists, val)
		}
	}
	if meData["authMode"] != "session_configured" || meData["sessionVerified"] != false {
		t.Fatalf("me missing authMode/sessionVerified: %+v", meData)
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

	// Unknown action must NOT echo untrusted action input
	untrusted := "<script>alert(1)</script>"
	unknown := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": untrusted,
		"actor":  map[string]any{"fbzUserId": "u-1"},
	}, false, false)
	if unknown["ok"] != false || unknown["errorCode"] != "unsupported_action" || unknown["error"] != "不支持的资源源动作" ||
		strings.Contains(unknown["error"].(string), untrusted) {
		t.Fatalf("unknown action leaked input or wrong message: %+v", unknown)
	}
}

func TestDryRunAndLocalActionsNeverCallHostAPI(t *testing.T) {
	var hostHits atomic.Int32
	hostServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostHits.Add(1)
		raw, _ := json.Marshal(map[string]any{"values": map[string]any{
			"tg_api_id":         123456,
			"tg_api_hash":       "0123456789abcdef0123456789abcdef",
			"tg_session_string": validTelethonSession(),
		}})
		_, _ = w.Write(raw)
	}))
	defer hostServer.Close()

	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)

	hostResolver := func() (*fbz.HostAPI, error) {
		return fbz.NewHostAPI(hostServer.URL, "tok")
	}

	// None of these should EVER touch HostAPI even when inline Config is empty!
	for _, tc := range []struct {
		name     string
		body     map[string]any
		dryRun   bool
		readOnly bool
		wantCode string
	}{
		{"checkin", map[string]any{"action": "checkin", "actor": map[string]any{"fbzUserId": "u1"}}, false, false, ""},
		{"auth_start", map[string]any{"action": "auth_start", "actor": map[string]any{"fbzUserId": "u1"}}, false, false, "unsupported_action"},
		{"unknown", map[string]any{"action": "bad_op", "actor": map[string]any{"fbzUserId": "u1"}}, false, false, "unsupported_action"},
		{"preview_files", map[string]any{"action": "preview_files", "actor": map[string]any{"fbzUserId": "u1"}, "payload": map[string]any{"slug": "missing"}}, false, false, "not_found"},
		{"unlock", map[string]any{"action": "unlock", "actor": map[string]any{"fbzUserId": "u1"}, "payload": map[string]any{"slug": "missing"}}, false, false, "not_found"},
		{"auth_status dryRun", map[string]any{"action": "auth_status", "actor": map[string]any{"fbzUserId": "u1"}}, true, false, ""},
		{"me readOnly", map[string]any{"action": "me", "actor": map[string]any{"fbzUserId": "u1"}}, false, true, "unauthorized"},
		{"search payload dryRun", map[string]any{"action": "search", "actor": map[string]any{"fbzUserId": "u1"}, "payload": map[string]any{"mediaType": "movie", "tmdbId": 1, "dryRun": true}}, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := invokeJSONCtx(t, context.Background(), svc, fbz.Invocation{
				HostResolver: hostResolver,
				DryRun:       tc.dryRun,
				ReadOnly:     tc.readOnly,
			}, tc.body)
			if tc.wantCode != "" && res["errorCode"] != tc.wantCode {
				t.Fatalf("expected errorCode %q, got %+v", tc.wantCode, res)
			}
		})
	}
	if hostHits.Load() != 0 || fs.calls != 0 {
		t.Fatalf("expected 0 HostAPI/Telegram calls, got hostHits=%d tgCalls=%d", hostHits.Load(), fs.calls)
	}

	// Non-dryRun auth_status with empty inline config DOES fall back to HostAPI once.
	res := invokeJSONCtx(t, context.Background(), svc, fbz.Invocation{HostResolver: hostResolver}, map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"fbzUserId": "u1"},
	})
	if res["ok"] != true || res["data"].(map[string]any)["bound"] != true || hostHits.Load() != 1 {
		t.Fatalf("expected HostAPI fallback to succeed once: hits=%d res=%+v", hostHits.Load(), res)
	}
}

func TestSearchContractTaggingRankingBudgetAndUnlock(t *testing.T) {
	ed2kMulti := strings.Join([]string{
		"ed2k://|file|Three.Body.S01E01.1080p.mkv|1073741824|0123456789abcdef0123456789abcdef|/",
		"ed2k://|file|Three.Body.S01E03.1080p.mkv|2147483648|fedcba9876543210fedcba9876543210|/",
		"ed2k://|file|Three.Body.S02E03.1080p.mkv|1073741824|aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa|/",
		"ed2k://|file|Three.Body.S02E05.1080p.ass|50000|bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb|/",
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
				Title:    "三体 S01 电驴 (4 个文件)",
				URL:      ed2kMulti,
				Kind:     "ed2k",
				Size:     "4.00 GB",
				Season:   1,
				Episodes: []int{1, 3},
				RawText:  "三体 S01 1080p WEB-DL 中字",
			},
			{
				Title:   "三体 无标签版",
				URL:     "https://115.com/s/notags",
				Kind:    "115",
				Size:    "",
				RawText: "三体 无标签版",
			},
			{
				Title:    "三体 S01 更至14集 4K 杜比视界 REMUX Atmos 国粤双语 简繁 特效 内封 提取码: ab12",
				URL:      "https://115cdn.com/s/top115",
				Password: "ab12",
				Kind:     "115",
				Size:     "88.5 GB",
				Season:   1,
				Through:  14,
				RawText:  "三体 S01 更至14集 4K 杜比视界 REMUX Atmos 国粤双语 简繁 特效 内封",
			},
			{
				Title:   "三体 S01 1080p 同分第一条",
				URL:     "https://115.com/s/low115a",
				Kind:    "115",
				Size:    "20 GB",
				Season:  1,
				RawText: "三体 S01 1080p",
			},
			{
				Title:   "三体 S01 1080p 同分第二条",
				URL:     "https://115.com/s/low115b",
				Kind:    "115",
				Size:    "21 GB",
				Season:  1,
				RawText: "三体 S01 1080p",
			},
		},
	}
	svc, dir := newTestService(t, fs)

	// 1. Respect context budget minus 3s reserve (10s deadline -> <= 7s search timeout; 2s deadline -> immediate timeout)
	tightCtx, cancelTight := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelTight()
	tightRes := invokeJSONCtx(t, tightCtx, svc, fbz.Invocation{Config: validConfigMap(nil)}, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 108545},
	})
	if tightRes["ok"] != false || tightRes["errorCode"] != "timeout" || fs.calls != 0 {
		t.Fatalf("expected immediate timeout when remaining budget <= 3s, calls=%d res=%+v", fs.calls, tightRes)
	}

	budgetCtx, cancelBudget := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelBudget()
	res := invokeJSONCtx(t, budgetCtx, svc, fbz.Invocation{Config: validConfigMap(nil)}, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": "108545"},
	})
	if res["ok"] != true {
		t.Fatalf("search failed: %+v", res)
	}
	if fs.lastCfg.Proxy != "http://127.0.0.1:7890" {
		t.Fatalf("did not reuse _proxyUrl: got %q", fs.lastCfg.Proxy)
	}
	if fs.lastCfg.Timeout <= 5*time.Second || fs.lastCfg.Timeout > 7*time.Second {
		t.Fatalf("expected search timeout trimmed to remaining-3s (~7s), got %v", fs.lastCfg.Timeout)
	}

	// Without deadline, search_timeout_seconds=27 is clamped to <= 23s (use refresh:true to bypass search_cache).
	_ = invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": "108545", "refresh": true},
	}, false, false)
	if fs.lastCfg.Timeout != 23*time.Second {
		t.Fatalf("expected default max search timeout 23s, got %v", fs.lastCfg.Timeout)
	}

	data := res["data"].(map[string]any)
	items := data["items"].([]any)
	if len(items) != 6 {
		t.Fatalf("expected 6 items, got %d", len(items))
	}

	first := items[0].(map[string]any)
	second := items[1].(map[string]any)
	third := items[2].(map[string]any)
	fourth := items[3].(map[string]any)
	fifth := items[4].(map[string]any)
	sixth := items[5].(map[string]any)

	// Verify title stripped passcode and required frontend fields exist!
	if strings.Contains(first["title"].(string), "提取码") || strings.Contains(first["title"].(string), "ab12") {
		t.Fatalf("passcode leaked into search display title: %q", first["title"])
	}
	if first["shareSize"] != "88.5 GB" || first["panHint"] == "" || first["isOfficial"] != false ||
		first["validateStatus"] != "pending" || first["unlockedUsersCount"] != float64(0) ||
		first["score"].(float64) <= 1000 {
		t.Fatalf("contract fields mismatch: %+v", first)
	}
	badge := first["statusBadge"].(map[string]any)
	if badge["label"] != "待检测" || badge["tone"] != "subtle" {
		t.Fatalf("statusBadge mismatch: %+v", badge)
	}
	for _, nullField := range []string{"validateMessage", "lastValidatedAt", "remark", "mediaUrl"} {
		v, ok := first[nullField]
		if !ok || v != nil {
			t.Fatalf("first.%s expected explicit null, ok=%v val=%v", nullField, ok, v)
		}
	}
	if first["createdAt"] == nil || first["updatedAt"] == nil {
		t.Fatalf("expected non-null createdAt/updatedAt: %+v", first)
	}

	// Verify structured tags ({category, label, tone}) and non-null empty tags []
	tagsRaw := first["tags"].([]any)
	tagLabels := map[string]string{}
	for _, tv := range tagsRaw {
		obj := tv.(map[string]any)
		if obj["category"] == "" || obj["label"] == "" || obj["tone"] == "" {
			t.Fatalf("invalid ResourceTag object: %+v", obj)
		}
		tagLabels[obj["label"].(string)] = obj["category"].(string)
	}
	for wantLabel, wantCat := range map[string]string{
		"4K": "resolution", "杜比视界": "hdr", "REMUX": "source", "Atmos": "audio", "简繁": "subtitle", "S01 更至14集": "scope",
	} {
		if tagLabels[wantLabel] != wantCat {
			t.Fatalf("tag %q expected category %q, got %q (all=%v)", wantLabel, wantCat, tagLabels[wantLabel], tagLabels)
		}
	}

	// Empty tags must serialize as [] (not null), and empty shareSize must serialize as null
	if fourth["title"] != "三体 无标签版" || fourth["shareSize"] != nil {
		t.Fatalf("expected fourth to be untagged 115 item with shareSize=null: %+v", fourth)
	}
	if len(fourth["tags"].([]any)) != 0 {
		t.Fatalf("expected empty tags array [], got %+v", fourth["tags"])
	}

	// Tie order preserved
	if second["title"] != "三体 S01 1080p 同分第一条" || third["title"] != "三体 S01 1080p 同分第二条" {
		t.Fatalf("tie order broken: 2nd=%v 3rd=%v", second["title"], third["title"])
	}
	if fifth["panType"] != "ed2k" || sixth["panType"] != "magnet" {
		t.Fatalf("expected ed2k before magnet: 5th=%v 6th=%v", fifth["panType"], sixth["panType"])
	}

	// 2. preview_files with ALL 3 missingEpisodes formats + strict SxxExx (no S01E03/S02E03 cross-season match!)
	ed2kSlug := fifth["slug"].(string)
	for _, tc := range []struct {
		name        string
		missing     any
		wantMatched []any
		wantTopIdx  []float64
	}{
		{
			name:        "string array SxxExx and NxM",
			missing:     []string{"s1e3", "2x05"},
			wantMatched: []any{"S01E03", "S02E05"},
			wantTopIdx:  []float64{1, 3},
		},
		{
			name: "object array season/episode and seasonNumber/episodeNumber",
			missing: []map[string]any{
				{"season": 1, "episode": 3},
				{"seasonNumber": 2, "episodeNumber": 5},
			},
			wantMatched: []any{"S01E03", "S02E05"},
			wantTopIdx:  []float64{1, 3},
		},
		{
			name:        "integer array defaults to S01 and does NOT cross-match S02E03",
			missing:     []int{3},
			wantMatched: []any{"S01E03"},
			wantTopIdx:  []float64{1},
		},
	} {
		t.Run("preview_"+tc.name, func(t *testing.T) {
			prev := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
				"action":  "preview_files",
				"actor":   map[string]any{"fbzUserId": "u-1"},
				"payload": map[string]any{"slug": ed2kSlug, "missingEpisodes": tc.missing},
			}, false, false)
			if prev["ok"] != true {
				t.Fatalf("preview failed: %+v", prev)
			}
			pd := prev["data"].(map[string]any)
			if pd["provider"] != "ed2k" || pd["resultType"] != "files" || pd["shareState"] != nil ||
				pd["shareStateLabel"] != "" || pd["validateStatus"] != nil || pd["validateMessage"] != nil ||
				pd["fileCount"] != float64(4) || pd["videoCount"] != float64(3) {
				t.Fatalf("top-level preview fields mismatch: %+v", pd)
			}
			if !reflect.DeepEqual(pd["matchedMissingEpisodes"], tc.wantMatched) {
				t.Fatalf("matchedMissingEpisodes=%v want %v", pd["matchedMissingEpisodes"], tc.wantMatched)
			}
			files := pd["files"].([]any)
			for i, wantIdx := range tc.wantTopIdx {
				f := files[i].(map[string]any)
				if f["index"] != wantIdx || f["matchesMissing"] != true {
					t.Fatalf("file[%d] expected original index %v and matchesMissing=true, got %+v", i, wantIdx, f)
				}
				if f["fileId"] != nil || f["sha1"] != nil || f["path"] != f["name"] {
					t.Fatalf("file[%d] contract mismatch (sha1 must be null, never MD4): %+v", i, f)
				}
			}
			// Verify S02E05 subtitle file has isSubtitle=true and isVideo=false
			var foundSub bool
			for _, rawF := range files {
				f := rawF.(map[string]any)
				if f["extension"] == "ass" {
					foundSub = true
					if f["isSubtitle"] != true || f["isVideo"] != false || f["sha1"] != nil {
						t.Fatalf("subtitle file flags wrong: %+v", f)
					}
				}
			}
			if !foundSub {
				t.Fatal("missing .ass subtitle entry")
			}
		})
	}

	// Invalid missingEpisodes element returns invalid_argument
	badMissing := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": ed2kSlug, "missingEpisodes": []any{"not-an-episode"}},
	}, false, false)
	if badMissing["ok"] != false || badMissing["errorCode"] != "invalid_argument" {
		t.Fatalf("expected invalid_argument for malformed missingEpisodes, got %+v", badMissing)
	}

	// 3. preview_files on 115 -> preview_unsupported (restored regression)
	slug115 := first["slug"].(string)
	prev115 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if prev115["ok"] != false || prev115["errorCode"] != "preview_unsupported" {
		t.Fatalf("expected preview_unsupported for 115, got %+v", prev115)
	}

	// 4. unlock on 115 survives restart and appends ?password=ab12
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
	uData := unlock115["data"].(map[string]any)
	if unlock115["ok"] != true || uData["url"] != "https://115cdn.com/s/top115" || uData["accessCode"] != "ab12" ||
		uData["fullUrl"] != "https://115cdn.com/s/top115?password=ab12" ||
		uData["alreadyOwned"] != true || uData["pointsCost"] != float64(0) {
		t.Fatalf("unexpected unlock 115 data: %+v", unlock115)
	}

	// 5. unlock on multi-line ED2K returns exact newline-joined url/fullUrl (restored regression)
	unlockED2K := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": ed2kSlug},
	}, false, false)
	uED2K := unlockED2K["data"].(map[string]any)
	if unlockED2K["ok"] != true || uED2K["url"] != ed2kMulti || uED2K["fullUrl"] != ed2kMulti ||
		uED2K["alreadyOwned"] != true || uED2K["pointsCost"] != float64(0) {
		t.Fatalf("unexpected unlock ED2K data: %+v", unlockED2K)
	}

	// 6. Expired cached slug returns not_found (restored regression)
	svc.now = func() time.Time { return time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC) }
	expired := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if expired["ok"] != false || expired["errorCode"] != "not_found" {
		t.Fatalf("expected not_found for expired slug, got %+v", expired)
	}

	// 7. Monthly quota exhausted maps to structured rate_limited error (restored regression)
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

	// 8. NoMatch returns ok:true with total:0 and empty items (restored regression)
	fs.err = resources.NoMatch
	noMatch := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 693134},
	}, false, false)
	nmData := noMatch["data"].(map[string]any)
	if noMatch["ok"] != true || nmData["total"] != float64(0) || len(nmData["items"].([]any)) != 0 {
		t.Fatalf("expected ok:true total:0 on NoMatch, got %+v", noMatch)
	}
}

func TestPreviewBoundsSeasonZeroAndChineseCrossSeason(t *testing.T) {
	// 1. Bounds & overflow protection (MaxInt, negative, >999, range >24, >2000 items) never hang or OOM.
	tooMany := make([]int, maxMissingEpisodeEntries+1)
	for i := range tooMany {
		tooMany[i] = 1
	}
	tooManyJSON, _ := json.Marshal(tooMany)

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"max int", `[9223372036854775807]`},
		{"max int string", `["9223372036854775807"]`},
		{"max int object", `[{"season":1,"episode":9223372036854775807}]`},
		{"episode > 999 int", `[1000]`},
		{"episode > 999 string", `["1000"]`},
		{"episode > 999 object", `[{"season":1,"episode":1000}]`},
		{"negative episode", `[-1]`},
		{"negative season object", `[{"season":-1,"episode":1}]`},
		{"season > 99 object", `[{"season":100,"episode":1}]`},
		{"range span > 24", `["S01E01-E25"]`},
		{"range span > 24 NxM", `["1x01-25"]`},
		{"explicit zero end episode SxxExx", `["S01E03-E00"]`},
		{"explicit zero end episode NxM", `["1x03-0"]`},
		{"too many items", string(tooManyJSON)},
	}
	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := parseMissingEpisodes(json.RawMessage(tc.raw), nil); err == nil {
				t.Fatalf("expected error for %s (%s)", tc.name, tc.raw)
			}
		})
	}

	// Default season MUST be validated even when missingEpisodes is omitted or null.
	for _, badSeasonVal := range []int{-1, 100} {
		bs := flexInt(badSeasonVal)
		if _, err := parseMissingEpisodes(nil, &bs); err == nil {
			t.Fatalf("expected invalid default season %d to fail when missingEpisodes is omitted", badSeasonVal)
		}
		if _, err := parseMissingEpisodes(json.RawMessage(`null`), &bs); err == nil {
			t.Fatalf("expected invalid default season %d to fail when missingEpisodes is null", badSeasonVal)
		}
	}

	// Exact max range span 24 (E01-E24) succeeds.
	okSpan, err := parseMissingEpisodes(json.RawMessage(`["S01E01-E24"]`), nil)
	if err != nil || len(okSpan) != 24 || !okSpan["S01E01"] || !okSpan["S01E24"] {
		t.Fatalf("expected 24-episode span to succeed, got len=%d err=%v", len(okSpan), err)
	}

	// 2. Explicit season: 0 vs omitted season, multi-season position pairing, and NxM up to season 99.
	fromStr, err := parseMissingEpisodes(json.RawMessage(`["S00E03", "S02E03"]`), nil)
	if err != nil {
		t.Fatal(err)
	}
	fromObj, err := parseMissingEpisodes(json.RawMessage(`[{"season":0,"episode":3},{"seasonNumber":2,"episodeNumber":3}]`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromStr, fromObj) || !fromObj["S00E03"] || !fromObj["S02E03"] || fromObj["S01E03"] {
		t.Fatalf("explicit season:0 mismatch: str=%v obj=%v", fromStr, fromObj)
	}
	// Omitted season defaults to S01.
	fromOmitted, err := parseMissingEpisodes(json.RawMessage(`[{"episode":3}]`), nil)
	if err != nil || !fromOmitted["S01E03"] || fromOmitted["S00E03"] {
		t.Fatalf("omitted season should default to S01E03, got %v err=%v", fromOmitted, err)
	}

	raw := strings.Join([]string{
		"ed2k://|file|剧名.第0季第3集.mkv|1000000|0123456789abcdef0123456789abcdef|/",
		"ed2k://|file|剧名.第1季第3集.第2季第4集.mkv|1000000|11111111111111111111111111111111|/",
		"ed2k://|file|剧名.第2季第3集.mkv|1000000|22222222222222222222222222222222|/",
		"ed2k://|file|Show.55x03.1080p.mkv|1000000|33333333333333333333333333333333|/",
		"ed2k://|file|Show.Season 2.EP05.mkv|1000000|44444444444444444444444444444444|/",
	}, "\n")
	res := previewED2K("跨季测试", raw, fromObj, 1)
	if !reflect.DeepEqual(res.AllDetectedEpisodes, []string{"S00E03", "S01E03", "S02E03", "S02E04", "S02E05", "S55E03"}) {
		t.Fatalf("unexpected allDetectedEpisodes: %v", res.AllDetectedEpisodes)
	}
	// Verify 第1季第3集.第2季第4集 paired S01E03 and S02E04 (NOT S01E04)
	for _, f := range res.Files {
		if strings.Contains(f.Name, "第1季第3集.第2季第4集") {
			if !reflect.DeepEqual(f.Episodes, []string{"S01E03", "S02E04"}) {
				t.Fatalf("multi-season Chinese filename mispaired: %v", f.Episodes)
			}
		}
		if strings.Contains(f.Name, "55x03") {
			if !reflect.DeepEqual(f.Episodes, []string{"S55E03"}) {
				t.Fatalf("55x03 filename not recognized: %v", f.Episodes)
			}
		}
	}
	// S00E03 and S02E03 must match; S01E03, S02E04, S02E05, S55E03 must NOT match!
	if !reflect.DeepEqual(res.MatchedMissingEpisodes, []string{"S00E03", "S02E03"}) || res.MatchedMissingCount != 2 {
		t.Fatalf("unexpected matchedMissingEpisodes: %v", res.MatchedMissingEpisodes)
	}
}

func TestPreviewED2KEpisodeFormats(t *testing.T) {
	raw := strings.Join([]string{
		"ed2k://|file|Show.1x02.1080p.mkv|2000000000|0123456789abcdef0123456789abcdef|/",
		"ed2k://|file|Show.EP04.mp4|1500000000|11111111111111111111111111111111|/",
		"ed2k://|file|剧名.第06集.mkv|1800000000|22222222222222222222222222222222|/",
		"ed2k://|file|Show.S02E04.1920x1080.ass|50000|33333333333333333333333333333333|/",
	}, "\n")
	defaultS1 := flexInt(1)
	missing, err := parseMissingEpisodes(json.RawMessage(`[4, 6]`), &defaultS1)
	if err != nil {
		t.Fatal(err)
	}
	res := previewED2K("演示剧集", raw, missing, 1)
	if res.FileCount != 4 || res.VideoCount != 3 || res.TotalBytes != 5300050000 || res.ShareTitle != "演示剧集" {
		t.Fatalf("counts/bytes mismatch: %+v", res)
	}
	if !reflect.DeepEqual(res.AllDetectedEpisodes, []string{"S01E02", "S01E04", "S01E06", "S02E04"}) {
		t.Fatalf("allDetectedEpisodes=%v", res.AllDetectedEpisodes)
	}
	if !reflect.DeepEqual(res.MatchedMissingEpisodes, []string{"S01E04", "S01E06"}) || res.MatchedMissingCount != 2 {
		t.Fatalf("matchedMissing=%v count=%d", res.MatchedMissingEpisodes, res.MatchedMissingCount)
	}
	// Verify original 0-based indices preserved after sorting matches (idx 1, 2) ahead of non-matches (idx 0, 3)
	if res.Files[0].Index != 1 || res.Files[1].Index != 2 || res.Files[2].Index != 0 || res.Files[3].Index != 3 {
		t.Fatalf("original 0-based index not preserved: %+v", res.Files)
	}
	if res.Files[3].IsSubtitle != true || res.Files[3].MatchesMissing != false || res.Files[3].SHA1 != nil {
		t.Fatalf("S02E04 subtitle must not cross-match S01E04 and must have sha1=nil: %+v", res.Files[3])
	}
}

func TestDetectFilenameAdjacentEpisodesAndFalsePositiveBoundaries(t *testing.T) {
	cases := []struct {
		name string
		want []string
	}{
		{"Show.S01E03.S02E04.mkv", []string{"S01E03", "S02E04"}},
		{"Show.1x03.2x04.mkv", []string{"S01E03", "S02E04"}},
		{"Show.55x03.56x04.mkv", []string{"S55E03", "S56E04"}},
		{"Show.S01E03-E04.S02E05.mkv", []string{"S01E03", "S01E04", "S02E05"}},
		{"Show.1x03-04.2x05.mkv", []string{"S01E03", "S01E04", "S02E05"}},
		{"Show.EP03.EP04.mkv", []string{"S01E03", "S01E04"}},
		{"Show.S01E03v2.mkv", []string{"S01E03"}},
		{"Show.S01E03V2.mkv", []string{"S01E03"}},
		{"Show.EP03v2.mkv", []string{"S01E03"}},
		{"Show.E03v2.mkv", []string{"S01E03"}},
		{"Show.S01E03v2.S02E04v3.mkv", []string{"S01E03", "S02E04"}},
		{"Show.EP03v2.EP04v3.mkv", []string{"S01E03", "S01E04"}},
		{"Show.S01E03v2-1080p.mkv", []string{"S01E03"}},
		{"Show.S01.S02.EP04.mkv", []string{"S02E04"}},
		{"剧名.第03集.第04集.mkv", []string{"S01E03", "S01E04"}},
		{"Show.S01E03-1080p.x264.mkv", []string{"S01E03"}},
		{"Show.1x03-720p.h265.mkv", []string{"S01E03"}},
		{"Movie.2024.2160p.4k.1080p.x264.h265.1920x1080.HEVC.AAC2.0.mkv", []string{}},
		{"Clip.x264.mp4", []string{}},
		{"Clip.1080p.mp4", []string{}},
		{"Clip.2160p.mp4", []string{}},
		{"Clip.4k.mp4", []string{}},
		{"Clip.h265.mp4", []string{}},
		{"Clip.S01E03abc.EP03abc.S01E03v.S01E03v2abc.mkv", []string{}},
		{"Clip.S01E1080p.EP1080p.12x1080p.mkv", []string{}},
	}
	for _, tc := range cases {
		got := detectFilenameEpisodeKeys(tc.name, 1)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("detectFilenameEpisodeKeys(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestHostConfigFallbackReturnsErrorOnInvalidBaseURL(t *testing.T) {
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)
	res := invokeJSONCtx(t, context.Background(), svc, fbz.Invocation{
		HostResolver: func() (*fbz.HostAPI, error) {
			return nil, fmt.Errorf("invalid host")
		},
	}, map[string]any{
		"action": "auth_status",
		"actor":  map[string]any{"fbzUserId": "u1"},
	})
	if res["ok"] != false || res["errorCode"] != "configuration_error" {
		t.Fatalf("expected configuration_error when HostResolver fails, got %+v", res)
	}
}

func TestSearchSizeFallbackTaggingAndSearchCacheLifecycle(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{
		results: []aiying.Candidate{
			{
				Title:    "盗梦空间 (2010) 4K HDR 杜比视界 中字",
				URL:      "https://115cdn.com/s/inception115",
				Password: "ab12",
				Kind:     "115",
				Size:     "", // intentionally empty to verify RawText size backfill
				RawText:  "盗梦空间 (2010) 大小：18.5GB 4K HDR 杜比视界 REMUX 中字",
			},
		},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }
	ctx := context.Background()

	// 1. First search hits Telegram, backfills shareSize from RawText, tags accurately, and populates search_cache + aligned resource_cache.
	res1 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if res1["ok"] != true || fs.calls != 1 {
		t.Fatalf("first search failed: calls=%d res=%+v", fs.calls, res1)
	}
	data1 := res1["data"].(map[string]any)
	if data1["cached"] != nil {
		t.Fatalf("first live search should not report cached:true: %+v", data1)
	}
	items1 := data1["items"].([]any)
	item1 := items1[0].(map[string]any)
	slug1 := item1["slug"].(string)
	if item1["shareSize"] != "18.5GB" || item1["sizeText"] != "18.5GB" {
		t.Fatalf("expected shareSize backfilled from RawText: %+v", item1)
	}
	tagSet := map[string]bool{}
	for _, rawTag := range item1["tags"].([]any) {
		tagSet[rawTag.(map[string]any)["label"].(string)] = true
	}
	for _, want := range []string{"4K", "杜比视界", "HDR", "REMUX", "中字"} {
		if !tagSet[want] {
			t.Fatalf("missing expected tag %q in %+v", want, tagSet)
		}
	}

	// Verify resource_cache TTL >= search_cache TTL + 1h (default 24h -> 25h), and items_json has ZERO URLs or passcodes.
	cachedRes, ok, err := svc.db.GetResource(ctx, slug1, now)
	if err != nil || !ok || cachedRes.ExpiresAt.Sub(now) != 25*time.Hour {
		t.Fatalf("expected resource_cache TTL=25h (24h+1h), got ttl=%v ok=%v err=%v", cachedRes.ExpiresAt.Sub(now), ok, err)
	}
	cacheKey := buildSearchCacheKey("movie", 27205, true, "ayclub_bot", 0, nil, 50)
	scEntry, ok, err := svc.db.GetSearchCache(ctx, cacheKey, now)
	if err != nil || !ok || scEntry.ExpiresAt.Sub(now) != 24*time.Hour {
		t.Fatalf("expected search_cache TTL=24h, got entry=%+v ok=%v err=%v", scEntry, ok, err)
	}
	for _, secret := range []string{"115cdn.com", "https://", "inception115", "ab12"} {
		if strings.Contains(scEntry.ItemsJSON, secret) {
			t.Fatalf("search_cache items_json leaked %q: %s", secret, scEntry.ItemsJSON)
		}
	}

	// 2. Second identical search hits search_cache with 0 Telegram calls and cached:true!
	now = now.Add(2 * time.Hour)
	res2 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	data2 := res2["data"].(map[string]any)
	if res2["ok"] != true || data2["cached"] != true || fs.calls != 1 || data2["total"] != float64(1) {
		t.Fatalf("expected search_cache hit with 0 extra TG calls: calls=%d res=%+v", fs.calls, res2)
	}

	// 3. Different bot_username or enable_magnet uses separate cache key (no cross-hit).
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"bot_username": "Other_Bot"}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if fs.calls != 2 {
		t.Fatalf("different bot_username should miss cache, calls=%d", fs.calls)
	}
	// Case-insensitive bot_username ("other_bot") hits the same cache!
	resOtherHit := invokeJSON(t, svc, validConfigMap(map[string]any{"bot_username": "other_bot"}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if resOtherHit["data"].(map[string]any)["cached"] != true || fs.calls != 2 {
		t.Fatalf("case-insensitive bot_username should hit cache: calls=%d res=%+v", fs.calls, resOtherHit)
	}
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"enable_magnet": false}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if fs.calls != 3 {
		t.Fatalf("enable_magnet=false should miss enable_magnet=true cache, calls=%d", fs.calls)
	}

	// 4. refresh:true bypasses cache and updates it with fresh Telegram results + 168h -> 169h resource TTL alignment.
	resRefresh := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 168}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "refresh": true},
	}, false, false)
	if resRefresh["ok"] != true || resRefresh["data"].(map[string]any)["cached"] != nil || fs.calls != 4 {
		t.Fatalf("refresh:true did not bypass cache: calls=%d res=%+v", fs.calls, resRefresh)
	}
	cachedRes168, ok, err := svc.db.GetResource(ctx, slug1, now)
	if err != nil || !ok || cachedRes168.ExpiresAt.Sub(now) != 169*time.Hour {
		t.Fatalf("expected resource_cache TTL=169h for 168h search cache, got %v", cachedRes168.ExpiresAt.Sub(now))
	}

	// Short search_cache_ttl_hours=6 still keeps resource_cache TTL >= 24h (max(24h, 7h) = 24h).
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 6}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "refresh": true},
	}, false, false)
	if fs.calls != 5 {
		t.Fatalf("expected 5 calls, got %d", fs.calls)
	}
	cachedRes6, ok, err := svc.db.GetResource(ctx, slug1, now)
	if err != nil || !ok || cachedRes6.ExpiresAt.Sub(now) != 24*time.Hour {
		t.Fatalf("expected resource_cache TTL=24h for 6h search cache, got %v", cachedRes6.ExpiresAt.Sub(now))
	}

	// 5. Missing slug in resource_cache forces cache miss and re-queries Telegram!
	//    Simulate resource_cache expiry by rewriting slug1 with an already-expired timestamp.
	if err := svc.db.PutResources(ctx, []store.CachedResource{{
		Slug:      slug1,
		Kind:      "115",
		PanType:   "115",
		URL:       "https://115cdn.com/s/inception115",
		Title:     "expired",
		MediaType: "movie",
		TMDBID:    27205,
		CreatedAt: now.Add(-48 * time.Hour),
		ExpiresAt: now.Add(-1 * time.Hour),
	}}, now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	resMissingSlug := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if resMissingSlug["ok"] != true || resMissingSlug["data"].(map[string]any)["cached"] != nil || fs.calls != 6 {
		t.Fatalf("missing/expired resource slug must force cache miss: calls=%d res=%+v", fs.calls, resMissingSlug)
	}

	// 6. ttl=0 disables hit cache (neither reads existing cache nor writes new cache).
	resDisabled := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 0}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if resDisabled["ok"] != true || resDisabled["data"].(map[string]any)["cached"] != nil || fs.calls != 7 {
		t.Fatalf("search_cache_ttl_hours=0 must bypass cache: calls=%d res=%+v", fs.calls, resDisabled)
	}

	// 7. Empty result (NoMatch) cached for 72h, hits with cached:true & 0 TG calls, expires after 72h.
	fs.results = nil
	fs.err = resources.NoMatch
	resEmpty1 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999001},
	}, false, false)
	if resEmpty1["ok"] != true || resEmpty1["data"].(map[string]any)["total"] != float64(0) || fs.calls != 8 {
		t.Fatalf("first empty search failed: calls=%d res=%+v", fs.calls, resEmpty1)
	}
	now = now.Add(71 * time.Hour)
	resEmptyHit := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999001},
	}, false, false)
	if resEmptyHit["ok"] != true || resEmptyHit["data"].(map[string]any)["cached"] != true || fs.calls != 8 {
		t.Fatalf("expected 72h empty cache hit at +71h: calls=%d res=%+v", fs.calls, resEmptyHit)
	}
	// empty_cache_ttl_hours=0 bypasses cached empty result.
	resEmptyDisabled := invokeJSON(t, svc, validConfigMap(map[string]any{"empty_cache_ttl_hours": 0}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999001},
	}, false, false)
	if resEmptyDisabled["ok"] != true || resEmptyDisabled["data"].(map[string]any)["cached"] != nil || fs.calls != 9 {
		t.Fatalf("empty_cache_ttl_hours=0 must bypass empty cache: calls=%d res=%+v", fs.calls, resEmptyDisabled)
	}
	// Past 72h expires and re-queries Telegram.
	now = now.Add(2 * time.Hour)
	resEmptyExpired := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999001},
	}, false, false)
	if resEmptyExpired["ok"] != true || resEmptyExpired["data"].(map[string]any)["cached"] != nil || fs.calls != 10 {
		t.Fatalf("empty cache should expire after 72h: calls=%d res=%+v", fs.calls, resEmptyExpired)
	}

	// 8. Transient errors MUST NEVER be cached (Timeout, RateLimited, MonthlyQuotaExhausted, Unauthorized, Failed).
	for i, transientErr := range []error{
		resources.Timeout,
		resources.RateLimited,
		resources.MonthlyQuotaExhausted,
		resources.Unauthorized,
		resources.Failed,
	} {
		tmdbID := 880000 + i
		fs.err = transientErr
		beforeCalls := fs.calls
		errRes1 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		errRes2 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		if errRes1["ok"] != false || errRes2["ok"] != false || fs.calls != beforeCalls+2 {
			t.Fatalf("transient error %v was cached! calls=%d before=%d", transientErr, fs.calls, beforeCalls)
		}
		key := buildSearchCacheKey("movie", tmdbID, true, "ayclub_bot", 0, nil, 50)
		if _, found, _ := svc.db.GetSearchCache(ctx, key, now); found {
			t.Fatalf("transient error %v wrote a row to search_cache", transientErr)
		}
	}

	// 9. dryRun / readOnly never hits network or writes search_cache.
	beforeCalls := fs.calls
	fs.err = nil
	fs.results = []aiying.Candidate{{Title: "DryRun Film", URL: "https://115.com/s/dry", Kind: "115"}}
	dryRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 777001},
	}, true, false)
	roRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 777002, "readOnly": true},
	}, false, false)
	if dryRes["ok"] != true || roRes["ok"] != true || fs.calls != beforeCalls {
		t.Fatalf("dryRun/readOnly called searcher: calls=%d before=%d", fs.calls, beforeCalls)
	}
	for _, id := range []int{777001, 777002} {
		key := buildSearchCacheKey("movie", id, true, "ayclub_bot", 0, nil, 50)
		if _, found, _ := svc.db.GetSearchCache(ctx, key, now); found {
			t.Fatalf("dryRun/readOnly wrote search_cache for tmdbId=%d", id)
		}
	}
}
