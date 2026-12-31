package cloud115

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCumulativeShareSelectsOnlyMissingFiles(t *testing.T) {
	var submitted, otherSeason atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/share/snap":
			switch r.URL.Query().Get("cid") {
			case "", "0":
				fmt.Fprint(w, `{"state":true,"data":{"count":3,"list":[{"n":"Season 2","fc":"0","cid":"2"},{"n":"Season 1","fc":"0","cid":"3"},{"n":"Specials","fc":"0","cid":"4"}]}}`)
			case "2":
				var entries []map[string]any
				for n := 1; n <= 12; n++ {
					entries = append(entries, map[string]any{"n": fmt.Sprintf("Example S02E%02d.mkv", n), "fid": 1000 + n, "fc": 1})
				}
				entries = append(entries, map[string]any{"n": "示例 第十三集.mkv", "fid": json.Number("999999999999999913"), "fc": 1},
					map[string]any{"n": "示例 EP14.mkv", "fid": "1014", "fc": 1},
					map[string]any{"n": "示例 EP14.chs.srt", "fid": "1015", "fc": 1},
					map[string]any{"n": "示例 S02E12-E13.mkv", "fid": "1016", "fc": 1})
				_ = json.NewEncoder(w).Encode(map[string]any{"state": true, "data": map[string]any{"count": len(entries), "list": entries}})
			default:
				otherSeason.Add(1)
				t.Error("scanned excluded season or specials")
			}
		case "/files":
			if r.URL.Query().Get("cid") != "100" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `{"state":true,"count":0,"data":[]}`)
		case "/files/add":
			if r.FormValue("pid") != "100" || r.FormValue("cname") != "Season 2" {
				t.Error(r.Form)
			}
			fmt.Fprint(w, `{"state":true,"cid":"200"}`)
		case "/share/receive":
			submitted.Add(1)
			if r.FormValue("cid") != "200" || r.FormValue("file_id") != "999999999999999913,1014,1015" {
				t.Errorf("wrong transfer payload: %v", r.Form)
			}
			fmt.Fprint(w, `{"state":true}`)
		default:
			t.Errorf("unexpected call: %s", r.URL)
		}
	}))
	defer server.Close()
	client, err := NewClientWithOptions(Options{BaseURL: server.URL, Cookie: "UID=synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	x := NewTransferService(client)
	ctx := context.Background()
	base := Plan{ShareURL: "https://115.com/s/sample", Target: "100", MediaType: "tv", Season: 2, SelectEpisodes: true}
	base.Episodes = []int{13, 14}
	plan, err := x.Prepare(ctx, base)
	if err != nil || !plan.NeedsSeasonFolder || !slices.Equal(plan.Episodes, base.Episodes) {
		t.Fatal(plan, err)
	}
	if ok, err := x.Submit(ctx, plan); err != nil || !ok {
		t.Fatal(ok, err)
	}
	base.Episodes = []int{22}
	if _, err := x.Prepare(ctx, base); !errors.Is(err, ErrShareMissingTargetEpisodes) {
		t.Fatal(err)
	}
	if submitted.Load() != 1 || otherSeason.Load() != 0 {
		t.Fatal("unexpected upstream requests")
	}
}

func TestRollbackOnlyForDefiniteRejectionAndEmptyNewFolder(t *testing.T) {
	for _, tc := range []struct{ name, receipt, folder, expectedDelete string }{
		{"rejected", `{"state":false,"errno":101}`, `{"state":true,"count":0,"data":[]}`, "300"},
		{"ambiguous", `{"message":"queued"}`, `{"state":true,"count":0,"data":[]}`, ""},
		{"not empty", `{"state":false,"errno":101}`, `{"state":true,"count":1,"data":[{"n":"x"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deletes := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/files":
					if r.URL.Query().Get("cid") == "300" {
						fmt.Fprint(w, tc.folder)
					} else {
						fmt.Fprint(w, `{"state":true,"count":0,"data":[]}`)
					}
				case "/files/add":
					if r.FormValue("cname") != "Example (2026) {tmdbid=42}" {
						t.Error(r.Form)
					}
					fmt.Fprint(w, `{"state":true,"cid":"300"}`)
				case "/share/receive":
					fmt.Fprint(w, tc.receipt)
				case "/rb/delete":
					deletes <- r.FormValue("fid[0]")
					fmt.Fprint(w, `{"state":true}`)
				default:
					t.Error(r.URL)
				}
			}))
			defer server.Close()
			c, err := NewClientWithOptions(Options{BaseURL: server.URL, Cookie: "UID=synthetic"})
			if err != nil {
				t.Fatal(err)
			}
			manager := NewTransferService(c)
			confirmed, _ := manager.Submit(context.Background(), Plan{ShareURL: "https://115.com/s/code", Target: "100",
				Title: "Example", Year: 2026, TMDBID: 42, Anchor: true})
			if confirmed {
				t.Fatal("unexpected confirmation")
			}
			deleted := ""
			select {
			case deleted = <-deletes:
			default:
			}
			if deleted != tc.expectedDelete {
				t.Fatalf("deleted %q want %q", deleted, tc.expectedDelete)
			}
		})
	}
}

func TestShareURLAndSnapshotPending(t *testing.T) {
	for _, input := range []string{"https://fake115.com/s/demo", "https://115.com.evil.test/s/demo",
		"https://attacker@115.com/s/demo", "https://115.com/s/demo?pwd=abc&password=def", "https://115.com/s/demo/other"} {
		if _, code, _ := ParsePublicShareURL(input); code != "" {
			t.Fatal(input)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"state":false,"errno":4100021,"error":"正在生成文件快照，操作频繁 UID=synthetic-credential"}`)
	}))
	defer server.Close()
	c, err := NewClientWithOptions(Options{BaseURL: server.URL, Cookie: "UID=synthetic-credential"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.GetShareSnap(context.Background(), ShareSnapRequest{ShareCode: "demo"})
	if err == nil || errors.Is(err, ErrRiskControl) || c.ThrottleStats().TotalTrips != 0 || strings.Contains(err.Error(), "synthetic-credential") {
		t.Fatal(err, c.ThrottleStats())
	}
}
