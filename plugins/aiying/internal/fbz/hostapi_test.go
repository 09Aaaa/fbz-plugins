package fbz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHostAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-FBZ-Plugin-Token") != "fixture-token" {
			t.Error("missing short-lived token")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/plugin/config":
			fmt.Fprint(w, `{"values":{"auto_dispatch":false}}`)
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
	if cfg, err := h.Config(ctx); err != nil || string(cfg["auto_dispatch"]) != "false" {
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

func TestFallbackRedirectAndBodyLimit(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Emby-Token") != "fixture-admin" || r.URL.Path != "/api/admin/missing-episodes" {
			t.Error("wrong admin read request")
		}
		switch r.URL.Query().Get("cursor") {
		case "redirect":
			http.Redirect(w, r, target.URL, 307)
		case "large":
			fmt.Fprint(w, strings.Repeat(" ", maxHostBody+1))
		default:
			fmt.Fprint(w, `{"episodes":[{"seriesId":"s","seasonNumber":0,"episodeNumber":1,"status":"missing"}],"nextCursor":"next"}`)
		}
	}))
	defer source.Close()
	api, err := NewFallbackAPI(source.URL, "fixture-admin")
	if err != nil {
		t.Fatal(err)
	}
	rows, next, err := api.Missing(context.Background(), "")
	if err != nil || len(rows) != 1 || next != "next" {
		t.Fatal(rows, next, err)
	}
	for _, cursor := range []string{"redirect", "large"} {
		if _, _, err := api.Missing(context.Background(), cursor); err == nil || strings.Contains(err.Error(), "fixture-admin") {
			t.Fatal(err)
		}
	}
	if leaked.Load() != 0 {
		t.Fatal("followed cross-origin redirect")
	}
}
