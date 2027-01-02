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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/fbz"
	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	"dev.09a.aiying/internal/share115"
	"dev.09a.aiying/internal/store"
)

type fakeShare115 struct {
	mu       sync.Mutex
	calls    int
	lastCode string
	lastPwd  string
	snap     share115.Snapshot
	err      error
	fn       func(ctx context.Context, shareCode, receiveCode string) (share115.Snapshot, error)
}

func (f *fakeShare115) Snapshot(ctx context.Context, shareCode, receiveCode string) (share115.Snapshot, error) {
	f.mu.Lock()
	f.calls++
	f.lastCode = shareCode
	f.lastPwd = receiveCode
	fn := f.fn
	snap := f.snap
	err := f.err
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, shareCode, receiveCode)
	}
	return snap, err
}

func (f *fakeShare115) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeSearcher struct {
	results    []aiying.Candidate
	incomplete bool
	err        error
	snapshot   aiying.Snapshot
	calls      int
	lastCfg    aiying.Config
	lastQ      resources.Query
}

func (f *fakeSearcher) Search(_ context.Context, cfg aiying.Config, q resources.Query) (aiying.SearchResult, error) {
	f.calls++
	f.lastCfg = cfg
	f.lastQ = q
	complete := !f.incomplete
	if f.err != nil && f.err != resources.NoMatch {
		complete = false
	}
	return aiying.SearchResult{
		Candidates: f.results,
		Complete:   complete,
	}, f.err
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
		db:       db,
		search:   search,
		share115: &fakeShare115{snap: share115.Snapshot{ShareTitle: "Fake 115 Share", ShareState: 1}},
		now:      func() time.Time { return time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC) },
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
	if fs.lastCfg.Timeout != 23*time.Second {
		t.Fatalf("expected full configured search timeout 23s (never pre-trimmed by caller A), got %v", fs.lastCfg.Timeout)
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

	// 3. 115 reports canPreviewFiles=true and supports preview_files; magnet returns preview_unsupported.
	if first["canPreviewFiles"] != true {
		t.Fatalf("expected 115 item canPreviewFiles=true, got %+v", first["canPreviewFiles"])
	}
	slug115 := first["slug"].(string)
	prev115 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug115},
	}, false, false)
	if prev115["ok"] != true || prev115["data"].(map[string]any)["provider"] != "115" ||
		prev115["data"].(map[string]any)["validateStatus"] != "valid" {
		t.Fatalf("expected valid 115 preview_files response, got %+v", prev115)
	}
	magnetSlug := sixth["slug"].(string)
	prevMagnet := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": magnetSlug},
	}, false, false)
	if prevMagnet["ok"] != false || prevMagnet["errorCode"] != "preview_unsupported" {
		t.Fatalf("expected preview_unsupported for magnet, got %+v", prevMagnet)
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
	cacheKey := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "盗梦空间")
	scEntry, ok, err := svc.db.GetSearchCache(ctx, cacheKey, now)
	if err != nil || !ok || scEntry.ExpiresAt.Sub(now) != 24*time.Hour {
		t.Fatalf("expected search_cache TTL=24h, got entry=%+v ok=%v err=%v", scEntry, ok, err)
	}
	for _, secret := range []string{"115cdn.com", "https://", "inception115", "ab12"} {
		if strings.Contains(scEntry.ItemsJSON, secret) {
			t.Fatalf("search_cache items_json leaked %q: %s", secret, scEntry.ItemsJSON)
		}
	}

	// 2. Second identical search (with whitespace/case normalized title) hits search_cache with 0 Telegram calls and cached:true!
	now = now.Add(2 * time.Hour)
	res2 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "  盗梦空间  "},
	}, false, false)
	data2 := res2["data"].(map[string]any)
	if res2["ok"] != true || data2["cached"] != true || fs.calls != 1 || data2["total"] != float64(1) {
		t.Fatalf("expected search_cache hit with 0 extra TG calls: calls=%d res=%+v", fs.calls, res2)
	}

	// 3. Different bot_username or enable_magnet uses separate cache key (no cross-hit).
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"bot_username": "Other_Bot"}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if fs.calls != 2 {
		t.Fatalf("different bot_username should miss cache, calls=%d", fs.calls)
	}
	// Case-insensitive bot_username ("other_bot") hits the same cache!
	resOtherHit := invokeJSON(t, svc, validConfigMap(map[string]any{"bot_username": "other_bot"}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if resOtherHit["data"].(map[string]any)["cached"] != true || fs.calls != 2 {
		t.Fatalf("case-insensitive bot_username should hit cache: calls=%d res=%+v", fs.calls, resOtherHit)
	}
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"enable_magnet": false}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if fs.calls != 3 {
		t.Fatalf("enable_magnet=false should miss enable_magnet=true cache, calls=%d", fs.calls)
	}

	// 4. refresh:true bypasses cache and updates it with fresh Telegram results + 168h -> 169h resource TTL alignment.
	resRefresh := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 168}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间", "refresh": true},
	}, false, false)
	if resRefresh["ok"] != true || resRefresh["data"].(map[string]any)["cached"] != nil || fs.calls != 4 {
		t.Fatalf("refresh:true did not bypass cache: calls=%d res=%+v", fs.calls, resRefresh)
	}
	cachedRes168, ok, err := svc.db.GetResource(ctx, slug1, now)
	if err != nil || !ok || cachedRes168.ExpiresAt.Sub(now) != 169*time.Hour {
		t.Fatalf("expected resource_cache TTL=169h for 168h search cache, got %v", cachedRes168.ExpiresAt.Sub(now))
	}

	// Short search_cache_ttl_hours=6 NEVER shortens existing 169h resource_cache TTL (MAX retention),
	// while a brand-new resource under 6h search cache gets default 24h (max(24h, 7h) = 24h).
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 6}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间", "refresh": true},
	}, false, false)
	if fs.calls != 5 {
		t.Fatalf("expected 5 calls, got %d", fs.calls)
	}
	cachedResRetained, ok, err := svc.db.GetResource(ctx, slug1, now)
	if err != nil || !ok || cachedResRetained.ExpiresAt.Sub(now) != 169*time.Hour {
		t.Fatalf("expected existing resource_cache 169h TTL not shortened by 6h search cache, got %v", cachedResRetained.ExpiresAt.Sub(now))
	}

	// 5. Missing slug in resource_cache forces cache miss and re-queries Telegram!
	if err := svc.db.PutSearchCache(ctx, store.CachedSearch{
		CacheKey:  cacheKey,
		MediaType: "movie",
		TMDBID:    "27205",
		ItemsJSON: `[{"slug":"aiying-115-evicted","title":"盗梦空间","panType":"115"}]`,
		Total:     1,
		CreatedAt: now,
		ExpiresAt: now.Add(24 * time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}
	resMissingSlug := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if resMissingSlug["ok"] != true || resMissingSlug["data"].(map[string]any)["cached"] != nil || fs.calls != 6 {
		t.Fatalf("missing/expired resource slug must force cache miss: calls=%d res=%+v", fs.calls, resMissingSlug)
	}

	// 6. ttl=0 disables hit cache and actively invalidates any old search_cache row for that key.
	resDisabled := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 0}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if resDisabled["ok"] != true || resDisabled["data"].(map[string]any)["cached"] != nil || fs.calls != 7 {
		t.Fatalf("search_cache_ttl_hours=0 must bypass cache: calls=%d res=%+v", fs.calls, resDisabled)
	}
	if _, stillCached, _ := svc.db.GetSearchCache(ctx, cacheKey, now); stillCached {
		t.Fatal("expected search_cache_ttl_hours=0 live refresh to delete old positive search_cache entry")
	}

	// 7. Empty result (NoMatch) cached for 72h, hits with cached:true & 0 TG calls;
	//    empty_cache_ttl_hours=0 bypasses AND invalidates the old empty cache entry!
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
	// Re-populate another empty key to verify 72h natural expiry independently.
	_ = invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999002},
	}, false, false)
	// empty_cache_ttl_hours=0 bypasses cached empty result AND deletes the old empty cache row.
	resEmptyDisabled := invokeJSON(t, svc, validConfigMap(map[string]any{"empty_cache_ttl_hours": 0}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999001},
	}, false, false)
	if resEmptyDisabled["ok"] != true || resEmptyDisabled["data"].(map[string]any)["cached"] != nil || fs.calls != 10 {
		t.Fatalf("empty_cache_ttl_hours=0 must bypass empty cache: calls=%d res=%+v", fs.calls, resEmptyDisabled)
	}
	// Past 72h (+73h from initial write of 999002 -> +73h) expires and re-queries Telegram.
	now = now.Add(73 * time.Hour)
	resEmptyExpired := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 999002},
	}, false, false)
	if resEmptyExpired["ok"] != true || resEmptyExpired["data"].(map[string]any)["cached"] != nil || fs.calls != 11 {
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
		key := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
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
		key := buildSearchCacheKey("movie", id, "ayclub_bot", true, 3, 50, 0, nil, "")
		if _, found, _ := svc.db.GetSearchCache(ctx, key, now); found {
			t.Fatalf("dryRun/readOnly wrote search_cache for tmdbId=%d", id)
		}
	}
}

func TestServiceDesensitizesPwdReceiveCodeAndTGLinksInDisplayAndItemsJSON(t *testing.T) {
	now := time.Date(2026, 7, 2, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{
		results: []aiying.Candidate{
			{
				Title: "盗梦空间 4K pwd=sec_p1 receive_code:rc_2 password=pw_3 提取码：tq_4 访问码:fw_5 密码=mm_6 " +
					"tg://resolve?domain=ayclub&start=tok7 https://example.test/x?pwd=u8 " +
					"ed2k://|file|a.mkv|100|0123456789abcdef0123456789abcdef|/ magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
				URL:      "https://115cdn.com/s/desensitize115",
				Password: "ab12",
				Kind:     "115",
				Size:     "18.5GB",
				RawText:  "盗梦空间 4K tg://join?invite=inv9 ?pwd=raw10 &receive_code=raw11",
			},
		},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }
	ctx := context.Background()

	res := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if res["ok"] != true {
		t.Fatalf("search failed: %+v", res)
	}
	respBytes, _ := json.Marshal(res)
	cacheKey := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "盗梦空间")
	sc, found, err := svc.db.GetSearchCache(ctx, cacheKey, now)
	if err != nil || !found {
		t.Fatalf("expected search_cache entry, found=%v err=%v", found, err)
	}

	forbidden := []string{
		"sec_p1", "rc_2", "pw_3", "tq_4", "fw_5", "mm_6",
		"tg://", "tok7", "inv9", "raw10", "raw11",
		"https://", "http://", "ed2k://", "magnet:?",
		"example.test", "115cdn.com", "desensitize115", "ab12",
		"pwd=", "receive_code", "password=", "提取码", "访问码", "密码=",
	}
	for _, secret := range forbidden {
		if strings.Contains(string(respBytes), secret) {
			t.Fatalf("display response leaked %q: %s", secret, respBytes)
		}
		if strings.Contains(sc.ItemsJSON, secret) {
			t.Fatalf("search_cache.items_json leaked %q: %s", secret, sc.ItemsJSON)
		}
	}

	// Also verify sanitizeSearchItems cleans Remark and MediaURL if populated in cached JSON.
	dirtyRemark := "备注 pwd=rem_sec tg://resolve?domain=bot 蓝光收藏"
	dirtyMedia := "tg://join?invite=media_sec"
	items := []SearchItem{{
		Slug:     "aiying-115-test",
		Title:    "盗梦空间 receive_code=rc_title",
		Remark:   &dirtyRemark,
		MediaURL: &dirtyMedia,
	}}
	sanitizeSearchItems(items, 27205)
	if items[0].Title != "盗梦空间" || items[0].Remark == nil || *items[0].Remark != "备注 蓝光收藏" || items[0].MediaURL != nil {
		t.Fatalf("sanitizeSearchItems did not strip Remark/MediaURL secrets: title=%q remark=%v media=%v",
			items[0].Title, items[0].Remark, items[0].MediaURL)
	}
}

type e2eConv struct {
	pages    []aiying.Message
	idx      int
	clickErr error
	nextErr  error
}

func (c *e2eConv) Send(context.Context, string) (int32, error) { return 100, nil }
func (c *e2eConv) Next(ctx context.Context, _ int32, _ *aiying.Message) (aiying.Message, error) {
	if c.idx >= len(c.pages) {
		if c.nextErr != nil {
			return aiying.Message{}, c.nextErr
		}
		<-ctx.Done()
		return aiying.Message{}, ctx.Err()
	}
	m := c.pages[c.idx]
	c.idx++
	return m, nil
}
func (c *e2eConv) Click(context.Context, aiying.Message, aiying.Button) error { return c.clickErr }
func (c *e2eConv) Close()                                                     {}

func TestEndToEndPartialPaginationNeverCachesTruncatedFirstPage(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)

	page1 := aiying.Message{
		ID:   101,
		Text: "第 1 页\n盗梦空间 4K https://115cdn.com/s/p1item?password=aa11",
		Buttons: []aiying.Button{
			{Text: "下一页", Data: "page:0123456789abcdef:2"},
		},
	}
	page2 := aiying.Message{
		ID:   101,
		Text: "第 2 页\n盗梦空间 1080P https://115cdn.com/s/p2item?password=bb22",
	}

	var mode string
	var opens int
	engine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		opens++
		switch mode {
		case "click_fail":
			return &e2eConv{pages: []aiying.Message{page1}, clickErr: fmt.Errorf("callback error")}, nil
		case "page2_timeout":
			return &e2eConv{pages: []aiying.Message{page1}}, nil
		default:
			return &e2eConv{pages: []aiying.Message{page1, page2}}, nil
		}
	})
	dir := t.TempDir()
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	engine.SetQuotaRecorder(db.SaveQuota)

	svc := &Service{
		db:     db,
		search: engine,
		engine: engine,
		now:    func() time.Time { return now },
	}
	cfg := validConfigMap(map[string]any{
		"min_interval_seconds":   1,
		"search_timeout_seconds": 5,
		"max_pages":              3,
	})

	// 1. Page 1 succeeds + Page 2 click fails -> returns Page 1 item, search_cache has 0 rows!
	mode = "click_fail"
	r1 := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if r1["ok"] != true || r1["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("expected partial page-1 result on page-2 click failure, got %+v", r1)
	}
	if cnt, err := db.CountSearchCache(ctx); err != nil || cnt != 0 {
		t.Fatalf("expected 0 search_cache rows after page-2 click failure, got count=%d err=%v", cnt, err)
	}
	// Returned partial item is still unlockable in resource_cache!
	p1Slug := r1["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)
	unlockP1 := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": p1Slug},
	}, false, false)
	if unlockP1["ok"] != true || unlockP1["data"].(map[string]any)["accessCode"] != "aa11" {
		t.Fatalf("partial result item should remain unlockable: %+v", unlockP1)
	}

	// 2. Page 1 succeeds + Page 2 Next times out -> returns Page 1 item, search_cache STILL has 0 rows!
	timeoutEngine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		opens++
		return &e2eConv{pages: []aiying.Message{page1}, nextErr: context.DeadlineExceeded}, nil
	})
	svc.search = timeoutEngine
	svc.engine = timeoutEngine
	tCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r2 := invokeJSONCtx(t, tCtx, svc, fbz.Invocation{Config: cfg}, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	})
	if r2["ok"] != true || r2["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("expected partial page-1 result on page-2 timeout, got %+v", r2)
	}
	if cnt, err := db.CountSearchCache(ctx); err != nil || cnt != 0 {
		t.Fatalf("expected 0 search_cache rows after page-2 timeout, got count=%d err=%v", cnt, err)
	}

	// 3. Full multi-page completion (Page 1 + Page 2) -> writes search_cache (count == 1) and next call hits cache!
	mode = "complete"
	// Use a fresh engine without 1s real-time sleep wait for instant execution.
	fastEngine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		opens++
		return &e2eConv{pages: []aiying.Message{page1, page2}}, nil
	})
	svc.search = fastEngine
	svc.engine = fastEngine
	opensBefore := opens
	r3 := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if r3["ok"] != true || r3["data"].(map[string]any)["total"] != float64(2) || opens != opensBefore+1 {
		t.Fatalf("expected full 2-page result, opens=%d res=%+v", opens, r3)
	}
	if cnt, err := db.CountSearchCache(ctx); err != nil || cnt != 1 {
		t.Fatalf("expected 1 search_cache row after complete pagination, got count=%d err=%v", cnt, err)
	}
	r4 := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if r4["ok"] != true || r4["data"].(map[string]any)["cached"] != true || opens != opensBefore+1 {
		t.Fatalf("expected subsequent search to hit search_cache without opening Telegram: opens=%d res=%+v", opens, r4)
	}
}

