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
	body := `{"hookEvent":"hosting.request.dispatch","request":{"readOnly":true},"dryRun":true,"config":{"any":"value"}}`
	tests := []struct {
		name, raw string
		code      int
		noJSONCT  bool
		headers   func(*http.Request)
	}{
		{"no auth", body, 401, false, nil},
		{"secret", body, 200, false, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"signed", body, 200, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"expired", body, 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(-301*time.Second)) }},
		{"future", body, 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(301*time.Second)) }},
		{"tampered", body + " ", 401, false, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"wrong key", body, 401, false, func(r *http.Request) { signed(r, body, "other secret", time.Now()) }},
		{"too large", strings.Repeat(" ", maxHookBody+1), 413, false, nil},
		{"non json content-type", body, 415, true, func(r *http.Request) {
			r.Header.Set("Content-Type", "text/plain")
			r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
		}},
		{"missing content-type", body, 415, true, func(r *http.Request) {
			r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
		}},
		{"invalid json", "[]", 400, false, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"outbox", `{"handler":"missing.onDetected","source":{"payload":[{"seriesId":"s1","episodeNumber":4}]}}`, 200, false,
			func(r *http.Request) {
				r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
				r.Header.Set("X-FBZ-Plugin-Token", "fixture-token")
			}},
		{"payload", `{"hookEvent":"scheduler.tick","payload":{"readOnly":true}}`, 200, false,
			func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/hook", strings.NewReader(tc.raw))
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
			case "signed":
				if !last.ReadOnly || !last.DryRun || last.Handler != "requests.dispatch" || last.IdempotencyKey != "evt-1" {
					t.Fatal(last)
				}
			case "outbox":
				if last.Host == nil || last.Host.token != "fixture-token" || last.Payload[0] != '[' {
					t.Fatal(last)
				}
			case "payload":
				if !last.ReadOnly || last.Handler != "scheduler.onTick" {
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
	body := `{"pluginId":"dev.09a.aiying","hookEvent":"scheduler.tick","payload":{"readOnly":true}}`
	var calls int
	h := NewServer(ServerOptions{
		PluginSecret: "shared-plugin-secret",
		SigSecret:    "separate-hmac-key",
	}, func(_ context.Context, _ Invocation) (any, error) {
		calls++
		return map[string]bool{"ok": true}, nil
	})

	do := func(handler http.Handler, setup func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Dual secrets work independently
	if rec := do(h, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret") }); rec.Code != 200 {
		t.Fatalf("plugin secret alone failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, func(r *http.Request) { signed(r, body, "separate-hmac-key", time.Now()) }); rec.Code != 200 {
		t.Fatalf("sig secret alone failed: %d %s", rec.Code, rec.Body.String())
	}
	// 2. Valid secret MUST NOT bypass invalid/expired/partial HMAC signature
	if rec := do(h, func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		signed(r, body, "separate-hmac-key", time.Now().Add(-301*time.Second))
	}); rec.Code != 401 {
		t.Fatalf("valid secret bypassed expired HMAC: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(h, func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		r.Header.Set("X-FBZ-Plugin-Signature", "sha256=deadbeef")
	}); rec.Code != 401 {
		t.Fatalf("valid secret bypassed invalid HMAC: %d %s", rec.Code, rec.Body.String())
	}
	// 3. Valid HMAC MUST NOT bypass wrong X-FBZ-Plugin-Secret if header is sent
	if rec := do(h, func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "wrong-secret")
		signed(r, body, "separate-hmac-key", time.Now())
	}); rec.Code != 401 {
		t.Fatalf("valid HMAC bypassed wrong secret header: %d %s", rec.Code, rec.Body.String())
	}
	// 4. Mismatched X-FBZ-Plugin-Id rejected with 401 even when body pluginId matches
	if rec := do(h, func(r *http.Request) {
		signedWithID(r, body, "separate-hmac-key", "dev.09a.other", time.Now())
	}); rec.Code != 401 {
		t.Fatalf("mismatched X-FBZ-Plugin-Id was not rejected with 401: %d %s", rec.Code, rec.Body.String())
	}
	// 5. Mismatched X-FBZ-Plugin-Id with secret auth only rejected with 400
	if rec := do(h, func(r *http.Request) {
		r.Header.Set("X-FBZ-Plugin-Secret", "shared-plugin-secret")
		r.Header.Set("X-FBZ-Plugin-Id", "dev.09a.other")
	}); rec.Code != 400 {
		t.Fatalf("mismatched X-FBZ-Plugin-Id header with secret was not rejected: %d %s", rec.Code, rec.Body.String())
	}
	// 6. SigSecret-only server rejects unsigned requests
	sigOnly := NewServer(ServerOptions{SigSecret: "only-sig"}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(sigOnly, nil); rec.Code != 401 {
		t.Fatalf("sig-only server accepted unsigned request: %d", rec.Code)
	}
	if rec := do(sigOnly, func(r *http.Request) { signed(r, body, "only-sig", time.Now()) }); rec.Code != 200 {
		t.Fatalf("sig-only server rejected valid HMAC: %d %s", rec.Code, rec.Body.String())
	}
	// 7. Empty secrets fail closed by default
	failClosed := NewServer(ServerOptions{}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(failClosed, nil); rec.Code != 401 {
		t.Fatalf("empty secrets did not fail closed: %d", rec.Code)
	}
	// 8. Explicit insecure local debug allows local JSON without Origin, rejects Origin & cross-site
	insecure := NewServer(ServerOptions{AllowInsecureNoAuth: true}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if rec := do(insecure, nil); rec.Code != 200 {
		t.Fatalf("explicit insecure local debug failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(insecure, func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }); rec.Code != 403 {
		t.Fatalf("insecure mode did not reject Origin header: %d", rec.Code)
	}
	if rec := do(insecure, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != 403 {
		t.Fatalf("insecure mode did not reject cross-site fetch: %d", rec.Code)
	}
	if calls != 2 {
		t.Fatalf("expected 2 valid dual-secret dispatches, got %d", calls)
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
