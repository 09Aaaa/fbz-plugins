package fbz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestHostAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-FBZ-Plugin-Token") != "fixture-token" {
			t.Error("missing short-lived token")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/plugin/config":
			fmt.Fprint(w, `{"values":{"bot_username":"ayclub_bot"}}`)
		case "GET /api/plugin/libraries":
			fmt.Fprint(w, `{"libraries":[{"id":9223372036854775807}]}`)
		case "GET /api/plugin/libraries/9223372036854775807/items":
			if r.URL.Query().Get("cursor") != "p/+=1" {
				t.Error("invalid keyset cursor")
			}
			fmt.Fprint(w, `{"items":[{"id":"ep","type":"Episode","seriesId":"s","seasonNumber":1,"episodeNumber":2}],"nextCursor":"p2"}`)
		case "GET /api/plugin/items/s":
			fmt.Fprint(w, `{"item":{"id":"s","type":"Series","providerIds":{"Tmdb":"42"}}}`)
		case "PUT /api/plugin/kv/aiying.summary", "POST /api/plugin/notifications":
			var body map[string]any
			if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) == 0 {
				t.Error("missing JSON body")
			}
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/plugin/kv/aiying.summary":
			fmt.Fprint(w, `{"value":"summary"}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	ctx := context.Background()
	h, err := NewHostAPI(server.URL, "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := h.Config(ctx); err != nil || string(cfg["bot_username"]) != `"ayclub_bot"` {
		t.Fatal(cfg, err)
	}
	libs, err := h.Libraries(ctx)
	if err != nil || len(libs) != 1 {
		t.Fatal(libs, err)
	}
	items, next, err := h.Items(ctx, string(libs[0].ID), "p/+=1")
	if err != nil || len(items) != 1 || next != "p2" {
		t.Fatal(items, next, err)
	}
	if season, ep, ok := items[0].EpisodeKey(); !ok || season != 1 || ep != 2 {
		t.Fatal(items)
	}
	if item, err := h.Item(ctx, "s"); err != nil || item.TMDB() != 42 {
		t.Fatal(item, err)
	}
	if err := h.PutKV(ctx, "aiying.summary", map[string]int{"pending": 1}); err != nil {
		t.Fatal(err)
	}
	var stored map[string]string
	if err := h.KV(ctx, "aiying.summary", &stored); err != nil || stored["value"] != "summary" {
		t.Fatal(stored, err)
	}
	if err := h.Notify(ctx, "ops", "Title", "Body"); err != nil {
		t.Fatal(err)
	}
}

func TestHostAPILoopbackNormalization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"values":{"bot_username":"ayclub_bot"}}`)
	}))
	defer server.Close()

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()

	// http://0.0.0.0:<port> normalizes to http://127.0.0.1:<port> and connects cleanly.
	h4, err := NewHostAPI("http://0.0.0.0:"+port, "tok")
	if err != nil {
		t.Fatalf("NewHostAPI rejected 0.0.0.0: %v", err)
	}
	if h4.base != "http://127.0.0.1:"+port {
		t.Fatalf("expected http://127.0.0.1:%s, got %s", port, h4.base)
	}
	if cfg, err := h4.Config(context.Background()); err != nil || string(cfg["bot_username"]) != `"ayclub_bot"` {
		t.Fatalf("normalized HostAPI request failed: cfg=%v err=%v", cfg, err)
	}

	// http://[::]:<port> normalizes to http://[::1]:<port>.
	h6, err := NewConfiguredHostAPI("http://[::]:8096", "tok")
	if err != nil {
		t.Fatalf("NewConfiguredHostAPI rejected [::]: %v", err)
	}
	if h6.base != "http://[::1]:8096" {
		t.Fatalf("expected http://[::1]:8096, got %s", h6.base)
	}

	// Bad paths on 0.0.0.0 are still rejected by newAPI.
	if _, err := NewHostAPI("http://0.0.0.0:8080/a/../b", "tok"); err == nil {
		t.Fatal("accepted path traversal on 0.0.0.0")
	}
	if _, err := NewHostAPI("http://0.0.0.0:8080?x=1", "tok"); err == nil {
		t.Fatal("accepted query string on 0.0.0.0")
	}
}