func TestSearchCacheKeyIsolatesNormalizedTitleMaxPagesAndUnifiedLimit(t *testing.T) {
	now := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }

	// 1. Different title values ("" vs "盗梦空间" vs "全面启动") under the SAME tmdbId never pollute each other!
	fs.results = nil
	fs.err = resources.NoMatch
	emptyAlias := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "不存在的异名"},
	}, false, false)
	if emptyAlias["ok"] != true || emptyAlias["data"].(map[string]any)["total"] != float64(0) || fs.calls != 1 {
		t.Fatalf("alias search failed: %+v", emptyAlias)
	}

	// Querying same tmdbId=27205 with empty title "" or "Inception" MUST NOT hit "不存在的异名"'s empty cache!
	fs.err = nil
	fs.results = []aiying.Candidate{{Title: "Inception 2010 4K", URL: "https://115cdn.com/s/inc_en", Kind: "115"}}
	noTitleRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if noTitleRes["data"].(map[string]any)["cached"] != nil || noTitleRes["data"].(map[string]any)["total"] != float64(1) || fs.calls != 2 {
		t.Fatalf("empty title collided with alias title cache: calls=%d res=%+v", fs.calls, noTitleRes)
	}

	enTitleRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "  INCEPTION "},
	}, false, false)
	if enTitleRes["data"].(map[string]any)["cached"] != nil || fs.calls != 3 {
		t.Fatalf("non-empty title collided with empty title cache: calls=%d res=%+v", fs.calls, enTitleRes)
	}
	// Normalized case/whitespace ("inception") DOES hit the "  INCEPTION " cache!
	enTitleHit := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception"},
	}, false, false)
	if enTitleHit["data"].(map[string]any)["cached"] != true || fs.calls != 3 {
		t.Fatalf("normalized lowercase/trimmed title should hit cache: calls=%d res=%+v", fs.calls, enTitleHit)
	}

	// 2. Increasing max_pages (1 -> 3) or limit (10 -> 30) misses the smaller-cap cache!
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"max_pages": 1}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception", "limit": 10},
	}, false, false)
	if fs.calls != 4 {
		t.Fatalf("max_pages=1, limit=10 should miss max_pages=3, limit=50 cache: calls=%d", fs.calls)
	}
	// Increasing max_pages from 1 -> 3 (keeping limit=10) misses max_pages=1 cache.
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"max_pages": 3}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception", "limit": 10},
	}, false, false)
	if fs.calls != 5 {
		t.Fatalf("increasing max_pages 1->3 should miss old cache: calls=%d", fs.calls)
	}
	// Increasing limit from 10 -> 30 misses limit=10 cache.
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"max_pages": 3}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception", "limit": 30},
	}, false, false)
	if fs.calls != 6 {
		t.Fatalf("increasing limit 10->30 should miss old cache: calls=%d", fs.calls)
	}
	// Unified MaxSearchLimit (50): limit=50, limit=0 (omitted), and limit=200 share the exact same normalized limit=50 key!
	exactCapHit := invokeJSON(t, svc, validConfigMap(map[string]any{"max_pages": 3}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception", "limit": 50},
	}, false, false)
	if exactCapHit["data"].(map[string]any)["cached"] != true || fs.calls != 6 {
		t.Fatalf("limit=50 should match default MaxSearchLimit key: calls=%d res=%+v", fs.calls, exactCapHit)
	}
	overCapHit := invokeJSON(t, svc, validConfigMap(map[string]any{"max_pages": 3}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "inception", "limit": 200},
	}, false, false)
	if overCapHit["data"].(map[string]any)["cached"] != true || fs.calls != 6 {
		t.Fatalf("limit=200 should clamp to aiying.MaxSearchLimit (50) and hit existing cache: calls=%d res=%+v", fs.calls, overCapHit)
	}
}

func TestRefreshWithZeroTargetTTLInvalidatesStaleOppositeSearchCache(t *testing.T) {
	now := time.Date(2026, 7, 5, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{
		results: []aiying.Candidate{{Title: "盗梦空间 4K", URL: "https://115cdn.com/s/hit1", Kind: "115"}},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }

	// Scenario A: Had positive cached hit -> empty_cache_ttl_hours=0 + refresh:true returns empty (NoMatch) ->
	// next normal search MUST NOT hit stale positive cache!
	cfgEmptyZero := validConfigMap(map[string]any{
		"search_cache_ttl_hours": 24,
		"empty_cache_ttl_hours":  0,
	})
	firstHit := invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if firstHit["data"].(map[string]any)["total"] != float64(1) || fs.calls != 1 {
		t.Fatalf("setup hit failed: %+v", firstHit)
	}
	// Confirm positive cache is active before refresh.
	cachedHit := invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if cachedHit["data"].(map[string]any)["cached"] != true || fs.calls != 1 {
		t.Fatalf("expected positive cache hit: %+v", cachedHit)
	}
	// Now upstream becomes empty; refresh:true under empty_cache_ttl_hours=0 MUST delete old positive cache!
	fs.results = nil
	fs.err = resources.NoMatch
	refEmpty := invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间", "refresh": true},
	}, false, false)
	if refEmpty["data"].(map[string]any)["total"] != float64(0) || fs.calls != 2 {
		t.Fatalf("refresh empty failed: %+v", refEmpty)
	}
	// Next normal search (refresh:false) MUST query upstream live (total:0, cached:nil), NEVER returning stale hit1!
	afterInvalidation := invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if afterInvalidation["data"].(map[string]any)["cached"] != nil ||
		afterInvalidation["data"].(map[string]any)["total"] != float64(0) || fs.calls != 3 {
		t.Fatalf("stale positive cache survived empty refresh with empty_cache_ttl_hours=0! calls=%d res=%+v", fs.calls, afterInvalidation)
	}

	// Also test 0-candidate nil-error empty return invalidating positive cache when empty_cache_ttl_hours=0.
	fs.err = nil
	fs.results = []aiying.Candidate{{Title: "盗梦空间 4K", URL: "https://115cdn.com/s/hit2", Kind: "115"}}
	_ = invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27206},
	}, false, false)
	fs.results = []aiying.Candidate{}
	_ = invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27206, "refresh": true},
	}, false, false)
	beforeZeroSliceCheck := fs.calls
	checkZeroSlice := invokeJSON(t, svc, cfgEmptyZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27206},
	}, false, false)
	if checkZeroSlice["data"].(map[string]any)["cached"] != nil ||
		checkZeroSlice["data"].(map[string]any)["total"] != float64(0) || fs.calls != beforeZeroSliceCheck+1 {
		t.Fatalf("stale positive cache survived 0-item refresh! calls=%d res=%+v", fs.calls, checkZeroSlice)
	}

	// Scenario B (Reverse): Had empty cached result -> search_cache_ttl_hours=0 + refresh:true returns hit ->
	// next normal search MUST NOT hit stale empty cache!
	cfgHitZero := validConfigMap(map[string]any{
		"search_cache_ttl_hours": 0,
		"empty_cache_ttl_hours":  72,
	})
	fs.results = nil
	fs.err = resources.NoMatch
	_ = invokeJSON(t, svc, cfgHitZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 108545},
	}, false, false)
	// Confirm empty cache hits.
	beforeEmpHit := fs.calls
	empCached := invokeJSON(t, svc, cfgHitZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 108545},
	}, false, false)
	if empCached["data"].(map[string]any)["cached"] != true || fs.calls != beforeEmpHit {
		t.Fatalf("expected empty cache hit: %+v", empCached)
	}
	// Upstream now has resource; refresh:true under search_cache_ttl_hours=0 MUST delete old empty cache!
	fs.err = nil
	fs.results = []aiying.Candidate{{Title: "三体 S01 4K", URL: "https://115cdn.com/s/santi_new", Kind: "115"}}
	refHit := invokeJSON(t, svc, cfgHitZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 108545, "refresh": true},
	}, false, false)
	if refHit["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("refresh hit failed: %+v", refHit)
	}
	beforeNextNormal := fs.calls
	nextNormal := invokeJSON(t, svc, cfgHitZero, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 108545},
	}, false, false)
	if nextNormal["data"].(map[string]any)["cached"] != nil ||
		nextNormal["data"].(map[string]any)["total"] != float64(1) || fs.calls != beforeNextNormal+1 {
		t.Fatalf("stale empty cache survived positive refresh with search_cache_ttl_hours=0! calls=%d res=%+v", fs.calls, nextNormal)
	}
}

func TestSlugIsolatesAccessCodeContextAndRetainsLongestResourceTTL(t *testing.T) {
	now := time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }
	ctx := context.Background()

	// Search 1 (title="版本A") returns 115 URL with accessCode="ab12" and long TTL (168h -> resource 169h).
	fs.results = []aiying.Candidate{{
		Title:    "盗梦空间 版本A",
		URL:      "https://115cdn.com/s/sharedcode",
		Password: "ab12",
		Kind:     "115",
	}}
	s1 := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 168}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "版本A"},
	}, false, false)
	slugA := s1["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)

	// Search 2 (title="版本B") returns the SAME 115 URL with DIFFERENT accessCode="cd34" (and another with "").
	fs.results = []aiying.Candidate{
		{
			Title:    "盗梦空间 版本B",
			URL:      "https://115cdn.com/s/sharedcode",
			Password: "cd34",
			Kind:     "115",
		},
		{
			Title:    "盗梦空间 无码版",
			URL:      "https://115cdn.com/s/sharedcode",
			Password: "",
			Kind:     "115",
		},
	}
	s2 := invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 1}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "版本B"},
	}, false, false)
	itemsB := s2["data"].(map[string]any)["items"].([]any)
	slugB := itemsB[0].(map[string]any)["slug"].(string)
	slugEmpty := itemsB[1].(map[string]any)["slug"].(string)

	if slugA == slugB || slugA == slugEmpty || slugB == slugEmpty {
		t.Fatalf("expected distinct slugs per accessCode, got slugA=%q slugB=%q slugEmpty=%q", slugA, slugB, slugEmpty)
	}
	// Different mediaType or tmdbId also produces distinct slugs.
	cBase := aiying.Candidate{Kind: "115", URL: "https://115cdn.com/s/sharedcode", Password: "ab12"}
	if makeSlug("movie", 27205, cBase) == makeSlug("tv", 27205, cBase) ||
		makeSlug("movie", 27205, cBase) == makeSlug("movie", 99999, cBase) {
		t.Fatal("expected mediaType and tmdbId to isolate resource slugs")
	}

	// Unlocking slugA STILL returns "ab12" (never overwritten by "cd34" or "")!
	uA := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugA},
	}, false, false)
	if uA["ok"] != true || uA["data"].(map[string]any)["accessCode"] != "ab12" ||
		uA["data"].(map[string]any)["fullUrl"] != "https://115cdn.com/s/sharedcode?password=ab12" {
		t.Fatalf("slugA passcode was overwritten: %+v", uA)
	}
	uB := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugB},
	}, false, false)
	if uB["ok"] != true || uB["data"].(map[string]any)["accessCode"] != "cd34" {
		t.Fatalf("slugB passcode mismatch: %+v", uB)
	}

	// Re-writing slugA under a short 1h search_cache TTL MUST NOT shorten slugA's 169h resource_cache TTL!
	fs.results = []aiying.Candidate{{
		Title:    "盗梦空间 版本A",
		URL:      "https://115cdn.com/s/sharedcode",
		Password: "ab12",
		Kind:     "115",
	}}
	_ = invokeJSON(t, svc, validConfigMap(map[string]any{"search_cache_ttl_hours": 1}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "短TTL重查"},
	}, false, false)
	resA, ok, err := svc.db.GetResource(ctx, slugA, now)
	if err != nil || !ok || resA.ExpiresAt.Sub(now) != 169*time.Hour {
		t.Fatalf("short TTL write shortened slugA 169h expiry: got=%v ok=%v err=%v", resA.ExpiresAt.Sub(now), ok, err)
	}
}

