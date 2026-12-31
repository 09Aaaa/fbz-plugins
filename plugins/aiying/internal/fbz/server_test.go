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

func signed(req *http.Request, body, secret string, now time.Time) {
	ts := strconv.FormatInt(now.Unix(), 10)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprint(mac, strings.Join([]string{"v1", ts, PluginID, "evt-1", digest}, "\n"))
	for name, value := range map[string]string{
		"X-FBZ-Plugin-Signature-Version": "v1", "X-FBZ-Plugin-Signature-Timestamp": ts,
		"X-FBZ-Plugin-Body-SHA256": strings.ToUpper(digest), "X-FBZ-Plugin-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
		"X-FBZ-Plugin-Id": PluginID, "X-FBZ-Plugin-Idempotency-Key": "evt-1",
	} {
		req.Header.Set(name, value)
	}
}

func TestServerAuthAndEnvelopes(t *testing.T) {
	var calls int
	var last Invocation
	h := NewServer("fixture-secret", "http://127.0.0.1:3456", func(_ context.Context, i Invocation) (any, error) {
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
		headers   func(*http.Request)
	}{
		{"no auth", body, 401, nil},
		{"secret", body, 200, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"signed", body, 200, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"expired", body, 401, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(-301*time.Second)) }},
		{"future", body, 401, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now().Add(301*time.Second)) }},
		{"tampered", body + " ", 401, func(r *http.Request) { signed(r, body, "fixture-secret", time.Now()) }},
		{"wrong key", body, 401, func(r *http.Request) { signed(r, body, "other secret", time.Now()) }},
		{"too large", strings.Repeat(" ", maxHookBody+1), 413, nil},
		{"invalid json", "[]", 400, func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
		{"outbox", `{"handler":"missing.onDetected","source":{"payload":[{"seriesId":"s1","episodeNumber":4}]}}`, 200,
			func(r *http.Request) {
				r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret")
				r.Header.Set("X-FBZ-Plugin-Token", "fixture-token")
			}},
		{"payload", `{"hookEvent":"scheduler.tick","payload":{"readOnly":true}}`, 200,
			func(r *http.Request) { r.Header.Set("X-FBZ-Plugin-Secret", "fixture-secret") }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/hook", strings.NewReader(tc.raw))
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