func TestSSRFAndSchemeGuards(t *testing.T) {
	// Forbidden literal IPs & invalid paths rejected across HostAPI constructors.
	forbidden := []string{
		"http://169.254.169.254",
		"https://169.254.169.254",
		"http://100.100.100.200",
		"https://100.100.100.200",
		"http://100.64.0.1",
		"http://[fe80::1]:8080",
		"http://[::ffff:169.254.169.254]",
		"https://[::ffff:100.100.100.200]",
		"http://255.255.255.255",
		"http://224.0.0.1",
		"http://127.0.0.1:8080/a/../b",
		"http://127.0.0.1:8080/a/%2e%2e/b",
		"http://127.0.0.1:8080/a%5cb",
	}
	for _, raw := range forbidden {
		if _, err := NewHostAPI(raw, "tok"); err == nil {
			t.Errorf("NewHostAPI accepted forbidden target %q", raw)
		}
		if _, err := NewConfiguredHostAPI(raw, "tok"); err == nil {
			t.Errorf("NewConfiguredHostAPI accepted forbidden target %q", raw)
		}
	}

	// Untrusted HostAPI rejects public IP over both http and https.
	for _, pub := range []string{"http://198.51.100.10", "https://198.51.100.10"} {
		if _, err := NewHostAPI(pub, "tok"); err == nil {
			t.Errorf("NewHostAPI accepted public target %q", pub)
		}
	}
	// ConfiguredHostAPI rejects plaintext http to public IP, allows https to public IP.
	if _, err := NewConfiguredHostAPI("http://198.51.100.10", "tok"); err == nil {
		t.Error("NewConfiguredHostAPI accepted plaintext http to public IP")
	}
	if _, err := NewConfiguredHostAPI("https://198.51.100.10", "tok"); err != nil {
		t.Errorf("NewConfiguredHostAPI rejected https to public IP: %v", err)
	}

	// Verify shared transport reuse (no per-call Transport clone).
	h1, err := NewHostAPI("http://127.0.0.1:8080", "tok1")
	if err != nil {
		t.Fatal(err)
	}
	h2, err := NewHostAPI("http://10.0.0.5:8080", "tok2")
	if err != nil {
		t.Fatal(err)
	}
	if h1.client.Transport != h2.client.Transport || h1.client.Transport != sharedLocalOnlyTransport {
		t.Fatal("expected NewHostAPI instances to reuse sharedLocalOnlyTransport")
	}

	// Verify DialContext DNS-level SSRF enforcement (metadata, CGNAT, IPv4-mapped, unspecified, public HTTP).
	origLookup := lookupNetIP
	t.Cleanup(func() { lookupNetIP = origLookup })

	dnsCases := []struct {
		name        string
		allowPublic bool
		resolved    []netip.Addr
	}{
		{"metadata", true, []netip.Addr{netip.MustParseAddr("169.254.169.254")}},
		{"aliyun cgnat", true, []netip.Addr{netip.MustParseAddr("100.100.100.200")}},
		{"v4-mapped metadata", true, []netip.Addr{netip.MustParseAddr("::ffff:169.254.169.254")}},
		{"unspecified ipv4", true, []netip.Addr{netip.MustParseAddr("0.0.0.0")}},
		{"unspecified ipv6", true, []netip.Addr{netip.MustParseAddr("::")}},
		{"public on localOnly", false, []netip.Addr{netip.MustParseAddr("198.51.100.20")}},
	}
	for _, tc := range dnsCases {
		t.Run("dial_"+tc.name, func(t *testing.T) {
			lookupNetIP = func(_ context.Context, _, _ string) ([]netip.Addr, error) {
				return tc.resolved, nil
			}
			tr := makeSafeTransport(tc.allowPublic)
			if _, err := tr.DialContext(context.Background(), "tcp", "rebind.example:443"); err == nil {
				t.Fatalf("DialContext allowed %s", tc.name)
			}
		})
	}

	// Verify server rejects injected public hostBaseUrl when FBZ_HOST_BASE_URL is unset.
	srv := NewServer(ServerOptions{PluginSecret: "sec"}, func(_ context.Context, _ Invocation) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	req := httptest.NewRequest(http.MethodPost, "/dispatch", strings.NewReader(`{"handler":"aiying.action","hostBaseUrl":"https://198.51.100.10"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FBZ-Plugin-Secret", "sec")
	req.Header.Set("X-FBZ-Plugin-Token", "short-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid_host_api for injected public hostBaseUrl, got %d %s", rec.Code, rec.Body.String())
	}
}