func TestTaggingAndScoringRejectNegatedTechSpecsAndSynopsis(t *testing.T) {
	// 1. Negative descriptions/remarks produce ZERO false technical tags and ZERO bonus points!
	negCandidate := aiying.Candidate{
		Title:   "普通版资源",
		Kind:    "115",
		RawText: "简介：不含4K / 非HDR / 无杜比视界 | 备注：不是原盘 不支持Atmos 没有中字 no TrueHD non-REMUX nonHDR 无特效",
	}
	negTags := extractTags(negCandidate, "movie")
	if len(negTags) != 0 {
		t.Fatalf("expected 0 technical tags on negated/synopsis text, got %+v", negTags)
	}
	if gotScore := scoreItem("115", negTags); gotScore != 1000 {
		t.Fatalf("expected pure base score 1000 with 0 false bonuses, got %d", gotScore)
	}

	// Mixed positive + negated: keeps ONLY positive 1080P, rejects negated 4K/HDR/DV/Atmos/中字!
	mixedCandidate := aiying.Candidate{
		Title:   "盗梦空间 1080P",
		Kind:    "115",
		RawText: "不含4K 非HDR 无杜比视界 没有中字 no Atmos",
	}
	mixedTags := extractTags(mixedCandidate, "movie")
	if len(mixedTags) != 1 || mixedTags[0].Label != "1080P" {
		t.Fatalf("expected only [1080P], got %+v", mixedTags)
	}
	if gotScore := scoreItem("115", mixedTags); gotScore != 1020 {
		t.Fatalf("expected 1020 (1000 + 20 for 1080P), got %d", gotScore)
	}

	// 2. Positive control (including titles containing 无 / No / Non- not negating tech keywords):
	//    full tags and full bonus score preserved!
	posCandidate := aiying.Candidate{
		Title:   "无间道 / No Time to Die / Non-Stop 4K HDR 杜比视界 原盘 REMUX Atmos 国粤双语 特效 中字",
		Kind:    "115",
		RawText: "4K HDR 杜比视界 原盘 REMUX Atmos 国粤双语 特效 中字",
	}
	posTags := extractTags(posCandidate, "movie")
	posSet := map[string]bool{}
	for _, tg := range posTags {
		posSet[tg.Label] = true
	}
	for _, want := range []string{"4K", "杜比视界", "HDR", "REMUX", "原盘", "Atmos", "国粤双语", "中字", "特效"} {
		if !posSet[want] {
			t.Fatalf("positive control lost tag %q: %+v", want, posTags)
		}
	}
	if gotScore := scoreItem("115", posTags); gotScore <= 1080 {
		t.Fatalf("expected full positive bonus score > 1080, got %d", gotScore)
	}

	// 3. P2-②: Clause-scoped negation covers parallel specs ("备注：无 4K HDR", "不含 4K/HDR/杜比视界",
	//    "no 4K HDR Atmos") until clause boundary or positive turn word ("无杜比视界，含4K HDR", "无4K但有1080P 中字").
	for _, negClause := range []string{
		"备注：无 4K HDR",
		"备注：不含 4K/HDR/杜比视界",
		"说明：没有 4K HDR REMUX 原盘 Atmos",
		"no 4K HDR Dolby Vision TrueHD",
		"non-4K HDR REMUX",
	} {
		tags := extractTags(aiying.Candidate{Title: "盗梦空间", Kind: "115", RawText: negClause}, "movie")
		if len(tags) != 0 || scoreItem("115", tags) != 1000 {
			t.Fatalf("clause %q leaked positive tags=%+v score=%d", negClause, tags, scoreItem("115", tags))
		}
	}

	commaTurnTags := extractTags(aiying.Candidate{
		Title:   "盗梦空间",
		Kind:    "115",
		RawText: "备注：无杜比视界，含4K HDR",
	}, "movie")
	var commaLabels []string
	for _, tg := range commaTurnTags {
		commaLabels = append(commaLabels, tg.Label)
	}
	if !reflect.DeepEqual(commaLabels, []string{"4K", "HDR"}) || scoreItem("115", commaTurnTags) != 1050 {
		t.Fatalf("expected [4K HDR] (score 1050) for '无杜比视界，含4K HDR', got %+v score=%d", commaTurnTags, scoreItem("115", commaTurnTags))
	}

	wordTurnTags := extractTags(aiying.Candidate{
		Title:   "盗梦空间",
		Kind:    "115",
		RawText: "备注：无 4K HDR 但有 1080P 中字",
	}, "movie")
	var wordLabels []string
	for _, tg := range wordTurnTags {
		wordLabels = append(wordLabels, tg.Label)
	}
	if !reflect.DeepEqual(wordLabels, []string{"1080P", "中字"}) || scoreItem("115", wordTurnTags) != 1025 {
		t.Fatalf("expected [1080P 中字] (score 1025) for '无 4K HDR 但有 1080P 中字', got %+v score=%d", wordTurnTags, scoreItem("115", wordTurnTags))
	}

	// 4. P2-③: Per-field negation scope boundaries: Title="测试片 无4K" + RawText="1080P 中字"
	//    MUST NOT tag 4K, MUST tag 1080P and 中字 (score 1025), and trailing bare "无" in Title
	//    MUST NOT cross field boundary either, while "备注：无 4K HDR" still tags neither!
	crossFieldTags := extractTags(aiying.Candidate{
		Title:   "测试片 无4K",
		Kind:    "115",
		RawText: "1080P 中字",
	}, "movie")
	var crossLabels []string
	for _, tg := range crossFieldTags {
		crossLabels = append(crossLabels, tg.Label)
	}
	if !reflect.DeepEqual(crossLabels, []string{"1080P", "中字"}) || scoreItem("115", crossFieldTags) != 1025 {
		t.Fatalf("Title='测试片 无4K' swallowed RawText='1080P 中字': got %+v score=%d", crossFieldTags, scoreItem("115", crossFieldTags))
	}

	bareNegEndTags := extractTags(aiying.Candidate{
		Title:   "某剧 虚无",
		Kind:    "115",
		RawText: "1080P 中字",
	}, "movie")
	var bareLabels []string
	for _, tg := range bareNegEndTags {
		bareLabels = append(bareLabels, tg.Label)
	}
	if !reflect.DeepEqual(bareLabels, []string{"1080P", "中字"}) {
		t.Fatalf("trailing '无' in Title crossed newline boundary into RawText: got %+v", bareNegEndTags)
	}
}

