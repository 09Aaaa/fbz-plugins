package fbz

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func signedWithID(req *http.Request, body, secret, pluginID string, now time.Time) {
	ts := strconv.FormatInt(now.Unix(), 10)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprint(mac, strings.Join([]string{"v1", ts, pluginID, "evt-1", digest}, "\n"))
	for name, value := range map[string]string{
		"X-FBZ-Plugin-Signature-Version": "v1", "X-FBZ-Plugin-Signature-Timestamp": ts,
		"X-FBZ-Plugin-Body-SHA256": strings.ToUpper(digest), "X-FBZ-Plugin-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
		"X-FBZ-Plugin-Id": pluginID, "X-FBZ-Plugin-Idempotency-Key": "evt-1",
	} {
		req.Header.Set(name, value)
	}
}

func signed(req *http.Request, body, secret string, now time.Time) {
	signedWithID(req, body, secret, PluginID, now)
}

func TestServerAuthAndEnvelopes(t *testing.T) {
	var calls int
	var last Invocation
	h := NewServer(ServerOptions{PluginSecret: "fixture-secret", HostBaseURL: "http://127.0.0.1:3456"}, func(_ context.Context, i Invocation) (any, error) {
		calls++
		last = i
		return nil, nil
	})
	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest("GET", "/health", nil))
	if health.Code != 200 || strings.TrimSpace(health.Body.String()) != `{"ok":true}` {
		t.Fatal(health)
	}
	body := `{"hookEvent":"resource.source.action","request":{"action":"search","actor":{"fbzUserId":"u1"},"readOnly":true},"dryRun":true,"config":{"any":"value"}}`
	tests := []struct {
		name, path, raw string
		code            int
		noJSONCT        bool
		headers         func(*http.Request)
	}{
		{"no auth", "/dispatch", body, 401, false, nil},
		{"secret on /dispatch", "/dispatch", body, 200, false, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"signed on /dispatch", "/dispatch", body, 200, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"signed on /hook compat", "/hook", body, 200, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"expired", "/dispatch", body, 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(-301*time.Second)) }},
		{"future", "/dispatch", body, 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(301*time.Second)) }},
		{"tampered", "/dispatch", body + " ", 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"wrong key", "/dispatch", body, 401, false, func(r *http.Request) { signed(r, body, "other secret", time.Now()) }},
		{"too large", "/dispatch", strings.Repeat(" ", maxHookBody+1), 413, false, nil},
		{"non json content-type", "/dispatch", body, 415, true, func(r *http.Request) {
			r.Header.Set("Content-Type", "text/plain")
			r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
		}},
		{"missing content-type", "/dispatch", body, 415, true, func(r *http.Request) {
			r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
		}},
		{"invalid json", "/dispatch", "[]", 400, false, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"unknown handler", "/dispatch", `{"handler":"legacy.removed"}`, 404, false, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"explicit handler with token", "/dispatch", `{"handler":"aiying.action","payload":{"action":"checkin","actor":{"userId":"u2"},"readOnly":true}}`, 200, false,
			func(r *http.Request) {
				r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
				r.Header.Set("X-FBZ-Plugin-Token", "fixture-token")
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.raw))
			if !tc.noJSONCT {
				req.Header.Set("Content-Type", "application/json; charset=utf-8")
			}
			if tc.headers != nil {
				tc.headers(req)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.code {
				t.Fatalf("status %d response %s", w.Code, w.Body.String())
			}
			switch tc.name {
			case "signed on /dispatch":
				if !last.ReadOnly || !last.DryRun || last.Handler != "aiying.action" || last.IdempotencyKey != "evt-1" {
					t.Fatal(last)
				}
			case "explicit handler with token":
				if last.Host == nil || last.Host.token != "fixture-token" || !last.ReadOnly || last.Handler != "aiying.action" {
					t.Fatal(last)
				}
			}
		})
	}
	if calls != 4 {
		t.Fatalf("dispatched %d calls", calls)
	}
}