func TestWrappedPasscodeDesensitizationDuplicatePageNoCacheAndHashedTitleCacheKey(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 7, 7, 12, 0, 0, 0, time.UTC)

	// 1. P1-① + P2-③: Wrapped passcodes with spaces ("pwd=[ ab12 ]", "提取码：【 cd34 】", "receive_code: [ef56]")
	//    NEVER leak into Title, Remark, RawText, items_json, OR SQLite search_cache.cache_key!
	fs := &fakeSearcher{
		results: []aiying.Candidate{{
			Title:    "盗梦空间 4K pwd=[ ab12 ] pwd=( cd34 ) 提取码：【 ef56 】 receive_code: [gh78]",
			URL:      "https://115cdn.com/s/wrap_sec",
			Password: "ab12",
			Kind:     "115",
			Size:     "18.5GB",
			RawText:  "盗梦空间 4K password={ ij90 } 访问码：「 kl12 」",
		}},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }

	dirtyCallerTitle := "盗梦空间 pwd=[ caller_sec ] https://115cdn.com/s/caller_url"
	res := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": dirtyCallerTitle},
	}, false, false)
	if res["ok"] != true {
		t.Fatalf("search failed: %+v", res)
	}
	respRaw, _ := json.Marshal(res)
	keyDirty := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, dirtyCallerTitle)
	keyEmpty := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "")
	keyAlias := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "全面启动")

	if !strings.HasSuffix(keyEmpty, "|t=-") {
		t.Fatalf("expected empty title cache_key to end with |t=-, got %q", keyEmpty)
	}
	if keyDirty == keyEmpty || keyDirty == keyAlias || keyEmpty == keyAlias {
		t.Fatalf("expected distinct hashed title cache_keys, got dirty=%q empty=%q alias=%q", keyDirty, keyEmpty, keyAlias)
	}
	sc, found, err := svc.db.GetSearchCache(ctx, keyDirty, now)
	if err != nil || !found {
		t.Fatalf("expected search_cache entry under hashed title key: found=%v err=%v", found, err)
	}
	for _, secret := range []string{
		"盗梦空间", "caller_sec", "caller_url", "115cdn", "https://", "pwd",
	} {
		if strings.Contains(keyDirty, secret) || strings.Contains(sc.CacheKey, secret) {
			t.Fatalf("search_cache.cache_key leaked plaintext %q: %s", secret, sc.CacheKey)
		}
	}
	for _, secret := range []string{
		"ab12", "cd34", "ef56", "gh78", "ij90", "kl12",
		"pwd", "receive_code", "password", "提取码", "访问码",
	} {
		if strings.Contains(string(respRaw), secret) {
			t.Fatalf("display response leaked wrapped passcode token %q: %s", secret, respRaw)
		}
		if strings.Contains(sc.ItemsJSON, secret) {
			t.Fatalf("search_cache.items_json leaked wrapped passcode token %q: %s", secret, sc.ItemsJSON)
		}
	}

	// 2. P1-⑤: Duplicate page content with matching page number ("第 2 页") while "下一页" button STILL exists
	//    MUST set Complete=false, return Page 1 items to caller, and write 0 rows to search_cache!
	dupPage1 := aiying.Message{
		ID:   201,
		Text: "第 1 页\n盗梦空间 4K https://115cdn.com/s/dup_p1?password=aa11",
		Buttons: []aiying.Button{
			{Text: "下一页", Data: "page:0123456789abcdef:2"},
		},
	}
	dupPage2StillHasNext := aiying.Message{
		ID:   201,
		Text: "第 2 页\n盗梦空间 4K https://115cdn.com/s/dup_p1?password=aa11",
		Buttons: []aiying.Button{
			{Text: "下一页", Data: "page:0123456789abcdef:3"},
		},
	}
	dupDB, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dupDB.Close() })
	dupEngine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{dupPage1, dupPage2StillHasNext}}, nil
	})
	dupSvc := &Service{
		db:     dupDB,
		search: dupEngine,
		engine: dupEngine,
		now:    func() time.Time { return now },
	}
	dupRes := invokeJSON(t, dupSvc, validConfigMap(map[string]any{"max_pages": 3}), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "盗梦空间"},
	}, false, false)
	if dupRes["ok"] != true || dupRes["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("expected Page 1 item returned on duplicate Page 2 abort, got %+v", dupRes)
	}
	if cnt, err := dupDB.CountSearchCache(ctx); err != nil || cnt != 0 {
		t.Fatalf("duplicate page abort while next-page existed MUST NOT write search_cache: count=%d err=%v", cnt, err)
	}

	// 3. Round-3 P1-① + P2-③ E2E through Service: full-width/NBSP/zero-width wrapped passcodes
	//    ("pwd=[　ab12　]", "提取码：【\u00a0xy89\u3000】") leave ZERO trace in response or search_cache.items_json,
	//    and Title="测试片 无4K" + RawText="1080P 中字" scores 1025 with [1080P, 中字] in Service output!
	uFS := &fakeSearcher{
		results: []aiying.Candidate{{
			Title:    "测试片 无4K pwd=[　ab12　] 提取码：【\u00a0xy89\u3000】",
			URL:      "https://115cdn.com/s/unicode_sec",
			Password: "ab12",
			Kind:     "115",
			Size:     "8.5GB",
			RawText:  "1080P 中字 receive_code=[\u200brc99\u3000]",
		}},
	}
	uSvc, _ := newTestService(t, uFS)
	uSvc.now = func() time.Time { return now }
	uRes := invokeJSON(t, uSvc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205, "title": "测试片"},
	}, false, false)
	if uRes["ok"] != true {
		t.Fatalf("unicode search failed: %+v", uRes)
	}
	uRespBytes, _ := json.Marshal(uRes)
	uKey := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "测试片")
	uSC, uFound, uErr := uSvc.db.GetSearchCache(ctx, uKey, now)
	if uErr != nil || !uFound {
		t.Fatalf("expected cached entry: found=%v err=%v", uFound, uErr)
	}
	for _, secret := range []string{"ab12", "xy89", "rc99", "pwd", "提取码", "receive_code", "\u3000", "\u00a0", "\u200b"} {
		if strings.Contains(string(uRespBytes), secret) || strings.Contains(uSC.ItemsJSON, secret) {
			t.Fatalf("Unicode-space wrapped passcode %q leaked into response or items_json: resp=%s items_json=%s",
				secret, uRespBytes, uSC.ItemsJSON)
		}
	}
	uItem := uRes["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if uItem["score"] != float64(1025) {
		t.Fatalf("expected score 1025 (1000 + 1080P:20 + 中字:5, no 4K), got %v (item=%+v)", uItem["score"], uItem)
	}

	// 4. Round-4 P1-② E2E through Engine + Service + search_cache:
	//    "片名：影片 https://example.test/x，提取码：【　ab12　】" + generic button preserves title "影片",
	//    unlocks passcode "ab12", and leaks ZERO "ab12" into Title, response JSON, or search_cache.items_json!
	punctMsg := aiying.Message{
		ID:   301,
		Text: "第 1 页\n片名：影片 https://example.test/x，提取码：【　ab12　】",
		Buttons: []aiying.Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r4_punct_115"},
		},
	}
	punctDB, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = punctDB.Close() })
	punctEngine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{punctMsg}}, nil
	})
	punctSvc := &Service{
		db:     punctDB,
		search: punctEngine,
		engine: punctEngine,
		now:    func() time.Time { return now },
	}
	punctRes := invokeJSON(t, punctSvc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 27205},
	}, false, false)
	if punctRes["ok"] != true || punctRes["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("punct search failed: %+v", punctRes)
	}
	punctItem := punctRes["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if punctItem["title"] != "影片" {
		t.Fatalf("expected title='影片', got %q (full=%+v)", punctItem["title"], punctItem)
	}
	punctRespRaw, _ := json.Marshal(punctRes)
	punctKey := buildSearchCacheKey("movie", 27205, "ayclub_bot", true, 3, 50, 0, nil, "")
	punctSC, punctFound, punctErr := punctDB.GetSearchCache(ctx, punctKey, now)
	if punctErr != nil || !punctFound {
		t.Fatalf("expected search_cache row: found=%v err=%v", punctFound, punctErr)
	}
	for _, secret := range []string{"ab12", "提取码", "example.test", "https://", "\u3000"} {
		if strings.Contains(string(punctRespRaw), secret) || strings.Contains(punctSC.ItemsJSON, secret) {
			t.Fatalf("punct URL/passcode leaked %q into response=%s or items_json=%s", secret, punctRespRaw, punctSC.ItemsJSON)
		}
	}
	punctUnlock := invokeJSON(t, punctSvc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": punctItem["slug"].(string)},
	}, false, false)
	if punctUnlock["ok"] != true || punctUnlock["data"].(map[string]any)["accessCode"] != "ab12" {
		t.Fatalf("expected unlock accessCode='ab12', got %+v", punctUnlock)
	}

	// 5. Round-5 P1-① + P1-② E2E through Engine + Service + search_cache:
	//    (a) "片名：影片 https://example.test/x提取码 ab12" + generic button -> zero "ab12" in Title / items_json, unlockable as "ab12";
	//    (b) "https://example.test/x?note=pwd=ab12" + single 115 button -> button does NOT bind "ab12" (accessCode == "").
	r5NoColonMsg := aiying.Message{
		ID:   302,
		Text: "第 1 页\n片名：影片 https://example.test/x提取码 ab12",
		Buttons: []aiying.Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r5_e2e_nocolon"},
		},
	}
	r5NotePwdMsg := aiying.Message{
		ID:   303,
		Text: "第 1 页\n片名：影片 https://example.test/x?note=pwd=ab12",
		Buttons: []aiying.Button{
			{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r5_e2e_notepwd"},
		},
	}
	var r5Page aiying.Message
	r5DB, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r5DB.Close() })
	r5Svc := &Service{db: r5DB, now: func() time.Time { return now }}

	// (a) Colon-less Chinese passcode label right after URL:
	r5Page = r5NoColonMsg
	r5EngA := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r5Page}}, nil
	})
	r5Svc.search, r5Svc.engine = r5EngA, r5EngA
	resA := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 50001},
	}, false, false)
	rawA, _ := json.Marshal(resA)
	keyA := buildSearchCacheKey("movie", 50001, "ayclub_bot", true, 3, 50, 0, nil, "")
	scA, okA, _ := r5DB.GetSearchCache(ctx, keyA, now)
	if !okA || strings.Contains(string(rawA), "ab12") || strings.Contains(scA.ItemsJSON, "ab12") ||
		strings.Contains(string(rawA), "提取码") || strings.Contains(scA.ItemsJSON, "提取码") {
		t.Fatalf("colon-less passcode leaked into response=%s or items_json=%s", rawA, scA.ItemsJSON)
	}

	// (b) English ?note=pwd=ab12 inside non-115 URL MUST NOT bind ab12 to 115 button:
	r5Page = r5NotePwdMsg
	r5EngB := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r5Page}}, nil
	})
	r5Svc.search, r5Svc.engine = r5EngB, r5EngB
	resB := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 50002},
	}, false, false)
	slugB := resB["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)
	unlockB := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugB},
	}, false, false)
	if unlockB["ok"] != true || unlockB["data"].(map[string]any)["accessCode"] != "" {
		t.Fatalf("non-115 ?note=pwd=ab12 wrongly bound to 115 button: %+v", unlockB)
	}

	// 6. Round-6 P1-① + P1-② E2E through Engine + Service + search_cache:
	//    - "片名：影片 https://example.test/x密码【　ab12　】" + generic button -> zero "ab12" in Title / items_json;
	//    - "片名：影片 https://example.test/x,pwd=[ ab12 ]" + generic button -> zero "ab12" in Title / items_json;
	//    - "片名：影片 https://example.test/x?note=提取码=ab12" + single 115 button -> button accessCode == ""!
	for idx, outOfQueryText := range []string{
		"第 1 页\n片名：影片 https://example.test/x密码【　ab12　】",
		"第 1 页\n片名：影片 https://example.test/x,pwd=[ ab12 ]",
	} {
		msg := aiying.Message{
			ID:      int32(310 + idx),
			Text:    outOfQueryText,
			Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: fmt.Sprintf("https://115cdn.com/s/r6_out_%d", idx)}},
		}
		eng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			return &e2eConv{pages: []aiying.Message{msg}}, nil
		})
		r5Svc.search, r5Svc.engine = eng, eng
		tmdbID := 60001 + idx
		resOut := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		rawOut, _ := json.Marshal(resOut)
		keyOut := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
		scOut, okOut, _ := r5DB.GetSearchCache(ctx, keyOut, now)
		if !okOut {
			t.Fatalf("expected search_cache entry for %q", outOfQueryText)
		}
		for _, secret := range []string{"ab12", "密码", "pwd", "example.test", "https://"} {
			if strings.Contains(string(rawOut), secret) || strings.Contains(scOut.ItemsJSON, secret) {
				t.Fatalf("text %q leaked %q into response=%s or items_json=%s", outOfQueryText, secret, rawOut, scOut.ItemsJSON)
			}
		}
	}

	inQueryCNMsg := aiying.Message{
		ID:      320,
		Text:    "第 1 页\n片名：影片 https://example.test/x?note=提取码=ab12",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r6_inquery_cn"}},
	}
	engInQuery := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{inQueryCNMsg}}, nil
	})
	r5Svc.search, r5Svc.engine = engInQuery, engInQuery
	resInQ := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 60010},
	}, false, false)
	slugInQ := resInQ["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)
	unlockInQ := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugInQ},
	}, false, false)
	if unlockInQ["ok"] != true || unlockInQ["data"].(map[string]any)["accessCode"] != "" {
		t.Fatalf("in-query ?note=提取码=ab12 wrongly bound to 115 button: %+v", unlockInQ)
	}

	// 7. Round-7 P1 E2E through Engine + Service + search_cache + unlock:
	//    (a) "片名：影片 https://example.test/x?ref=1提取码 ab12" + generic 115 button:
	//        zero "ab12" in Title / response / search_cache.items_json, and unlock returns accessCode == "ab12";
	//    (b) Anti-regression: "?note=提取码=ab12", "?note=pwd=ab12", "?note=pwd=[ ab12 ]" + single 115 button:
	//        unlock returns accessCode == "" AND zero "ab12" in Title / response / search_cache.items_json!
	r7OutMsg := aiying.Message{
		ID:      330,
		Text:    "第 1 页\n片名：影片 https://example.test/x?ref=1提取码 ab12",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r7_e2e_ref_out"}},
	}
	r7OutEng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r7OutMsg}}, nil
	})
	r5Svc.search, r5Svc.engine = r7OutEng, r7OutEng
	resR7Out := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 70001},
	}, false, false)
	rawR7Out, _ := json.Marshal(resR7Out)
	keyR7Out := buildSearchCacheKey("movie", 70001, "ayclub_bot", true, 3, 50, 0, nil, "")
	scR7Out, okR7Out, _ := r5DB.GetSearchCache(ctx, keyR7Out, now)
	if !okR7Out {
		t.Fatalf("expected search_cache entry for Round-7 post-query passcode case")
	}
	for _, secret := range []string{"ab12", "提取码", "example.test", "https://", "ref=1"} {
		if strings.Contains(string(rawR7Out), secret) || strings.Contains(scR7Out.ItemsJSON, secret) {
			t.Fatalf("post-query passcode leaked %q into response=%s or items_json=%s", secret, rawR7Out, scR7Out.ItemsJSON)
		}
	}
	slugR7Out := resR7Out["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)
	unlockR7Out := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugR7Out},
	}, false, false)
	if unlockR7Out["ok"] != true || unlockR7Out["data"].(map[string]any)["accessCode"] != "ab12" {
		t.Fatalf("expected post-query out-of-URL passcode 'ab12' on unlock, got %+v", unlockR7Out)
	}

	for idx, inQueryText := range []string{
		"第 1 页\n片名：影片 https://example.test/x?note=提取码=ab12",
		"第 1 页\n片名：影片 https://example.test/x?note=pwd=ab12",
		"第 1 页\n片名：影片 https://example.test/x?note=pwd=[ ab12 ]",
	} {
		msg := aiying.Message{
			ID:      int32(340 + idx),
			Text:    inQueryText,
			Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: fmt.Sprintf("https://115cdn.com/s/r7_inquery_%d", idx)}},
		}
		eng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			return &e2eConv{pages: []aiying.Message{msg}}, nil
		})
		r5Svc.search, r5Svc.engine = eng, eng
		tmdbID := 70010 + idx
		resQ := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		rawQ, _ := json.Marshal(resQ)
		keyQ := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
		scQ, okQ, _ := r5DB.GetSearchCache(ctx, keyQ, now)
		if !okQ {
			t.Fatalf("expected search_cache entry for %q", inQueryText)
		}
		for _, secret := range []string{"ab12", "提取码", "pwd", "example.test", "https://"} {
			if strings.Contains(string(rawQ), secret) || strings.Contains(scQ.ItemsJSON, secret) {
				t.Fatalf("in-query text %q leaked %q into response=%s or items_json=%s", inQueryText, secret, rawQ, scQ.ItemsJSON)
			}
		}
		itemQ := resQ["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		if itemQ["title"] != "影片" {
			t.Fatalf("in-query text %q produced unexpected title=%q", inQueryText, itemQ["title"])
		}
		unlockQ := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "unlock",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"slug": itemQ["slug"].(string)},
		}, false, false)
		if unlockQ["ok"] != true || unlockQ["data"].(map[string]any)["accessCode"] != "" {
			t.Fatalf("in-query text %q wrongly bound accessCode to 115 button: %+v", inQueryText, unlockQ)
		}
	}

	// 8. Round-8 P1 E2E through Engine + Service + search_cache + unlock:
	//    - "片名：影片 无需密码 https://example.test/x?key=ab12"
	//    - "片名：影片 密码：https://example.test/x?key=ab12"
	//    - "片名：影片 无密码 magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	//    All paired with a generic 115 button MUST leave ZERO "example.test", "://", ":?",
	//    "magnet", "btih", or "ab12" in Title / response JSON / search_cache.items_json,
	//    and unlock on the 115 resource MUST return accessCode == ""!
	for idx, schemeText := range []string{
		"第 1 页\n片名：影片 无需密码 https://example.test/x?key=ab12",
		"第 1 页\n片名：影片 密码：https://example.test/x?key=ab12",
		"第 1 页\n片名：影片 无密码 magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
	} {
		btnURL := fmt.Sprintf("https://115cdn.com/s/r8_scheme_%d", idx)
		msg := aiying.Message{
			ID:      int32(360 + idx),
			Text:    schemeText,
			Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: btnURL}},
		}
		eng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			return &e2eConv{pages: []aiying.Message{msg}}, nil
		})
		r5Svc.search, r5Svc.engine = eng, eng
		tmdbID := 80001 + idx
		resS := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		if resS["ok"] != true {
			t.Fatalf("scheme guard E2E search failed for %q: %+v", schemeText, resS)
		}
		rawS, _ := json.Marshal(resS)
		keyS := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
		scS, okS, _ := r5DB.GetSearchCache(ctx, keyS, now)
		if !okS {
			t.Fatalf("expected search_cache entry for %q", schemeText)
		}
		for _, forbidden := range []string{"example.test", "://", ":?", "ab12", "magnet:?", "btih", "0123456789abcdef"} {
			if strings.Contains(strings.ToLower(string(rawS)), forbidden) || strings.Contains(strings.ToLower(scS.ItemsJSON), forbidden) {
				t.Fatalf("text %q leaked %q into response=%s or items_json=%s", schemeText, forbidden, rawS, scS.ItemsJSON)
			}
		}
		var slug115 string
		for _, rawIt := range resS["data"].(map[string]any)["items"].([]any) {
			it := rawIt.(map[string]any)
			if it["panType"] == "115" {
				slug115 = it["slug"].(string)
				if !strings.Contains(it["title"].(string), "影片") {
					t.Fatalf("text %q lost '影片' in 115 item title=%q", schemeText, it["title"])
				}
			}
		}
		if slug115 == "" {
			t.Fatalf("expected 115 button item for %q, got %+v", schemeText, resS)
		}
		unlockS := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "unlock",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"slug": slug115},
		}, false, false)
		if unlockS["ok"] != true || unlockS["data"].(map[string]any)["accessCode"] != "" {
			t.Fatalf("text %q wrongly bound accessCode to 115 button: %+v", schemeText, unlockS)
		}
	}

	// 9. Round-9 P1 E2E through Engine + Service + search_cache + unlock:
	//    (a) "片名：虚无 提取码 ab12" and "片名：虚无提取码 ab12" + single generic 115 button:
	//        unlock returns accessCode == "ab12" AND zero "ab12" in Title / response JSON / search_cache.items_json;
	//    (b) Anti-regression: "片名：影片 无需密码 https://example.test/x?key=ab12" and "片名：影片 无需密码 1080P"
	//        + single generic 115 button: unlock returns accessCode == "" and zero URL/secret leak!
	for idx, xuwuText := range []string{
		"第 1 页\n片名：虚无 提取码 ab12",
		"第 1 页\n片名：虚无提取码 ab12",
	} {
		msg := aiying.Message{
			ID:      int32(380 + idx),
			Text:    xuwuText,
			Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: fmt.Sprintf("https://115cdn.com/s/r9_xuwu_%d", idx)}},
		}
		eng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			return &e2eConv{pages: []aiying.Message{msg}}, nil
		})
		r5Svc.search, r5Svc.engine = eng, eng
		tmdbID := 90001 + idx
		resXW := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		if resXW["ok"] != true {
			t.Fatalf("xuwu search failed for %q: %+v", xuwuText, resXW)
		}
		rawXW, _ := json.Marshal(resXW)
		keyXW := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
		scXW, okXW, _ := r5DB.GetSearchCache(ctx, keyXW, now)
		if !okXW {
			t.Fatalf("expected search_cache entry for %q", xuwuText)
		}
		for _, secret := range []string{"ab12", "提取码"} {
			if strings.Contains(string(rawXW), secret) || strings.Contains(scXW.ItemsJSON, secret) {
				t.Fatalf("text %q leaked %q into response=%s or items_json=%s", xuwuText, secret, rawXW, scXW.ItemsJSON)
			}
		}
		itemXW := resXW["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		if itemXW["title"] != "虚无" {
			t.Fatalf("text %q expected title='虚无', got %q", xuwuText, itemXW["title"])
		}
		unlockXW := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "unlock",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"slug": itemXW["slug"].(string)},
		}, false, false)
		if unlockXW["ok"] != true || unlockXW["data"].(map[string]any)["accessCode"] != "ab12" {
			t.Fatalf("text %q expected unlock accessCode='ab12', got %+v", xuwuText, unlockXW)
		}
	}

	for idx, negText := range []string{
		"第 1 页\n片名：影片 无需密码 https://example.test/x?key=ab12",
		"第 1 页\n片名：影片 无需密码 1080P",
	} {
		msg := aiying.Message{
			ID:      int32(390 + idx),
			Text:    negText,
			Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: fmt.Sprintf("https://115cdn.com/s/r9_neg_%d", idx)}},
		}
		eng := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			return &e2eConv{pages: []aiying.Message{msg}}, nil
		})
		r5Svc.search, r5Svc.engine = eng, eng
		tmdbID := 90010 + idx
		resNeg := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"mediaType": "movie", "tmdbId": tmdbID},
		}, false, false)
		rawNeg, _ := json.Marshal(resNeg)
		keyNeg := buildSearchCacheKey("movie", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, "")
		scNeg, okNeg, _ := r5DB.GetSearchCache(ctx, keyNeg, now)
		if !okNeg {
			t.Fatalf("expected search_cache entry for %q", negText)
		}
		for _, forbidden := range []string{"example.test", "://", "ab12"} {
			if strings.Contains(strings.ToLower(string(rawNeg)), forbidden) || strings.Contains(strings.ToLower(scNeg.ItemsJSON), forbidden) {
				t.Fatalf("text %q leaked %q into response=%s or items_json=%s", negText, forbidden, rawNeg, scNeg.ItemsJSON)
			}
		}
		itemNeg := resNeg["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
		unlockNeg := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
			"action":  "unlock",
			"actor":   map[string]any{"fbzUserId": "u-1"},
			"payload": map[string]any{"slug": itemNeg["slug"].(string)},
		}, false, false)
		if unlockNeg["ok"] != true || unlockNeg["data"].(map[string]any)["accessCode"] != "" {
			t.Fatalf("text %q expected unlock accessCode=='', got %+v", negText, unlockNeg)
		}
	}

	// 10. Round-10 P2-① E2E through Engine + Service + search_cache + tagging/scoring:
	//     - "片名：影片 无需密码 1080P" retains "1080P" resolution tag, unlocks accessCode == "",
	//       and scores strictly +20 higher than the equivalent non-1080P item "片名：影片 无需密码"!
	//     - "片名：影片 无需密码 ab12" still strips "ab12" from response and search_cache.items_json (accessCode == "");
	//     - "片名：虚无 提取码 ab12" still strips "ab12" from response and search_cache.items_json and unlocks accessCode == "ab12".
	r10With1080Msg := aiying.Message{
		ID:      401,
		Text:    "第 1 页\n片名：影片 无需密码 1080P",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_with_1080p"}},
	}
	r10PlainMsg := aiying.Message{
		ID:      402,
		Text:    "第 1 页\n片名：影片 无需密码",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_plain_nopass"}},
	}

	eng1080 := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r10With1080Msg}}, nil
	})
	r5Svc.search, r5Svc.engine = eng1080, eng1080
	res1080 := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 100001},
	}, false, false)

	engPlain := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r10PlainMsg}}, nil
	})
	r5Svc.search, r5Svc.engine = engPlain, engPlain
	resPlain := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 100002},
	}, false, false)

	item1080 := res1080["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	itemPlain := resPlain["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	has1080Tag := false
	for _, rawTag := range item1080["tags"].([]any) {
		tm := rawTag.(map[string]any)
		if tm["category"] == "resolution" && tm["label"] == "1080P" {
			has1080Tag = true
			break
		}
	}
	if !has1080Tag {
		t.Fatalf("expected '1080P' resolution tag on '片名：影片 无需密码 1080P', got tags=%+v (item=%+v)", item1080["tags"], item1080)
	}
	score1080 := int(item1080["score"].(float64))
	scorePlain := int(itemPlain["score"].(float64))
	if score1080-scorePlain != 20 {
		t.Fatalf("expected 1080P item score (%d) to exceed plain item score (%d) by exactly 20", score1080, scorePlain)
	}

	r10RandAfterNegMsg := aiying.Message{
		ID:      403,
		Text:    "第 1 页\n片名：影片 无需密码 ab12",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_rand_after_neg"}},
	}
	engRandNeg := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r10RandAfterNegMsg}}, nil
	})
	r5Svc.search, r5Svc.engine = engRandNeg, engRandNeg
	resRandNeg := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 100003},
	}, false, false)
	rawRandNeg, _ := json.Marshal(resRandNeg)
	scRandNeg, okRandNeg, _ := r5DB.GetSearchCache(ctx, buildSearchCacheKey("movie", 100003, "ayclub_bot", true, 3, 50, 0, nil, ""), now)
	if !okRandNeg || strings.Contains(string(rawRandNeg), "ab12") || strings.Contains(scRandNeg.ItemsJSON, "ab12") {
		t.Fatalf("random token after '无需密码' leaked 'ab12': resp=%s items_json=%s", rawRandNeg, scRandNeg.ItemsJSON)
	}

	r10XuwuMsg := aiying.Message{
		ID:      404,
		Text:    "第 1 页\n片名：虚无 提取码 ab12",
		Buttons: []aiying.Button{{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/r10_xuwu_verify"}},
	}
	engXuwu10 := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
		return &e2eConv{pages: []aiying.Message{r10XuwuMsg}}, nil
	})
	r5Svc.search, r5Svc.engine = engXuwu10, engXuwu10
	resXuwu10 := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "movie", "tmdbId": 100004},
	}, false, false)
	rawXuwu10, _ := json.Marshal(resXuwu10)
	scXuwu10, okXuwu10, _ := r5DB.GetSearchCache(ctx, buildSearchCacheKey("movie", 100004, "ayclub_bot", true, 3, 50, 0, nil, ""), now)
	if !okXuwu10 || strings.Contains(string(rawXuwu10), "ab12") || strings.Contains(scXuwu10.ItemsJSON, "ab12") {
		t.Fatalf("'片名：虚无 提取码 ab12' leaked 'ab12': resp=%s items_json=%s", rawXuwu10, scXuwu10.ItemsJSON)
	}
	slugXuwu10 := resXuwu10["data"].(map[string]any)["items"].([]any)[0].(map[string]any)["slug"].(string)
	unlockXuwu10 := invokeJSON(t, r5Svc, validConfigMap(nil), map[string]any{
		"action":  "unlock",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slugXuwu10},
	}, false, false)
	if unlockXuwu10["ok"] != true || unlockXuwu10["data"].(map[string]any)["accessCode"] != "ab12" {
		t.Fatalf("expected unlock accessCode=='ab12' for '片名：虚无 提取码 ab12', got %+v", unlockXuwu10)
	}
}

func TestPreviewFiles115ContractSortingParentDirSeasonAndCaching(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }

	f115 := &fakeShare115{
		snap: share115.Snapshot{
			ShareTitle: "三体 全季 4K",
			ShareState: 1,
			Files: []share115.File{
				{FileID: "10", Name: "05.nfo", Path: "Season 2/05.nfo", Size: 200, Extension: "nfo", SHA1: ""},
				{FileID: "11", Name: "06.mkv", Path: "Season 2/06.mkv", Size: 2000, Extension: "mkv", SHA1: "AABBCC11"},
				{FileID: "12", Name: "05.ass", Path: "Season 2/05.ass", Size: 300, Extension: "ass", SHA1: ""},
				{FileID: "13", Name: "05.mkv", Path: "Season 2/05.mkv", Size: 5000, Extension: "mkv", SHA1: "DDEEFF22"},
				{FileID: "14", Name: "EP07.mkv", Path: "S02/EP07.mkv", Size: 4000, Extension: "mkv", SHA1: "112233AA"},
				{FileID: "15", Name: "第08集.mkv", Path: "第2季/第08集.mkv", Size: 4500, Extension: "mkv", SHA1: ""},
				{FileID: "16", Name: "Show.S01E05.mkv", Path: "Season 2/Show.S01E05.mkv", Size: 3500, Extension: "mkv", SHA1: ""},
			},
		},
	}
	svc.share115 = f115

	slug := "aiying-115-previewtest"
	if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
		Slug:       slug,
		Kind:       "115",
		PanType:    "115",
		URL:        "https://115cdn.com/s/shareCode99",
		AccessCode: "pwd9",
		FullURL:    "https://115cdn.com/s/shareCode99?password=pwd9",
		Title:      "三体",
		MediaType:  "tv",
		TMDBID:     108545,
		CreatedAt:  now,
		ExpiresAt:  now.Add(24 * time.Hour),
	}}, now); err != nil {
		t.Fatal(err)
	}

	resp := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "preview_files",
		"actor":  map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{
			"slug":            slug,
			"missingEpisodes": []string{"S02E05", "S02E07", "S02E08"},
		},
	}, false, false)
	if resp["ok"] != true {
		t.Fatalf("115 preview_files failed: %+v", resp)
	}
	if f115.Calls() != 1 || f115.lastCode != "shareCode99" || f115.lastPwd != "pwd9" {
		t.Fatalf("unexpected share115 call: calls=%d code=%q pwd=%q", f115.Calls(), f115.lastCode, f115.lastPwd)
	}

	d := resp["data"].(map[string]any)
	if d["provider"] != "115" || d["shareTitle"] != "三体 全季 4K" || d["shareState"] != float64(1) ||
		d["shareStateLabel"] != "正常" || d["resultType"] != "files" || d["validateStatus"] != "valid" ||
		d["validateMessage"] != nil || d["fileCount"] != float64(7) || d["videoCount"] != float64(5) ||
		d["totalBytes"] != float64(19500) || d["matchedMissingCount"] != float64(3) {
		t.Fatalf("unexpected 115 preview top-level contract: %+v", d)
	}
	wantAll := []any{"S01E05", "S02E05", "S02E06", "S02E07", "S02E08"}
	wantMatched := []any{"S02E05", "S02E07", "S02E08"}
	if !reflect.DeepEqual(d["allDetectedEpisodes"], wantAll) || !reflect.DeepEqual(d["matchedMissingEpisodes"], wantMatched) {
		t.Fatalf("episodes mismatch: all=%v matched=%v", d["allDetectedEpisodes"], d["matchedMissingEpisodes"])
	}

	// Verify exact sorting: matchesMissing DESC, isVideo DESC, path ASC, with reassigned 0-based index.
	files := d["files"].([]any)
	wantOrder := []string{
		"S02/EP07.mkv",            // matchesMissing=true, isVideo=true
		"Season 2/05.mkv",         // matchesMissing=true, isVideo=true
		"第2季/第08集.mkv",            // matchesMissing=true, isVideo=true
		"Season 2/05.ass",         // matchesMissing=true, isVideo=false
		"Season 2/06.mkv",         // matchesMissing=false, isVideo=true
		"Season 2/Show.S01E05.mkv", // matchesMissing=false, isVideo=true (explicit S01E05 not overridden!)
		"Season 2/05.nfo",         // matchesMissing=false, isVideo=false (non-media never matched!)
	}
	for i, wantPath := range wantOrder {
		f := files[i].(map[string]any)
		if f["index"] != float64(i) || f["path"] != wantPath {
			t.Fatalf("files[%d] got index=%v path=%v want index=%d path=%q", i, f["index"], f["path"], i, wantPath)
		}
	}
	// Check lowercase sha1 and null sha1, plus fileId string.
	f1 := files[1].(map[string]any)
	if f1["fileId"] != "13" || f1["sha1"] != "ddeeff22" || f1["isVideo"] != true || f1["matchesMissing"] != true {
		t.Fatalf("files[1] contract mismatch: %+v", f1)
	}
	f3 := files[3].(map[string]any)
	if f3["fileId"] != "12" || f3["sha1"] != nil || f3["isSubtitle"] != true || f3["matchesMissing"] != true {
		t.Fatalf("files[3] subtitle contract mismatch: %+v", f3)
	}
	f6 := files[6].(map[string]any)
	if f6["matchesMissing"] != false || len(f6["episodes"].([]any)) != 0 {
		t.Fatalf("non-media .nfo file should not match episodes: %+v", f6)
	}

	// Verify preview_cache row contains NO share URL, share_code, or receive_code.
	cachedPrev, ok, err := svc.db.GetPreviewCache(context.Background(), slug, now)
	if err != nil || !ok {
		t.Fatalf("expected preview_cache row: ok=%v err=%v", ok, err)
	}
	for _, secret := range []string{"115cdn.com", "shareCode99", "pwd9"} {
		if strings.Contains(cachedPrev.FilesJSON, secret) || strings.Contains(cachedPrev.ShareTitle, secret) || strings.Contains(cachedPrev.ValidateMessage, secret) {
			t.Fatalf("preview_cache leaked %q: %+v", secret, cachedPrev)
		}
	}

	// Second call with DIFFERENT missingEpisodes hits preview_cache (0 extra share115 calls) and re-matches!
	resp2 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "preview_files",
		"actor":  map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{
			"slug":            slug,
			"missingEpisodes": []string{"S02E06"},
		},
	}, false, false)
	if resp2["ok"] != true || f115.Calls() != 1 || !reflect.DeepEqual(resp2["data"].(map[string]any)["matchedMissingEpisodes"], []any{"S02E06"}) {
		t.Fatalf("preview_cache hit mismatch: calls=%d resp=%+v", f115.Calls(), resp2)
	}

	// refresh:true bypasses preview_cache and calls share115 again.
	resp3 := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action": "preview_files",
		"actor":  map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{
			"slug":    slug,
			"refresh": true,
		},
	}, false, false)
	if resp3["ok"] != true || f115.Calls() != 2 {
		t.Fatalf("refresh:true did not bypass preview_cache: calls=%d resp=%+v", f115.Calls(), resp3)
	}
}

func TestPreviewFiles115InvalidPasscodeRateLimitUpstreamAndDryRun(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	var logBuf bytes.Buffer
	svc, _ := newTestService(t, &fakeSearcher{})
	svc.now = func() time.Time { return now }
	svc.logger = logx.New(logx.Options{Writer: &logBuf})

	f115 := &fakeShare115{}
	svc.share115 = f115

	seedSlug := func(slug, code, pwd string) {
		t.Helper()
		if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
			Slug:       slug,
			Kind:       "115",
			PanType:    "115",
			URL:        "https://115cdn.com/s/" + code,
			AccessCode: pwd,
			FullURL:    "https://115cdn.com/s/" + code + "?password=" + pwd,
			Title:      "Test Show",
			MediaType:  "tv",
			TMDBID:     42,
			CreatedAt:  now,
			ExpiresAt:  now.Add(24 * time.Hour),
		}}, now); err != nil {
			t.Fatal(err)
		}
	}

	// 1. dryRun & readOnly MUST NOT call webapi.115.com.
	seedSlug("slug-dry", "dryCode1", "dryPwd")
	for _, tc := range []struct {
		name      string
		envDry    bool
		envRO     bool
		payExtra  map[string]any
	}{
		{"envelope dryRun", true, false, nil},
		{"envelope readOnly", false, true, nil},
		{"payload dryRun", false, false, map[string]any{"dryRun": true}},
		{"payload readOnly", false, false, map[string]any{"readOnly": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pl := map[string]any{"slug": "slug-dry"}
			for k, v := range tc.payExtra {
				pl[k] = v
			}
			r := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
				"action":  "preview_files",
				"actor":   map[string]any{"fbzUserId": "u-1"},
				"payload": pl,
			}, tc.envDry, tc.envRO)
			if r["ok"] != true || r["data"].(map[string]any)["dryRun"] != true {
				t.Fatalf("%s unexpected resp: %+v", tc.name, r)
			}
		})
	}
	if f115.Calls() != 0 {
		t.Fatalf("dryRun/readOnly triggered %d share115 calls", f115.Calls())
	}

	// 2. ErrShareInvalid -> okResponse validateStatus=invalid, shareState=0, cached for 60m.
	seedSlug("slug-dead", "deadCode1", "pwd1")
	f115.err = share115.ErrShareInvalid
	deadRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": "slug-dead"},
	}, false, false)
	dd := deadRes["data"].(map[string]any)
	if deadRes["ok"] != true || dd["validateStatus"] != "invalid" || dd["shareState"] != float64(0) ||
		dd["fileCount"] != float64(0) || dd["videoCount"] != float64(0) || len(dd["files"].([]any)) != 0 {
		t.Fatalf("unexpected invalid share preview response: %+v", deadRes)
	}
	// Cached at +45m (60m TTL for invalid shares).
	svc.now = func() time.Time { return now.Add(45 * time.Minute) }
	_ = invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": "slug-dead"},
	}, false, false)
	if f115.Calls() != 1 {
		t.Fatalf("expected invalid share to stay cached at +45m, calls=%d", f115.Calls())
	}
	svc.now = func() time.Time { return now }

	// 3. ErrInvalidPasscode -> okResponse validateStatus=invalid, shareState=0.
	seedSlug("slug-badpwd", "pwdCode1", "badp")
	f115.err = share115.ErrInvalidPasscode
	badPwdRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": "slug-badpwd"},
	}, false, false)
	if badPwdRes["ok"] != true || badPwdRes["data"].(map[string]any)["validateStatus"] != "invalid" ||
		badPwdRes["data"].(map[string]any)["shareState"] != float64(0) {
		t.Fatalf("unexpected invalid passcode response: %+v", badPwdRes)
	}

	// 4. ErrRateLimited -> errResponse("rate_limited") and NOT cached, logs sanitized.
	seedSlug("slug-rl", "rlSecretCode", "rlSecretPwd")
	f115.err = share115.ErrRateLimited
	rlRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": "slug-rl"},
	}, false, false)
	if rlRes["ok"] != false || rlRes["errorCode"] != "rate_limited" {
		t.Fatalf("expected rate_limited, got %+v", rlRes)
	}
	if _, ok, _ := svc.db.GetPreviewCache(context.Background(), "slug-rl", now); ok {
		t.Fatal("rate_limited error must not be written to preview_cache")
	}

	// 5. ErrUpstream -> errResponse("upstream_error") and NOT cached.
	seedSlug("slug-up", "upSecretCode", "upSecretPwd")
	f115.err = share115.ErrUpstream
	upRes := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": "slug-up"},
	}, false, false)
	if upRes["ok"] != false || upRes["errorCode"] != "upstream_error" {
		t.Fatalf("expected upstream_error, got %+v", upRes)
	}
	if _, ok, _ := svc.db.GetPreviewCache(context.Background(), "slug-up", now); ok {
		t.Fatal("upstream_error must not be written to preview_cache")
	}

	// Ensure logs never contain share_code or receive_code.
	logs := logBuf.String()
	for _, secret := range []string{"rlSecretCode", "rlSecretPwd", "upSecretCode", "upSecretPwd"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("preview logs leaked %q: %s", secret, logs)
		}
	}
}