func TestServerDualSecretsNoBypassAndFailClosed(t *testing.T) {
	body := `{"pluginId":"dev.09a.aiying","hookEvent":"resource.source.action","request":{"action":"auth_status","actor":{"fbzUserId":"1"}}}`
	var calls int
	h := NewServer(ServerOptions{
		PluginSecret: "shared-plugin-secret",
		SigSecret:    "separate-hmac-key",
	}, func(_ context.Context, _ Invocation) (any, error) {
		calls++
		return map[string]bool{"ok": true}, nil
	})

	do := func(handler http.Handler, path string, setup func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Dual secrets work independently, and sync invoker HMAC signed with PluginSecret also works.
	if rec := do(h, "/dispatch", func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret") }); rec.Code != 200 {
		t.Fatalf("plugin secret alone failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "/dispatch", func(r *http.Request) { signed(r, body, "separate-hmac-key", time.Now()) }); rec.Code != 200 {
		t.Fatalf("sig secret alone failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "/dispatch", func(r *http.Request) { signed(r, body, "shared-plugin-secret", time.Now()) }); rec.Code != 200 {
		t.Fatalf("HMAC with plugin secret failed: %d %s", rec.Code, rec.Body.String())
	}
	// 2. Valid secret MUST NOT bypass invalid/expired/partial HMAC signature
	if rec := do(h, "/dispatch", func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		signed(r, body, "separate-hmac-key", time.Now().Add(-301*time.Second))
	}); rec.Code != 401 {
		t.Fatalf("valid secret bypassed expired HMAC: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, "/dispatch", func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		r.Header.Set("X-FBZ-Plugin-Signature", "sha256=deadbeef")
	}); rec.Code != 401 {
		t.Fatalf("valid secret bypassed invalid HMAC: %d %s", rec.Code, rec.Body.String())
	}
	// 3. Valid HMAC MUST NOT bypass wrong X-FBZ-Plugin-Secret if header is sent
	if rec := do(h, "/dispatch", func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "wrong-secret")
		signed(r, body, "separate-hmac-key", time.Now())
	}); rec.Code != 401 {
		t.Fatalf("valid HMAC bypassed wrong secret header: %d %s", rec.Code, rec.Body.String())
	}
	// 4. Mismatched X-FBZ-Plugin-Id rejected with 401 even when body pluginId matches
	if rec := do(h, "/dispatch", func(r *http.Request) {
		signedWithID(r, body, "separate-hmac-key", "dev.09a.other", time.Now())
	}); rec.Code != 401 {
		t.Fatalf("mismatched X-FBZ-Plugin-Id was not rejected with 401: %d %s", rec.Code, rec.Body.String())
	}
	// 5. Mismatched X-FBZ-Plugin-Id with secret auth only rejected with 400
	if rec := do(h, "/dispatch", func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		r.Header.Set("X-FBZ-Plugin-Id", "dev.09a.other")
	}); rec.Code != 400 {
		t.Fatalf("mismatched X-FBZ-Plugin-Id header with secret was not rejected: %d %s", rec.Code, rec.Body.String())
	}
	// 6. SigSecret-only server rejects unsigned requests
	sigOnly := NewServer(ServerOptions{SigSecret: "only-sig"}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(sigOnly, "/dispatch", nil); rec.Code != 401 {
		t.Fatalf("sig-only server accepted unsigned request: %d", rec.Code)
	}
	if rec := do(sigOnly, "/hook", func(r *http.Request) { signed(r, body, "only-sig", time.Now()) }); rec.Code != 200 {
		t.Fatalf("sig-only server rejected valid HMAC on /hook: %d %s", rec.Code, rec.Body.String())
	}
	// 7. Empty secrets fail closed by default
	failClosed := NewServer(ServerOptions{}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(failClosed, "/dispatch", nil); rec.Code != 401 {
		t.Fatalf("empty secrets did not fail closed: %d", rec.Code)
	}
	// 8. Explicit insecure local debug allows local JSON without Origin, rejects Origin & cross-site
	insecure := NewServer(ServerOptions{AllowInsecureNoAuth: true}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(insecure, "/dispatch", nil); rec.Code != 200 {
		t.Fatalf("explicit insecure local debug failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(insecure, "/dispatch", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); rec.Code != 403 {
		t.Fatalf("insecure mode did not reject Origin header: %d", rec.Code)
	}
	if rec := do(insecure, "/dispatch", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != 403 {
		t.Fatalf("insecure mode did not reject cross-site fetch: %d", rec.Code)
	}
	if calls != 3 {
		t.Fatalf("expected 3 valid dual-secret dispatches, got %d", calls)
	}
}

func TestEnsureLoopback(t *testing.T) {
	for _, valid := range []string{"", "localhost:0", "127.0.0.2:19210", "[::1]:0"} {
		if _, err := EnsureLoopback(valid); err != nil {
			t.Errorf("%s: %v", valid, err)
		}
	}
	for _, invalid := range []string{"0.0.0.0:0", "[::]:19210", "192.168.1.2:0", "myhost:80", "127.0.0.1", "localhost:70000", ":0"} {
		if _, err := EnsureLoopback(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}