func TestLegacySearchCacheUpgrades115CanPreviewFilesWithoutTGQuery(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }

	// Seed resource_cache and a v0.2.1-era search_cache where 115 items had canPreviewFiles:false.
	if err := svc.db.PutResources(context.Background(), []store.CachedResource{
		{Slug: "s-115-ok", Kind: "115", PanType: "115", URL: "https://115cdn.com/s/ok115", Title: "Valid 115", MediaType: "tv", TMDBID: 555, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)},
		{Slug: "s-115-dead", Kind: "115", PanType: "115", URL: "https://115cdn.com/s/dead115", Title: "Dead 115", MediaType: "tv", TMDBID: 555, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)},
		{Slug: "s-mag", Kind: "magnet", PanType: "magnet", URL: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567", Title: "Mag", MediaType: "tv", TMDBID: 555, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)},
	}, now); err != nil {
		t.Fatal(err)
	}

	legacyItems := []SearchItem{
		{Slug: "s-115-ok", Title: "Valid 115", PanType: "115", ValidateStatus: "pending", CanPreviewFiles: false},
		{Slug: "s-115-dead", Title: "Dead 115", PanType: "115", ValidateStatus: "invalid", CanPreviewFiles: false},
		{Slug: "s-mag", Title: "Mag", PanType: "magnet", ValidateStatus: "pending", CanPreviewFiles: false},
	}
	rawItems, _ := json.Marshal(legacyItems)
	cacheKey := buildSearchCacheKey("tv", 555, "ayclub_bot", true, 3, 50, 0, nil, "")
	if err := svc.db.PutSearchCache(context.Background(), store.CachedSearch{
		CacheKey:  cacheKey,
		MediaType: "tv",
		TMDBID:    "555",
		ItemsJSON: string(rawItems),
		Total:     len(legacyItems),
		CreatedAt: now,
		ExpiresAt: now.Add(24 * time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}

	resp := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 555},
	}, false, false)
	if resp["ok"] != true || fs.calls != 0 {
		t.Fatalf("expected cached response with 0 TG calls, calls=%d resp=%+v", fs.calls, resp)
	}
	d := resp["data"].(map[string]any)
	if d["cached"] != true {
		t.Fatalf("expected cached=true, got %+v", d)
	}
	items := d["items"].([]any)
	if items[0].(map[string]any)["canPreviewFiles"] != true {
		t.Fatalf("legacy 115 pending item was not upgraded to canPreviewFiles=true: %+v", items[0])
	}
	if items[1].(map[string]any)["canPreviewFiles"] != false {
		t.Fatalf("invalid 115 item must stay canPreviewFiles=false: %+v", items[1])
	}
	if items[2].(map[string]any)["canPreviewFiles"] != false {
		t.Fatalf("magnet item must stay canPreviewFiles=false: %+v", items[2])
	}
}

type blockingSearcher struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (b *blockingSearcher) Search(ctx context.Context, _ aiying.Config, q resources.Query) (aiying.SearchResult, error) {
	if b.calls.Add(1) == 1 {
		close(b.started)
	}
	select {
	case <-b.release:
		return aiying.SearchResult{
			Candidates: []aiying.Candidate{{
				Kind:  "115",
				Title: q.Title + " 4K",
				URL:   "https://115cdn.com/s/sf12345",
			}},
			Complete: true,
		}, nil
	case <-ctx.Done():
		return aiying.SearchResult{}, ctx.Err()
	}
}

func (b *blockingSearcher) Status() (aiying.Snapshot, bool) { return aiying.Snapshot{}, false }

func TestSearchSingleflightCoalescesConcurrentSameCacheKey(t *testing.T) {
	bs := &blockingSearcher{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc, _ := newTestService(t, bs)
	cfg := validConfigMap(nil)

	const n = 5
	results := make([]map[string]any, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = invokeJSON(t, svc, cfg, map[string]any{
				"action":  "search",
				"actor":   map[string]any{"fbzUserId": fmt.Sprintf("u-%d", idx)},
				"payload": map[string]any{"mediaType": "tv", "tmdbId": 77777, "title": "Coalesced Show"},
			}, false, false)
		}(i)
	}

	<-bs.started
	// Give sibling goroutines time to join the in-flight call.
	time.Sleep(40 * time.Millisecond)
	close(bs.release)
	wg.Wait()

	if bs.calls.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce %d requests into 1 TG search, got %d", n, bs.calls.Load())
	}
	for i, r := range results {
		if r["ok"] != true || r["data"].(map[string]any)["total"] != float64(1) {
			t.Fatalf("caller[%d] unexpected result: %+v", i, r)
		}
	}

	// Independent waiter cancellation: canceling caller 1 must NOT abort caller 2.
	bs2 := &blockingSearcher{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc2, _ := newTestService(t, bs2)
	ctx1, cancel1 := context.WithCancel(context.Background())
	var r1, r2 map[string]any
	var wg2 sync.WaitGroup
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		r1 = invokeJSONCtx(t, ctx1, svc2, fbz.Invocation{Config: cfg}, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-a"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 88888, "title": "Independent Cancel"},
		})
	}()
	<-bs2.started
	go func() {
		defer wg2.Done()
		r2 = invokeJSONCtx(t, context.Background(), svc2, fbz.Invocation{Config: cfg}, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-b"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 88888, "title": "Independent Cancel"},
		})
	}()
	time.Sleep(30 * time.Millisecond)
	cancel1()
	time.Sleep(30 * time.Millisecond)
	close(bs2.release)
	wg2.Wait()

	if bs2.calls.Load() != 1 {
		t.Fatalf("expected 1 TG search on independent cancel, got %d", bs2.calls.Load())
	}
	if r1["ok"] != false || r1["errorCode"] != "timeout" {
		t.Fatalf("canceled caller expected timeout, got %+v", r1)
	}
	if r2["ok"] != true || r2["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("surviving caller should still succeed, got %+v", r2)
	}
}

func TestPreviewCacheSkipsWriteWhenMetadataContainsShareOrPasscode(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	svc, _ := newTestService(t, &fakeSearcher{})
	svc.now = func() time.Time { return now }

	cases := []struct {
		name       string
		slug       string
		shareCode  string
		accessCode string
		snap       share115.Snapshot
		wantCached bool
	}{
		{
			name:       "filename embeds shareCode and receiveCode",
			slug:       "slug-leak-file",
			shareCode:  "shareCode99",
			accessCode: "pwd9",
			snap: share115.Snapshot{
				ShareTitle: "Clean Title",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "1", Name: "shareCode99_pwd9.mkv", Path: "Season 1/shareCode99_pwd9.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: false,
		},
		{
			name:       "filename embeds receiveCode only",
			slug:       "slug-leak-pwd",
			shareCode:  "shareCode88",
			accessCode: "pwd8",
			snap: share115.Snapshot{
				ShareTitle: "Clean Title",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "2", Name: "Show_PWD8_S01E01.mkv", Path: "Show_PWD8_S01E01.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: false,
		},
		{
			name:       "shareTitle embeds 115 share link marker",
			slug:       "slug-leak-link",
			shareCode:  "shareCode77",
			accessCode: "ab12",
			snap: share115.Snapshot{
				ShareTitle: "资源 https://115cdn.com/s/othercode",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "3", Name: "S01E01.mkv", Path: "S01E01.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: false,
		},
		{
			name:       "file path embeds password query marker",
			slug:       "slug-leak-query",
			shareCode:  "shareCode66",
			accessCode: "xy34",
			snap: share115.Snapshot{
				ShareTitle: "Clean",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "4", Name: "01.mkv", Path: "dir_password=9999/01.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: false,
		},
		{
			name:       "short 2-char passcode substring match skips cache",
			slug:       "slug-leak-short-pwd",
			shareCode:  "shareCode55",
			accessCode: "a9",
			snap: share115.Snapshot{
				ShareTitle: "Clean",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "5", Name: "PasswordA9.mkv", Path: "PasswordA9.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: false,
		},
		{
			name:       "clean metadata is cached normally",
			slug:       "slug-clean-ok",
			shareCode:  "shareCode44",
			accessCode: "zz99",
			snap: share115.Snapshot{
				ShareTitle: "Clean Drama",
				ShareState: 1,
				Files: []share115.File{
					{FileID: "6", Name: "S01E01.mkv", Path: "Season 1/S01E01.mkv", Size: 1000, Extension: "mkv"},
				},
			},
			wantCached: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := svc.db.DeletePreviewCache(context.Background(), tc.slug); err != nil {
				t.Fatal(err)
			}
			svc.share115 = &fakeShare115{snap: tc.snap}
			if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
				Slug:       tc.slug,
				Kind:       "115",
				PanType:    "115",
				URL:        "https://115cdn.com/s/" + tc.shareCode,
				AccessCode: tc.accessCode,
				FullURL:    "https://115cdn.com/s/" + tc.shareCode + "?password=" + tc.accessCode,
				Title:      "Test",
				MediaType:  "tv",
				TMDBID:     101,
				CreatedAt:  now,
				ExpiresAt:  now.Add(24 * time.Hour),
			}}, now); err != nil {
				t.Fatal(err)
			}

			resp := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
				"action":  "preview_files",
				"actor":   map[string]any{"fbzUserId": "u-1"},
				"payload": map[string]any{"slug": tc.slug},
			}, false, false)
			if resp["ok"] != true || resp["data"].(map[string]any)["fileCount"] != float64(1) {
				t.Fatalf("live preview should still succeed in memory: %+v", resp)
			}
			_, cached, err := svc.db.GetPreviewCache(context.Background(), tc.slug, now)
			if err != nil {
				t.Fatal(err)
			}
			if cached != tc.wantCached {
				t.Fatalf("preview_cache presence=%v want %v", cached, tc.wantCached)
			}
		})
	}
}

func TestPreviewFiles115NonValidShareStateUnifiedInvalidAnd60mTTL(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	svc, _ := newTestService(t, &fakeSearcher{})
	svc.now = func() time.Time { return now }

	f115 := &fakeShare115{
		snap: share115.Snapshot{
			ShareTitle: "Expired Share Title",
			ShareState: 5, // state==true with explicit share_state=5 (已过期)
			Files:      []share115.File{},
		},
	}
	svc.share115 = f115

	slug := "slug-state-5"
	if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
		Slug:      slug,
		Kind:      "115",
		PanType:   "115",
		URL:       "https://115cdn.com/s/state5code",
		FullURL:   "https://115cdn.com/s/state5code",
		Title:     "Expired Show",
		MediaType: "tv",
		TMDBID:    202,
		CreatedAt: now,
		ExpiresAt: now.Add(24 * time.Hour),
	}}, now); err != nil {
		t.Fatal(err)
	}

	resp := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug},
	}, false, false)
	if resp["ok"] != true {
		t.Fatalf("expected okResponse for share_state=5, got %+v", resp)
	}
	d := resp["data"].(map[string]any)
	if d["validateStatus"] != "invalid" || d["shareState"] != float64(5) ||
		d["shareStateLabel"] != "已过期" || d["validateMessage"] != "115 分享已过期" ||
		d["fileCount"] != float64(0) || d["videoCount"] != float64(0) || len(d["files"].([]any)) != 0 {
		t.Fatalf("inconsistent non-valid share_state response: %+v", d)
	}

	// Must use 60m invalid TTL (still cached at +45m, expired at +61m).
	svc.now = func() time.Time { return now.Add(45 * time.Minute) }
	respCached := invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug},
	}, false, false)
	if f115.Calls() != 1 || respCached["data"].(map[string]any)["validateStatus"] != "invalid" ||
		respCached["data"].(map[string]any)["shareStateLabel"] != "已过期" {
		t.Fatalf("expected 60m invalid cache hit at +45m: calls=%d resp=%+v", f115.Calls(), respCached)
	}

	svc.now = func() time.Time { return now.Add(61 * time.Minute) }
	_ = invokeJSON(t, svc, validConfigMap(nil), map[string]any{
		"action":  "preview_files",
		"actor":   map[string]any{"fbzUserId": "u-1"},
		"payload": map[string]any{"slug": slug},
	}, false, false)
	if f115.Calls() != 2 {
		t.Fatalf("expected 60m invalid cache to expire at +61m, calls=%d", f115.Calls())
	}
}

type panickingSearcher struct {
	calls        atomic.Int32
	shouldPanic  atomic.Bool
	panicStarted chan struct{}
	releasePanic chan struct{}
}

func (p *panickingSearcher) Search(_ context.Context, _ aiying.Config, q resources.Query) (aiying.SearchResult, error) {
	p.calls.Add(1)
	if p.shouldPanic.Load() {
		if p.panicStarted != nil {
			select {
			case <-p.panicStarted:
			default:
				close(p.panicStarted)
			}
		}
		if p.releasePanic != nil {
			<-p.releasePanic
		}
		panic("sensitive-panic-1BvXSecretSessionToken")
	}
	return aiying.SearchResult{
		Candidates: []aiying.Candidate{{
			Kind:  "115",
			Title: q.Title + " 4K",
			URL:   "https://115cdn.com/s/afterpanic1",
		}},
		Complete: true,
	}, nil
}

func (p *panickingSearcher) Status() (aiying.Snapshot, bool) { return aiying.Snapshot{}, false }

func TestSearchSingleflightRecoversPanicAndRemainsReusable(t *testing.T) {
	var logBuf bytes.Buffer
	ps := &panickingSearcher{
		panicStarted: make(chan struct{}),
		releasePanic: make(chan struct{}),
	}
	ps.shouldPanic.Store(true)
	svc, _ := newTestService(t, ps)
	svc.logger = logx.New(logx.Options{Writer: &logBuf})
	cfg := validConfigMap(nil)

	const n = 3
	results := make([]map[string]any, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			results[idx] = invokeJSON(t, svc, cfg, map[string]any{
				"action":  "search",
				"actor":   map[string]any{"fbzUserId": fmt.Sprintf("u-%d", idx)},
				"payload": map[string]any{"mediaType": "tv", "tmdbId": 91001, "title": "Panic Show"},
			}, false, false)
		}(i)
	}

	<-ps.panicStarted
	time.Sleep(30 * time.Millisecond)
	close(ps.releasePanic)
	wg.Wait()

	for i, r := range results {
		raw, _ := json.Marshal(r)
		if r["ok"] != false || r["errorCode"] != "internal_error" || strings.Contains(string(raw), "1BvXSecret") {
			t.Fatalf("caller[%d] unexpected panic recovery response: %s", i, raw)
		}
	}
	if strings.Contains(logBuf.String(), "1BvXSecret") {
		t.Fatalf("panic recovery log leaked raw panic value: %s", logBuf.String())
	}

	// Subsequent call for the exact same key must succeed cleanly (group remains reusable).
	ps.shouldPanic.Store(false)
	recovered := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-next"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 91001, "title": "Panic Show"},
	}, false, false)
	if recovered["ok"] != true || recovered["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("group was not reusable after panic: %+v", recovered)
	}
}

func TestSearchSingleflightDeadlineIsolationAndSoleWaiterEviction(t *testing.T) {
	// (a) Caller A has a short deadline (40ms) and times out while Caller B stays alive;
	// workCtx MUST NOT inherit Caller A's deadline so Caller B still gets the result.
	var g searchFlightGroup
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32

	ctxA, cancelA := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelA()

	var okA, okB bool
	var resB flightResult
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, okA = g.Do(ctxA, "k-iso", 5*time.Second, false, func(workCtx context.Context, _ *searchFlight) flightResult {
			runs.Add(1)
			close(started)
			select {
			case <-release:
				return flightResult{resp: okResponse(map[string]any{"value": "ok"})}
			case <-workCtx.Done():
				return flightResult{resp: errResponse("timeout", "work canceled")}
			}
		}, nil)
	}()
	<-started

	go func() {
		defer wg.Done()
		resB, okB = g.Do(context.Background(), "k-iso", 5*time.Second, false, func(context.Context, *searchFlight) flightResult {
			runs.Add(1)
			return flightResult{resp: okResponse(map[string]any{"value": "unexpected"})}
		}, nil)
	}()

	// Let Caller A's 40ms deadline expire while Caller B is still waiting.
	time.Sleep(80 * time.Millisecond)
	close(release)
	wg.Wait()

	if okA {
		t.Fatal("expected Caller A with 40ms deadline to exit on ctx.Done()")
	}
	if !okB || !resB.resp.OK || runs.Load() != 1 {
		t.Fatalf("Caller B should succeed with isolated workCtx (runs=%d okB=%v respB=%+v)", runs.Load(), okB, resB.resp)
	}

	// (b) Sole waiter cancels -> map entry is atomically evicted so Caller C immediately
	// starts a brand-new execution instead of attaching to the canceled flight.
	startedSole := make(chan struct{})
	workCanceled := make(chan struct{})
	var soleRuns atomic.Int32

	ctxSole, cancelSole := context.WithCancel(context.Background())
	soleDone := make(chan bool, 1)
	go func() {
		_, ok := g.Do(ctxSole, "k-evict", 5*time.Second, false, func(workCtx context.Context, _ *searchFlight) flightResult {
			soleRuns.Add(1)
			close(startedSole)
			<-workCtx.Done()
			close(workCanceled)
			// Delay goroutine exit to prove eviction happened atomically on cancel, not in defer!
			time.Sleep(150 * time.Millisecond)
			return flightResult{resp: errResponse("timeout", "stale")}
		}, nil)
		soleDone <- ok
	}()
	<-startedSole
	cancelSole()
	if ok := <-soleDone; ok {
		t.Fatal("expected sole waiter to return false on cancel")
	}
	<-workCanceled

	// Immediately start Caller C while the old goroutine is still sleeping in its cleanup.
	resC, okC := g.Do(context.Background(), "k-evict", 5*time.Second, false, func(context.Context, *searchFlight) flightResult {
		soleRuns.Add(1)
		return flightResult{resp: okResponse(map[string]any{"fresh": true})}
	}, nil)
	if !okC || !resC.resp.OK || soleRuns.Load() != 2 {
		t.Fatalf("Caller C should launch a fresh execution after sole waiter eviction: okC=%v respC=%+v runs=%d", okC, resC.resp, soleRuns.Load())
	}

	// (c) Expired workCtx under g.mu (short 10ms budget + slow fn unwind) must be
	// evicted and replaced so late-arriving Caller D launches a fresh execution.
	expStarted := make(chan struct{})
	expExpired := make(chan struct{})
	var expRuns atomic.Int32
	expADone := make(chan struct{})
	go func() {
		defer close(expADone)
		_, _ = g.Do(context.Background(), "k-expired-budget", 10*time.Millisecond, false, func(workCtx context.Context, _ *searchFlight) flightResult {
			expRuns.Add(1)
			close(expStarted)
			<-workCtx.Done()
			close(expExpired)
			time.Sleep(150 * time.Millisecond)
			return flightResult{resp: errResponse("timeout", "old expired flight")}
		}, nil)
	}()
	<-expStarted
	<-expExpired

	resD, okD := g.Do(context.Background(), "k-expired-budget", 5*time.Second, false, func(context.Context, *searchFlight) flightResult {
		expRuns.Add(1)
		return flightResult{resp: okResponse(map[string]any{"fresh": true})}
	}, nil)
	if !okD || !resD.resp.OK || expRuns.Load() != 2 {
		t.Fatalf("Caller D should replace expired workCtx flight with fresh run: okD=%v resD=%+v runs=%d", okD, resD, expRuns.Load())
	}
	<-expADone
}

type deadlineAwareSearcher struct {
	calls        atomic.Int32
	started      chan struct{}
	release      chan struct{}
	seenTimeout  atomic.Int64
	seenLatestMs atomic.Int64
}

func (d *deadlineAwareSearcher) Search(ctx context.Context, cfg aiying.Config, q resources.Query) (aiying.SearchResult, error) {
	if d.calls.Add(1) == 1 {
		d.seenTimeout.Store(int64(cfg.Timeout))
		close(d.started)
	}
	select {
	case <-d.release:
		if dl, ok := aiying.LatestDeadline(ctx); ok {
			d.seenLatestMs.Store(time.Until(dl).Milliseconds())
		}
		return aiying.SearchResult{
			Candidates: []aiying.Candidate{{
				Kind:  "115",
				Title: q.Title + " 4K",
				URL:   "https://115cdn.com/s/notrim1",
			}},
			Complete: true,
		}, nil
	case <-ctx.Done():
		return aiying.SearchResult{}, ctx.Err()
	}
}

func (d *deadlineAwareSearcher) Status() (aiying.Snapshot, bool) { return aiying.Snapshot{}, false }

func TestSearchSingleflightDoesNotTrimTimeoutByShortCallerA(t *testing.T) {
	ds := &deadlineAwareSearcher{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	svc, _ := newTestService(t, ds)
	cfg := validConfigMap(nil)

	// Caller A starts with a 7s deadline (which previously would trim tgCfg.Timeout to 4s!).
	// We cancel A early to simulate TG returning after A's deadline while B (28s) stays live.
	ctxA, cancelA := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancelA()
	ctxB, cancelB := context.WithTimeout(context.Background(), 28*time.Second)
	defer cancelB()

	var resA, resB map[string]any
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		resA = invokeJSONCtx(t, ctxA, svc, fbz.Invocation{Config: cfg}, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-a"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 93001, "title": "Untrimmed Show"},
		})
	}()
	<-ds.started

	go func() {
		defer wg.Done()
		resB = invokeJSONCtx(t, ctxB, svc, fbz.Invocation{Config: cfg}, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-b"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 93001, "title": "Untrimmed Show"},
		})
	}()

	time.Sleep(30 * time.Millisecond)
	cancelA() // A expires/cancels first while B (28s) remains waiting.
	time.Sleep(30 * time.Millisecond)
	close(ds.release)
	wg.Wait()

	if ds.calls.Load() != 1 {
		t.Fatalf("expected single TG call without double-charging, got %d", ds.calls.Load())
	}
	if time.Duration(ds.seenTimeout.Load()) != 23*time.Second {
		t.Fatalf("tgCfg.Timeout was trimmed by Caller A: got %v, want 23s", time.Duration(ds.seenTimeout.Load()))
	}
	if ds.seenLatestMs.Load() < 20000 {
		t.Fatalf("LatestDeadline did not reflect surviving Caller B (28s), got %dms", ds.seenLatestMs.Load())
	}
	if resA["ok"] != false || resA["errorCode"] != "timeout" {
		t.Fatalf("Caller A expected timeout, got %+v", resA)
	}
	if resB["ok"] != true || resB["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("Caller B expected ok=true, got %+v", resB)
	}
}

func TestSearchSingleflightConcurrentRefreshNeverReturnsCachedTrue(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{
		results: []aiying.Candidate{{
			Kind:  "115",
			Title: "Fresh Show 4K",
			URL:   "https://115cdn.com/s/freshlive1",
		}},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }
	cfg := validConfigMap(nil)

	cacheKey := buildSearchCacheKey("tv", 94001, "ayclub_bot", true, 3, 50, 0, nil, "Refresh Race")

	// Seed a cached search entry so a non-refresh flight returns fromCache=true.
	if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
		Slug:      "slug-cached-94001",
		Kind:      "115",
		PanType:   "115",
		URL:       "https://115cdn.com/s/cached94001",
		Title:     "Cached Show",
		MediaType: "tv",
		TMDBID:    94001,
		CreatedAt: now,
		ExpiresAt: now.Add(24 * time.Hour),
	}}, now); err != nil {
		t.Fatal(err)
	}
	rawCached, _ := json.Marshal([]SearchItem{{
		Slug:            "slug-cached-94001",
		Title:           "Cached Show",
		PanType:         "115",
		ValidateStatus:  "pending",
		CanPreviewFiles: true,
	}})
	if err := svc.db.PutSearchCache(context.Background(), store.CachedSearch{
		CacheKey:  cacheKey,
		MediaType: "tv",
		TMDBID:    "94001",
		ItemsJSON: string(rawCached),
		Total:     1,
		CreatedAt: now,
		ExpiresAt: now.Add(24 * time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}

	// Simulate an active non-refresh flight on cacheKey that is about to finish with fromCache=true.
	nonRefreshStarted := make(chan struct{})
	releaseNonRefresh := make(chan struct{})
	nonRefreshDone := make(chan flightResult, 1)
	go func() {
		res, _ := svc.flights.Do(context.Background(), cacheKey, 5*time.Second, false, func(workCtx context.Context, _ *searchFlight) flightResult {
			close(nonRefreshStarted)
			<-releaseNonRefresh
			cachedResp, ok := svc.lookupSearchCache(workCtx, cacheKey, "tv", 94001, 24*time.Hour, 72*time.Hour)
			if !ok {
				return flightResult{resp: errResponse("internal_error", "expected cache hit"), fromCache: false}
			}
			return flightResult{resp: cachedResp, fromCache: true}
		}, nil)
		nonRefreshDone <- res
	}()
	<-nonRefreshStarted

	// Concurrently dispatch a refresh:true search for the same cacheKey!
	refreshDone := make(chan map[string]any, 1)
	go func() {
		refreshDone <- invokeJSON(t, svc, cfg, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-refresh"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 94001, "title": "Refresh Race", "refresh": true},
		}, false, false)
	}()

	time.Sleep(30 * time.Millisecond)
	close(releaseNonRefresh)

	nrRes := <-nonRefreshDone
	rfRes := <-refreshDone

	if !nrRes.fromCache || !nrRes.resp.OK {
		t.Fatalf("expected non-refresh flight to return fromCache=true, got %+v", nrRes)
	}
	if rfRes["ok"] != true {
		t.Fatalf("refresh search failed: %+v", rfRes)
	}
	rfData := rfRes["data"].(map[string]any)
	if rfData["cached"] == true {
		t.Fatalf("refresh:true request MUST NEVER return cached:true, got %+v", rfData)
	}
	if fs.calls != 1 {
		t.Fatalf("refresh:true should have executed 1 live TG search on unified cacheKey, got calls=%d", fs.calls)
	}
	items := rfData["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["title"] != "Fresh Show 4K" {
		t.Fatalf("refresh:true did not return fresh live items: %+v", items)
	}
}

func TestSearchSingleflightLeaderRechecksSearchCacheBeforeTGQuery(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	fs := &fakeSearcher{
		results: []aiying.Candidate{{
			Kind:  "115",
			Title: "Race Show 4K",
			URL:   "https://115cdn.com/s/raceshow1",
		}},
	}
	svc, _ := newTestService(t, fs)
	svc.now = func() time.Time { return now }
	cfg := validConfigMap(nil)

	bPausedBeforeFlight := make(chan struct{})
	releaseB := make(chan struct{})
	var pausedFirst atomic.Bool
	svc.beforeFlight = func() {
		if pausedFirst.CompareAndSwap(false, true) {
			close(bPausedBeforeFlight)
			<-releaseB
		}
	}

	// Start Caller B: misses fast-path cache and pauses right before entering singleflight.
	bDone := make(chan map[string]any, 1)
	go func() {
		bDone <- invokeJSON(t, svc, cfg, map[string]any{
			"action":  "search",
			"actor":   map[string]any{"fbzUserId": "u-b"},
			"payload": map[string]any{"mediaType": "tv", "tmdbId": 92002, "title": "Race Show"},
		}, false, false)
	}()
	<-bPausedBeforeFlight

	// Caller A runs completely, writes search_cache, and exits singleflight.
	resA := invokeJSON(t, svc, cfg, map[string]any{
		"action":  "search",
		"actor":   map[string]any{"fbzUserId": "u-a"},
		"payload": map[string]any{"mediaType": "tv", "tmdbId": 92002, "title": "Race Show"},
	}, false, false)
	if resA["ok"] != true || fs.calls != 1 {
		t.Fatalf("Caller A expected 1 live search, calls=%d resA=%+v", fs.calls, resA)
	}

	// Resume Caller B: becomes a new singleflight leader and MUST hit the leader's second
	// search_cache check without calling Telegram a second time!
	close(releaseB)
	resB := <-bDone
	if resB["ok"] != true || resB["data"].(map[string]any)["cached"] != true || fs.calls != 1 {
		t.Fatalf("Caller B should hit leader second cache check with 0 extra TG calls: calls=%d resB=%+v", fs.calls, resB)
	}
}

func TestSearchSingleflightUnifiedKeyCoalescesConcurrentRefreshes(t *testing.T) {
	now := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

	seedCachedSearch := func(t *testing.T, svc *Service, cacheKey string, tmdbID int, slug string) {
		t.Helper()
		if err := svc.db.PutResources(context.Background(), []store.CachedResource{{
			Slug:      slug,
			Kind:      "115",
			PanType:   "115",
			URL:       "https://115cdn.com/s/" + slug,
			Title:     "Cached Show",
			MediaType: "tv",
			TMDBID:    tmdbID,
			CreatedAt: now,
			ExpiresAt: now.Add(24 * time.Hour),
		}}, now); err != nil {
			t.Fatal(err)
		}
		rawCached, _ := json.Marshal([]SearchItem{{
			Slug:            slug,
			Title:           "Cached Show",
			PanType:         "115",
			ValidateStatus:  "pending",
			CanPreviewFiles: true,
		}})
		if err := svc.db.PutSearchCache(context.Background(), store.CachedSearch{
			CacheKey:  cacheKey,
			MediaType: "tv",
			TMDBID:    fmt.Sprintf("%d", tmdbID),
			ItemsJSON: string(rawCached),
			Total:     1,
			CreatedAt: now,
			ExpiresAt: now.Add(24 * time.Hour),
		}, now); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("reentry_coalesces_R1_and_R2_on_same_cacheKey_into_single_TG_search", func(t *testing.T) {
		ds := &deadlineAwareSearcher{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		svc, _ := newTestService(t, ds)
		svc.now = func() time.Time { return now }
		cfg := validConfigMap(nil)

		const tmdbID = 94002
		const title = "Unified Refresh"
		cacheKey := buildSearchCacheKey("tv", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, title)
		seedCachedSearch(t, svc, cacheKey, tmdbID, "slug-cached-94002")

		// Non-refresh flight holds cacheKey and already committed to returning fromCache=true.
		nonRefreshStarted := make(chan struct{})
		releaseNonRefresh := make(chan struct{})
		nonRefreshDone := make(chan flightResult, 1)
		go func() {
			res, _ := svc.flights.Do(context.Background(), cacheKey, 5*time.Second, false, func(workCtx context.Context, _ *searchFlight) flightResult {
				close(nonRefreshStarted)
				<-releaseNonRefresh
				cachedResp, ok := svc.lookupSearchCache(workCtx, cacheKey, "tv", tmdbID, 24*time.Hour, 72*time.Hour)
				if !ok {
					return flightResult{resp: errResponse("internal_error", "expected cache hit"), fromCache: false}
				}
				return flightResult{resp: cachedResp, fromCache: true}
			}, nil)
			nonRefreshDone <- res
		}()
		<-nonRefreshStarted

		// R1 (refresh:true) joins the non-refresh flight on cacheKey, gets fromCache=true,
		// re-enters the EXACT SAME cacheKey with requireLive=true, and blocks inside TG Search.
		r1Done := make(chan map[string]any, 1)
		go func() {
			r1Done <- invokeJSON(t, svc, cfg, map[string]any{
				"action":  "search",
				"actor":   map[string]any{"fbzUserId": "u-r1"},
				"payload": map[string]any{"mediaType": "tv", "tmdbId": tmdbID, "title": title, "refresh": true},
			}, false, false)
		}()

		time.Sleep(30 * time.Millisecond)
		close(releaseNonRefresh)
		nrRes := <-nonRefreshDone
		if !nrRes.fromCache || !nrRes.resp.OK {
			t.Fatalf("expected initial non-refresh flight to return fromCache=true, got %+v", nrRes)
		}

		// Wait until R1 has re-entered cacheKey and blocked inside live TG Search.
		<-ds.started

		// R2 (refresh:true) arrives for the same cacheKey while R1 is blocked on live TG Search.
		// Because there is NO "live|"+cacheKey split, R2 MUST coalesce onto R1's flight!
		r2Done := make(chan map[string]any, 1)
		go func() {
			r2Done <- invokeJSON(t, svc, cfg, map[string]any{
				"action":  "search",
				"actor":   map[string]any{"fbzUserId": "u-r2"},
				"payload": map[string]any{"mediaType": "tv", "tmdbId": tmdbID, "title": title, "refresh": true},
			}, false, false)
		}()

		time.Sleep(30 * time.Millisecond)
		close(ds.release)

		r1Res := <-r1Done
		r2Res := <-r2Done

		if ds.calls.Load() != 1 {
			t.Fatalf("expected R2 to coalesce into R1 with strictly 1 TG Search call, got calls=%d", ds.calls.Load())
		}
		for idx, res := range []map[string]any{r1Res, r2Res} {
			if res["ok"] != true {
				t.Fatalf("R%d failed: %+v", idx+1, res)
			}
			data := res["data"].(map[string]any)
			if data["cached"] == true {
				t.Fatalf("R%d (refresh:true) returned cached:true: %+v", idx+1, data)
			}
			items := data["items"].([]any)
			if len(items) != 1 || items[0].(map[string]any)["title"] != title+" 4K" {
				t.Fatalf("R%d did not receive live items: %+v", idx+1, items)
			}
		}
	})

	t.Run("refresh_joining_before_leader_cache_check_latches_requireLive", func(t *testing.T) {
		ds := &deadlineAwareSearcher{
			started: make(chan struct{}),
			release: make(chan struct{}),
		}
		svc, _ := newTestService(t, ds)
		svc.now = func() time.Time { return now }
		cfg := validConfigMap(nil)

		const tmdbID = 94003
		const title = "Latch Refresh"
		cacheKey := buildSearchCacheKey("tv", tmdbID, "ayclub_bot", true, 3, 50, 0, nil, title)
		seedCachedSearch(t, svc, cacheKey, tmdbID, "slug-cached-94003")

		cfgStruct := config{
			AppID:               123456,
			AppHash:             "0123456789abcdef0123456789abcdef",
			Session:             validTelethonSession(),
			Bot:                 "ayclub_bot",
			SearchTimeout:       23,
			MaxPages:            3,
			MinInterval:         5,
			EnableMagnet:        true,
			SearchCacheTTLHours: 24,
			EmptyCacheTTLHours:  72,
		}
		if err := cfgStruct.validate(); err != nil {
			t.Fatal(err)
		}
		tgCfg, err := cfgStruct.telegram(context.Background())
		if err != nil {
			t.Fatal(err)
		}

		leaderStarted := make(chan struct{})
		releaseCacheCheck := make(chan struct{})
		nrDone := make(chan flightResult, 1)
		go func() {
			res, _ := svc.flights.Do(context.Background(), cacheKey, 5*time.Second, false, func(workCtx context.Context, call *searchFlight) flightResult {
				close(leaderStarted)
				<-releaseCacheCheck
				if !call.isRequireLive() {
					if cachedResp, ok := svc.lookupSearchCache(workCtx, cacheKey, "tv", tmdbID, 24*time.Hour, 72*time.Hour); ok {
						return flightResult{resp: cachedResp, fromCache: true}
					}
				}
				return flightResult{
					resp: svc.executeLiveSearch(workCtx, config{
						Bot:                 "ayclub_bot",
						EnableMagnet:        true,
						SearchCacheTTLHours: 24,
						EmptyCacheTTLHours:  72,
					}, tgCfg, resources.Query{
						Title:     title,
						MediaType: "tv",
						TMDBID:    tmdbID,
						Limit:     50,
					}, cacheKey, "tv", tmdbID, 24*time.Hour, 72*time.Hour),
					fromCache: false,
				}
			}, nil)
			nrDone <- res
		}()
		<-leaderStarted

		// R1 joins cacheKey before the leader checks call.isRequireLive().
		r1Done := make(chan map[string]any, 1)
		go func() {
			r1Done <- invokeJSON(t, svc, cfg, map[string]any{
				"action":  "search",
				"actor":   map[string]any{"fbzUserId": "u-r1-latch"},
				"payload": map[string]any{"mediaType": "tv", "tmdbId": tmdbID, "title": title, "refresh": true},
			}, false, false)
		}()

		time.Sleep(30 * time.Millisecond)
		close(releaseCacheCheck)
		<-ds.started
		close(ds.release)

		nrRes := <-nrDone
		r1Res := <-r1Done

		if ds.calls.Load() != 1 || nrRes.fromCache || !nrRes.resp.OK {
			t.Fatalf("expected latched requireLive leader to skip cache and run 1 live search: calls=%d nrRes=%+v", ds.calls.Load(), nrRes)
		}
		if r1Res["ok"] != true || r1Res["data"].(map[string]any)["cached"] == true {
			t.Fatalf("expected R1 to receive live data (cached!=true): %+v", r1Res)
		}
	})
}

type blockingSlotConv struct {
	onSend func(context.Context) error
	pages  []aiying.Message
	idx    int
}

func (c *blockingSlotConv) Send(ctx context.Context, _ string) (int32, error) {
	if c.onSend != nil {
		if err := c.onSend(ctx); err != nil {
			return 0, err
		}
	}
	return 100, nil
}

func (c *blockingSlotConv) Next(ctx context.Context, _ int32, _ *aiying.Message) (aiying.Message, error) {
	if c.idx >= len(c.pages) {
		<-ctx.Done()
		return aiying.Message{}, ctx.Err()
	}
	m := c.pages[c.idx]
	c.idx++
	return m, nil
}

func (c *blockingSlotConv) Click(context.Context, aiying.Message, aiying.Button) error { return nil }
func (c *blockingSlotConv) Close()                                                     {}

func TestSearchSingleflightEffectiveDeadlineCappedByWorkHardDeadline(t *testing.T) {
	t.Run("queued_work_budget_below_6s_aborts_despite_late_28s_waiter_B", func(t *testing.T) {
		firstInSend := make(chan struct{})
		releaseFirst := make(chan struct{})
		var opens, sends atomic.Int32

		engine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			n := opens.Add(1)
			return &blockingSlotConv{
				onSend: func(ctx context.Context) error {
					sends.Add(1)
					if n == 1 {
						close(firstInSend)
						select {
						case <-releaseFirst:
							return nil
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					return nil
				},
				pages: []aiying.Message{{
					ID:   101,
					Text: "第 1 页\nHardCap https://115cdn.com/s/hardcap1",
				}},
			}, nil
		})

		tgCfg := aiying.Config{
			Enabled:     true,
			AppID:       12345,
			AppHash:     "0123456789abcdef0123456789abcdef",
			Session:     validTelethonSession(),
			Bot:         "ayclub_bot",
			Timeout:     23 * time.Second,
			MinInterval: time.Nanosecond,
			MaxPages:    1,
		}

		// Search 1 acquires engine's serialized slot and holds it for 350ms.
		firstErrCh := make(chan error, 1)
		go func() {
			_, err := engine.Search(context.Background(), tgCfg, resources.Query{Title: "HardCap1", MediaType: "movie", TMDBID: 95001})
			firstErrCh <- err
		}()
		<-firstInSend

		// Flight 2 starts with 6.15s remaining workHardDeadline (simulating a 28s flight
		// that queues until <6s remains) and Waiter A (28s).
		var g searchFlightGroup
		ctxA, cancelA := context.WithTimeout(context.Background(), 28*time.Second)
		defer cancelA()
		ctxB, cancelB := context.WithTimeout(context.Background(), 28*time.Second)
		defer cancelB()

		flightEntered := make(chan struct{})
		var enterOnce sync.Once
		var seenRemainingMs atomic.Int64
		var resA, resB flightResult
		var okA, okB bool
		var wg sync.WaitGroup
		wg.Add(2)

		runFn := func(workCtx context.Context, _ *searchFlight) flightResult {
			enterOnce.Do(func() { close(flightEntered) })
			_, err := engine.Search(workCtx, tgCfg, resources.Query{Title: "HardCap2", MediaType: "movie", TMDBID: 95002})
			if dl, ok := aiying.LatestDeadline(workCtx); ok {
				seenRemainingMs.Store(time.Until(dl).Milliseconds())
			}
			if err != nil {
				return flightResult{resp: errResponse(string(resources.Reason(err)), err.Error())}
			}
			return flightResult{resp: okResponse(map[string]any{"sent": true})}
		}

		go func() {
			defer wg.Done()
			resA, okA = g.Do(ctxA, "k-hard-cap", 6150*time.Millisecond, false, runFn, nil)
		}()
		<-flightEntered

		// Waiter B joins mid-queue with a fresh 28s deadline.
		time.Sleep(150 * time.Millisecond)
		go func() {
			defer wg.Done()
			resB, okB = g.Do(ctxB, "k-hard-cap", 6150*time.Millisecond, false, runFn, nil)
		}()

		// Hold Search 1 another 200ms (total ~350ms) so Flight 2's workHardDeadline drops to ~5.8s < 6s.
		time.Sleep(200 * time.Millisecond)
		close(releaseFirst)
		if err := <-firstErrCh; err != nil {
			t.Fatalf("first search failed: %v", err)
		}
		wg.Wait()

		if !okA || !okB {
			t.Fatalf("expected both waiters to receive flight result, okA=%v okB=%v", okA, okB)
		}
		if resA.resp.OK || resA.resp.ErrorCode != string(resources.Timeout) || resB.resp.OK || resB.resp.ErrorCode != string(resources.Timeout) {
			t.Fatalf("expected Flight 2 to abort with timeout when <6s workHardDeadline remained; resA=%+v resB=%+v", resA.resp, resB.resp)
		}
		if opens.Load() != 1 || sends.Load() != 1 {
			t.Fatalf("Flight 2 MUST NOT call Open() or Send() when workHardDeadline < 6s: opens=%d sends=%d (want 1, 1)", opens.Load(), sends.Load())
		}
		if rem := seenRemainingMs.Load(); rem <= 0 || rem >= 6000 {
			t.Fatalf("LatestDeadline(workCtx) must equal min(workHardDeadline, latestWaiterDeadline) (<6000ms), got %dms", rem)
		}
		if snap, _ := engine.Status(); snap.Queries != 1 {
			t.Fatalf("expected only Search 1 to consume quota (Queries=1), got %+v", snap)
		}
	})

	t.Run("work_hard_deadline_5s_caps_waiter_without_caller_deadline", func(t *testing.T) {
		var opens atomic.Int32
		engine := aiying.NewEngine(func(context.Context, aiying.Config) (aiying.Conversation, error) {
			opens.Add(1)
			return &blockingSlotConv{}, nil
		})
		tgCfg := aiying.Config{
			Enabled:     true,
			AppID:       12345,
			AppHash:     "0123456789abcdef0123456789abcdef",
			Session:     validTelethonSession(),
			Bot:         "ayclub_bot",
			Timeout:     23 * time.Second,
			MinInterval: time.Nanosecond,
			MaxPages:    1,
		}

		var g searchFlightGroup
		res, ok := g.Do(context.Background(), "k-5s-no-waiter-dl", 5*time.Second, false, func(workCtx context.Context, _ *searchFlight) flightResult {
			_, err := engine.Search(workCtx, tgCfg, resources.Query{Title: "HardCap5s", MediaType: "movie", TMDBID: 95003})
			if err != nil {
				return flightResult{resp: errResponse(string(resources.Reason(err)), err.Error())}
			}
			return flightResult{resp: okResponse(map[string]any{"sent": true})}
		}, nil)
		if !ok || res.resp.OK || res.resp.ErrorCode != string(resources.Timeout) || opens.Load() != 0 {
			t.Fatalf("expected 5s workHardDeadline to abort without Open even when waiter has no deadline: ok=%v res=%+v opens=%d", ok, res.resp, opens.Load())
		}
	})
}
