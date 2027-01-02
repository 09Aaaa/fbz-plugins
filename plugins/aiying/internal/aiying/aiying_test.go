package aiying

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dev.09a.aiying/internal/logx"
	"dev.09a.aiying/internal/resources"
	tg "github.com/amarnathcjd/gogram/telegram"
)

func TestTelethonSessionImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fake.session")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	key := bytes.Repeat([]byte{0xAB}, 256)
	if _, err = db.Exec("CREATE TABLE sessions (dc_id,server_address,port,auth_key)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO sessions VALUES(2,'192.0.2.1',443,?)", key); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	fromDB, err := ImportSQLite(context.Background(), dir, path, 123)
	if err != nil {
		t.Fatal(err)
	}
	raw := append([]byte{2}, net.ParseIP("192.0.2.1").To4()...)
	raw = append(raw, 1, 187)
	raw = append(raw, key...)
	stringSession := "1" + base64.URLEncoding.EncodeToString(raw)
	fromString, err := ImportString(stringSession, 123)
	if err != nil || fromDB != fromString {
		t.Fatal("Telethon formats produced different Gogram sessions")
	}
	if roundtrip, err := ImportString(fromDB, 123); err != nil || roundtrip != fromDB {
		t.Fatal("Gogram round trip failed")
	}
	alias := filepath.Join(dir, "alias.session")
	if err = os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(dir, "oversized.session")
	f, err := os.Create(oversized)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(maxSessionFile + 1); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.session")
	if data, err := os.ReadFile(path); err != nil || os.WriteFile(outsideFile, data, 0600) != nil {
		t.Fatal("could not prepare outside session")
	}
	escapeLink := filepath.Join(dir, "escape.session")
	if err = os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}
	badMagic := filepath.Join(dir, "badmagic.session")
	if err = os.WriteFile(badMagic, []byte("not-a-sqlite-database-header"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"fake.session", dir + "/../" + filepath.Base(dir) + "/fake.session", alias, escapeLink, outsideFile, badMagic, oversized, dir} {
		result, err := ImportSQLite(context.Background(), dir, bad, 123)
		if err == nil || result != "" || strings.Contains(err.Error(), bad) {
			t.Fatalf("invalid path %q was accepted or echoed: %v", bad, err)
		}
	}
	if result, err := ImportSQLite(context.Background(), "", path, 123); err == nil || result != "" {
		t.Fatal("empty allowedRoot was accepted")
	}
	for _, bad := range []string{"1BvX", "1AA", "invalid-secret"} {
		if out, err := ImportString(bad, 123); out != "" || !errors.Is(err, ErrSession) || strings.Contains(err.Error(), bad) {
			t.Fatal("invalid session was accepted or echoed")
		}
	}
}

func TestParseTelegramResources(t *testing.T) {
	const ed2k = "ed2k://|file|Severance.S02E03.1080p.mkv|12582912|0123456789abcdef0123456789abcdef|/"
	message := Message{
		Text: "Severance S02E03 2160p 1.2 GB https://115cdn.com/s/example?password=1234\n" +
			"Severance S02E03 https://anxia.com/s/example2\n提取码：AB12\n" + ed2k + "\n" +
			"Severance S01E03 https://115.com/s/wrong-season\n" +
			"Severance S02E03-E05 https://115.com/s/extra-episodes\n" +
			"Other Show S02E03 https://115.com/s/wrong-title\n" +
			"Severance S02E03 https://fake115.com/s/wrong-domain\n",
		Entities: []Entity{
			{Label: "Severance S02E03 TMDB:42", URL: "https://115.com/s/entity?password=qwer"},
			{Label: "Severance S02E03 TMDB:43", URL: "https://115.com/s/foreign"},
			{Label: "Severance S02 全集", URL: "https://115.com/s/pack"},
		},
	}
	q := resources.Query{Title: "Severance", TMDBID: 42, Season: 2, MediaType: "tv", Episodes: []int{3}}
	rows := Parse(message, q, false)
	if len(rows) != 4 {
		t.Fatalf("got %d resources: %+v", len(rows), rows)
	}
	if rows[0].Password != "qwer" || rows[1].Password != "1234" || rows[1].Quality != "2160p" || rows[1].Size != "1.2 GB" ||
		rows[2].Password != "AB12" || rows[3].Kind != "ed2k" || !reflect.DeepEqual(rows[3].Episodes, []int{3}) {
		t.Fatalf("unexpected metadata: %+v", rows)
	}
	if n := len(Parse(message, q, true)); n != 5 {
		t.Fatalf("whole season setting returned %d resources", n)
	}
}

type fakeConversation struct {
	messages  []Message
	next      int
	clicks    []string
	onSend    func(context.Context) error
	sendErrID int32
	clickErr  error
	closed    func()
	query     string
}

func (f *fakeConversation) Send(ctx context.Context, query string) (int32, error) {
	f.query = query
	if f.onSend != nil {
		if err := f.onSend(ctx); err != nil {
			return f.sendErrID, err
		}
	}
	return 10, nil
}

type fakeIdempotentConversation struct {
	fakeConversation
	onSendID func(context.Context, int64) (int32, error)
}

func (f *fakeIdempotentConversation) SendWithRandomID(ctx context.Context, query string, randomID int64) (int32, error) {
	f.query = query
	if f.onSendID != nil {
		return f.onSendID(ctx, randomID)
	}
	return f.Send(ctx, query)
}
func (f *fakeConversation) Next(ctx context.Context, _ int32, previous *Message) (Message, error) {
	if f.next > 0 && previous == nil {
		return Message{}, errors.New("previous page missing")
	}
	if f.next >= len(f.messages) {
		<-ctx.Done()
		return Message{}, ctx.Err()
	}
	m := f.messages[f.next]
	f.next++
	return m, nil
}
func (f *fakeConversation) Click(_ context.Context, _ Message, b Button) error {
	f.clicks = append(f.clicks, b.Data)
	return f.clickErr
}
func (f *fakeConversation) Close() {
	if f.closed != nil {
		f.closed()
	}
}

func testConfig() Config {
	return Config{Enabled: true, Session: "fake", AppID: 123, AppHash: "fake", MinInterval: time.Nanosecond, Timeout: time.Second}
}

func TestSearchPaginatesEditedReplyAndDeduplicates(t *testing.T) {
	const resource = "Severance S02E03 https://115.com/s/first"
	const next = "page:0123456789abcdef:2"
	conn := &fakeConversation{messages: []Message{
		{ID: 11, Text: "第 1 页\n" + resource, Buttons: []Button{{Text: "➡️ 下一页", Data: next}}},
		{ID: 11, Text: "第 2 页\n" + resource + "\nSeverance S02E03 https://115.com/s/second",
			Buttons: []Button{{Text: "下一页", Data: "page:ffffffffffffffff:3"}}},
	}}
	e := NewEngine(func(context.Context, Config) (Conversation, error) { return conn, nil })
	out, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Severance", Season: 2, MediaType: "tv", Episodes: []int{3}})
	if err != nil || len(out.Candidates) != 2 || out.Complete || !reflect.DeepEqual(conn.clicks, []string{next}) || conn.query != "Severance" {
		t.Fatalf("search=%+v err=%v clicks=%v query=%q", out, err, conn.clicks, conn.query)
	}
}

func TestSearchBotNoticesAndBackoff(t *testing.T) {
	for _, test := range []struct {
		text    string
		want    resources.Code
		blocked bool
	}{
		{"❌ 本月搜索次数已用尽，请下月再试", resources.MonthlyQuotaExhausted, true},
		{"当月的查询配额已用完", resources.MonthlyQuotaExhausted, true},
		{"月额度已耗尽", resources.MonthlyQuotaExhausted, true},
		{"每月搜索次数用尽", resources.MonthlyQuotaExhausted, true},
		{"本自然月请求已达到配额上限", resources.MonthlyQuotaExhausted, true},
		{"月限已满，请稍候", resources.MonthlyQuotaExhausted, true},
		{"本月限额已用完", resources.MonthlyQuotaExhausted, true},
		{"本月限额已用完，今日无法继续查询", resources.MonthlyQuotaExhausted, true},
		{"月次数受限", resources.MonthlyQuotaExhausted, true},
		{"搜索配额不足，请下月再试", resources.MonthlyQuotaExhausted, true},
		{"额度已达上限，请等待次月恢复", resources.MonthlyQuotaExhausted, true},
		{"请求次数已用尽，等待刷新！", resources.MonthlyQuotaExhausted, true},
		{"❌ 请求次数已用尽，等待刷新！", resources.MonthlyQuotaExhausted, true},
		{"请求次数已用尽", resources.MonthlyQuotaExhausted, true},
		{"查询次数已用尽", resources.MonthlyQuotaExhausted, true},
		{"今日搜索次数已用尽，请下月再试", resources.QuotaExhausted, true},
		{"今日请求次数已用尽，等待刷新！", resources.QuotaExhausted, true},
		{"查询次数已用尽，次日刷新！", resources.QuotaExhausted, true},
		{"请求次数已用尽，1 小时后刷新", resources.QuotaExhausted, true},
		{"请求次数已用尽，30 分钟后重试", resources.QuotaExhausted, true},
		{"请求次数已用尽，60 秒后重试", resources.QuotaExhausted, true},
		{"请求次数已用尽，请稍后再试", resources.QuotaExhausted, true},
		{"请求次数已用尽，请稍候", resources.QuotaExhausted, true},
		{"查询次数已用尽，片刻后重试", resources.QuotaExhausted, true},
		{"请求次数已用尽，请一会儿再试", resources.QuotaExhausted, true},
		{"请求次数已用尽，操作频繁", resources.QuotaExhausted, true},
		{"请求次数已用尽，临时受限", resources.QuotaExhausted, true},
		{"今天的搜索额度已满", resources.QuotaExhausted, true},
		{"每日查询次数达到上限", resources.QuotaExhausted, true},
		{"搜索配额用完，明日重置，下月活动照常", resources.QuotaExhausted, true},
		{"搜索配额用完，明天重置，下月活动照常", resources.QuotaExhausted, true},
		{"搜索配额用完，次日重置，下月活动照常", resources.QuotaExhausted, true},
		{"搜索配额用完，请在 24 小时后搜索，下月活动照常", resources.QuotaExhausted, true},
		{"FloodWait：请求次数受限，下月活动照常", resources.QuotaExhausted, true},
		{"⚠️ 搜索太频繁，请 12 秒后再试", resources.RateLimited, true},
		{"未找到相关资源", resources.NoMatch, false},
	} {
		t.Run(test.text, func(t *testing.T) {
			var opens int
			e := NewEngine(func(context.Context, Config) (Conversation, error) {
				opens++
				return &fakeConversation{messages: []Message{{ID: 11, Text: test.text}}}, nil
			})
			q := resources.Query{Title: "Severance"}
			if _, err := e.Search(context.Background(), testConfig(), q); !errors.Is(err, test.want) {
				t.Fatalf("got %v", err)
			}
			if _, err := e.Search(context.Background(), testConfig(), q); !errors.Is(err, test.want) {
				t.Fatalf("retry got %v", err)
			}
			if (opens == 1) != test.blocked {
				t.Fatalf("opens=%d", opens)
			}
		})
	}
}

func TestQuotaNoticeDoesNotMatchRemainingAllowanceOrFloodWait(t *testing.T) {
	for _, notice := range []string{"本月剩余次数：4", "本月额度未用完", "FLOOD_WAIT_60", "本月额度已用尽 https://115.com/s/fixture"} {
		if reason := quotaNoticeReason(notice); reason != "" {
			t.Fatalf("notice %q classified as %s", notice, reason)
		}
	}
}

func TestQuotaBackoffLogsRedactedBotNotice(t *testing.T) {
	for _, tc := range []struct {
		notice string
		reason resources.Code
	}{
		{"当月配额不足", resources.MonthlyQuotaExhausted},
		{"今天次数达到上限", resources.QuotaExhausted},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			var logs bytes.Buffer
			text := tc.notice + "，账号 123456789；https://example.test/private?token=secret-url\n" +
				"token=secret-token\nCookie: fixture=a; other=secret-cookie\n" + strings.Repeat("核", 110)
			engine := NewEngine(func(context.Context, Config) (Conversation, error) {
				return &fakeConversation{messages: []Message{{ID: 11, Text: text}}}, nil
			})
			engine.SetLogger(logx.New(logx.Options{Writer: &logs}))
			q := resources.Query{Title: "Fixture"}
			for i := 0; i < 2; i++ {
				if _, err := engine.Search(context.Background(), testConfig(), q); !errors.Is(err, tc.reason) {
					t.Fatal(err)
				}
			}
			var entry struct {
				Level, Notice string
				Reason        resources.Code `json:"backoff_reason"`
				Until         time.Time      `json:"backoff_until"`
			}
			state, _ := engine.Status()
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil || entry.Level != "INFO" || entry.Reason != tc.reason ||
				state.BackoffUntil == nil || !entry.Until.Equal(*state.BackoffUntil) || !strings.HasPrefix(entry.Notice, tc.notice) || len([]rune(entry.Notice)) != 100 {
				t.Fatalf("unexpected quota diagnostic %s, err=%v", logs.String(), err)
			}
			for _, secret := range []string{"123456789", "example.test", "secret-url", "secret-token", "secret-cookie"} {
				if strings.Contains(entry.Notice, secret) {
					t.Fatalf("quota diagnostic leaked %q: %s", secret, entry.Notice)
				}
			}
		})
	}
}

func TestMonthlyQuotaPausesUntilShanghaiNewYearAfterRestart(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 10, 8, 35, 0, china)
	opens := 0
	open := func(context.Context, Config) (Conversation, error) {
		opens++
		text := "本月额度已耗尽"
		if opens > 1 {
			text = "Fixture https://115.com/s/fixture"
		}
		return &fakeConversation{messages: []Message{{ID: 11, Text: text}}}, nil
	}
	var saved Snapshot
	var last time.Time
	e := NewEngine(open)
	e.now = func() time.Time { return now }
	e.SetQuotaRecorder(func(_ context.Context, state Snapshot, stamp time.Time) error {
		saved, last = state, stamp
		return nil
	})
	q := resources.Query{Title: "Fixture", MediaType: "movie"}
	if _, err := e.Search(ctx, testConfig(), q); !errors.Is(err, resources.MonthlyQuotaExhausted) {
		t.Fatal(err)
	}
	deadline := time.Date(2027, 1, 1, 0, 5, 0, 0, china)
	if saved.BackoffReason != resources.MonthlyQuotaExhausted || saved.BackoffUntil == nil || !saved.BackoffUntil.Equal(deadline) || saved.Queries != 1 {
		t.Fatalf("incorrect persisted monthly quota: %+v", saved)
	}
	reopened := NewEngine(open)
	reopened.now = e.now
	reopened.RestoreQuota(saved, last)
	for _, stamp := range []time.Time{now, now.AddDate(0, 0, 1), deadline.Add(-time.Second)} {
		now = stamp
		if _, err := reopened.Search(ctx, testConfig(), q); !errors.Is(err, resources.MonthlyQuotaExhausted) || opens != 1 {
			t.Fatalf("monthly lock lifted at %s: err=%v opens=%d", now, err, opens)
		}
	}
	now = deadline
	if res, err := reopened.Search(ctx, testConfig(), q); err != nil || !res.Complete || len(res.Candidates) != 1 || opens != 2 {
		t.Fatalf("search did not resume at %s: res=%+v err=%v opens=%d", now, res, err, opens)
	}
	if state, _ := reopened.Status(); state.BackoffUntil != nil || state.Queries != 1 {
		t.Fatalf("wrong quota after resumption: %+v", state)
	}
}

func TestObservedRefreshNoticeLocksUntilNextMonthAndCrossesYear(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name         string
		now          time.Time
		reply        string
		wantReason   resources.Code
		wantDeadline time.Time
	}{
		{
			name:         "production refresh notice in December crosses year",
			now:          time.Date(2026, 12, 21, 13, 11, 0, 0, china),
			reply:        "请求次数已用尽，等待刷新！",
			wantReason:   resources.MonthlyQuotaExhausted,
			wantDeadline: time.Date(2027, 1, 1, 0, 5, 0, 0, china),
		},
		{
			name:         "production refresh notice mid-year locks until next month",
			now:          time.Date(2026, 6, 15, 10, 0, 0, 0, china),
			reply:        "请求次数已用尽，等待刷新！",
			wantReason:   resources.MonthlyQuotaExhausted,
			wantDeadline: time.Date(2026, 7, 1, 0, 5, 0, 0, china),
		},
		{
			name:         "explicit today notice stays short 20m backoff",
			now:          time.Date(2026, 12, 21, 13, 11, 0, 0, china),
			reply:        "今日请求次数已用尽，等待刷新！",
			wantReason:   resources.QuotaExhausted,
			wantDeadline: time.Date(2026, 12, 21, 13, 31, 0, 0, china),
		},
		{
			name:         "explicit next-day notice stays short 20m backoff",
			now:          time.Date(2026, 12, 21, 13, 11, 0, 0, china),
			reply:        "查询次数已用尽，次日刷新！",
			wantReason:   resources.QuotaExhausted,
			wantDeadline: time.Date(2026, 12, 21, 13, 31, 0, 0, china),
		},
		{
			name:         "temporary retry hint stays short 20m backoff",
			now:          time.Date(2026, 12, 21, 13, 11, 0, 0, china),
			reply:        "请求次数已用尽，请稍后再试",
			wantReason:   resources.QuotaExhausted,
			wantDeadline: time.Date(2026, 12, 21, 13, 31, 0, 0, china),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := tc.now
			opens := 0
			open := func(context.Context, Config) (Conversation, error) {
				opens++
				text := tc.reply
				if opens > 1 {
					text = "Fixture https://115.com/s/fixture"
				}
				return &fakeConversation{messages: []Message{{ID: 11, Text: text}}}, nil
			}
			var saved Snapshot
			var last time.Time
			e := NewEngine(open)
			e.now = func() time.Time { return now }
			e.SetQuotaRecorder(func(_ context.Context, state Snapshot, stamp time.Time) error {
				saved, last = state, stamp
				return nil
			})
			q := resources.Query{Title: "Fixture", MediaType: "movie"}
			if _, err := e.Search(ctx, testConfig(), q); !errors.Is(err, tc.wantReason) {
				t.Fatalf("got err=%v want %s", err, tc.wantReason)
			}
			if saved.BackoffReason != tc.wantReason || saved.BackoffUntil == nil || !saved.BackoffUntil.Equal(tc.wantDeadline) {
				t.Fatalf("saved=%+v want reason=%s until=%s", saved, tc.wantReason, tc.wantDeadline)
			}
			reopened := NewEngine(open)
			reopened.now = func() time.Time { return now }
			reopened.RestoreQuota(saved, last)
			now = tc.wantDeadline.Add(-time.Second)
			if _, err := reopened.Search(ctx, testConfig(), q); !errors.Is(err, tc.wantReason) || opens != 1 {
				t.Fatalf("lock lifted early: err=%v opens=%d", err, opens)
			}
			now = tc.wantDeadline
			if res, err := reopened.Search(ctx, testConfig(), q); err != nil || !res.Complete || len(res.Candidates) != 1 || opens != 2 {
				t.Fatalf("did not resume at deadline: res=%+v err=%v opens=%d", res, err, opens)
			}
		})
	}
}

func TestRemoteQuotaUsesShortProbeAndRestoresFloodWait(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 21, 0, 0, 15, 0, china)
	opens := 0
	open := func(context.Context, Config) (Conversation, error) {
		opens++
		if opens == 2 {
			return nil, FloodWait(93 * time.Second)
		}
		return &fakeConversation{messages: []Message{{ID: 11, Text: "今日搜索次数已用尽，请明日再试"}}}, nil
	}
	e := NewEngine(open)
	e.now = func() time.Time { return now }
	q := resources.Query{Title: "Fixture"}
	if _, err := e.Search(ctx, testConfig(), q); !errors.Is(err, resources.QuotaExhausted) {
		t.Fatal(err)
	}
	state, _ := e.Status()
	if state.Queries != 1 || state.BackoffUntil == nil || !state.BackoffUntil.Equal(now.Add(20*time.Minute)) {
		t.Fatalf("expected a 20-minute probe window: %+v", state)
	}
	reopened := NewEngine(open)
	reopened.now = e.now
	reopened.RestoreQuota(state, now)
	if _, err := reopened.Search(ctx, testConfig(), q); !errors.Is(err, resources.QuotaExhausted) || opens != 1 {
		t.Fatalf("restart lost short backoff: err=%v opens=%d", err, opens)
	}
	now = *state.BackoffUntil
	if _, err := reopened.Search(ctx, testConfig(), q); !errors.Is(err, resources.RateLimited) || opens != 2 {
		t.Fatalf("did not probe on time: err=%v opens=%d", err, opens)
	}
	state, _ = reopened.Status()
	if state.BackoffUntil == nil || !state.BackoffUntil.Equal(now.Add(93*time.Second)) {
		t.Fatalf("unexpected FloodWait duration: %+v", state)
	}
	e.RestoreQuota(state, now)
	if _, err := e.Search(ctx, testConfig(), q); !errors.Is(err, resources.RateLimited) || opens != 2 {
		t.Fatalf("restart ignored FloodWait: err=%v opens=%d", err, opens)
	}
}

func TestSearchSerialCancellationAndNoSend(t *testing.T) {
	var opens, live atomic.Int32
	started := make(chan struct{})
	wait := make(chan struct{})
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		if live.Add(1) != 1 {
			t.Error("overlapping conversations")
		}
		opens.Add(1)
		return &fakeConversation{
			onSend: func(ctx context.Context) error {
				close(started)
				select {
				case <-wait:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
			closed:   func() { live.Add(-1) },
			messages: []Message{{ID: 11, Text: "今日剩余次数: 4\nSeverance https://115.com/s/first"}},
		}, nil
	})
	cfg := testConfig()
	q := resources.Query{Title: "Severance", MediaType: "movie"}
	done := make(chan error, 1)
	go func() { _, err := e.Search(context.Background(), cfg, q); done <- err }()
	<-started
	short, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if _, err := e.Search(short, cfg, q); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting query got %v", err)
	}
	close(wait)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	state, connected := e.Status()
	if connected || state.Queries != 1 || state.Remaining == nil || *state.Remaining != 4 {
		t.Fatalf("unexpected quota: %+v", state)
	}
	for _, title := range []string{"https://115.com/s/x", "115.com/s/x", "/start", "hello\n/start"} {
		if _, err := e.Search(context.Background(), cfg, resources.Query{Title: title}); !errors.Is(err, resources.NoMatch) {
			t.Fatalf("unsafe search accepted: %q", title)
		}
	}
	cfg.Enabled = false
	if _, err := e.Search(context.Background(), cfg, q); !errors.Is(err, resources.Disabled) {
		t.Fatalf("disabled got %v", err)
	}
	cfg.Enabled, cfg.Session = true, ""
	if _, err := e.Search(context.Background(), cfg, q); !errors.Is(err, resources.Unauthorized) {
		t.Fatalf("logged out got %v", err)
	}
	if opens.Load() != 1 {
		t.Fatalf("opened %d conversations", opens.Load())
	}
}

func TestSearchTimeoutClosesConversation(t *testing.T) {
	closed := false
	conn := &fakeConversation{closed: func() { closed = true }}
	e := NewEngine(func(context.Context, Config) (Conversation, error) { return conn, nil })
	cfg := testConfig()
	cfg.Timeout = 10 * time.Millisecond
	if _, err := e.Search(context.Background(), cfg, resources.Query{Title: "Severance"}); !errors.Is(err, context.DeadlineExceeded) || !closed {
		t.Fatalf("timeout=%v closed=%v", err, closed)
	}
}

func TestFindReplyAscendingAndIgnoresURLButtons(t *testing.T) {
	const botID int64 = 999
	mkMsg := func(id int32, text string, markup tg.ReplyMarkup) *tg.MessageObj {
		return &tg.MessageObj{
			ID:          id,
			Message:     text,
			PeerID:      &tg.PeerUser{UserID: botID},
			FromID:      &tg.PeerUser{UserID: botID},
			ReplyMarkup: markup,
		}
	}
	urlOnlyMarkup := &tg.ReplyInlineMarkup{
		Rows: []*tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{&tg.KeyboardButtonURL{Text: "加入频道", URL: "https://t.me/example"}}}},
	}
	pageMarkup := &tg.ReplyInlineMarkup{
		Rows: []*tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{&tg.KeyboardButtonCallback{Text: "下一页", Data: []byte("page:0123456789abcdef:2")}}}},
	}

	// 1. Placeholder with URL button only must NOT be treated as terminal.
	if _, ok := findReply([]tg.Message{mkMsg(101, "正在搜索，请稍候...", urlOnlyMarkup)}, botID, 100, nil); ok {
		t.Fatal("placeholder with URL button prematurely matched")
	}

	// 2. Descending history from Telegram: ascending scan must pick msg 101 before msg 102.
	rows := []tg.Message{
		mkMsg(102, "推广 Severance https://115.com/s/promo", urlOnlyMarkup),
		mkMsg(101, "第 1 页\nSeverance https://115.com/s/real", pageMarkup),
	}
	got, ok := findReply(rows, botID, 100, nil)
	if !ok || got.ID != 101 || !strings.Contains(got.Text, "real") {
		t.Fatalf("expected msg 101, got %+v ok=%v", got, ok)
	}

	// 3. Pagination: edited in-place msg 101 must match ahead of newer msg 102.
	prev := &Message{ID: 101, Text: "第 1 页\nSeverance https://115.com/s/real"}
	editedRows := []tg.Message{
		mkMsg(102, "广告 Severance https://115.com/s/ad", urlOnlyMarkup),
		mkMsg(101, "第 2 页\nSeverance https://115.com/s/page2", pageMarkup),
	}
	got2, ok := findReply(editedRows, botID, 100, prev)
	if !ok || got2.ID != 101 || !strings.Contains(got2.Text, "page2") {
		t.Fatalf("expected in-place edited msg 101, got %+v ok=%v", got2, ok)
	}

	// 4. Message with only pagination callback button matching pageData is terminal.
	got3, ok := findReply([]tg.Message{mkMsg(101, "结果如下", pageMarkup)}, botID, 100, nil)
	if !ok || got3.ID != 101 {
		t.Fatalf("pagination callback button did not match: %+v ok=%v", got3, ok)
	}

	// 5. Message with a resource KeyboardButtonURL (e.g. 115 link) IS terminal and preserves Button.URL,
	//    while non-resource URL buttons stay stripped of URL.
	resButtonMarkup := &tg.ReplyInlineMarkup{
		Rows: []*tg.KeyboardButtonRow{{Buttons: []tg.KeyboardButton{
			&tg.KeyboardButtonURL{Text: "🔗 网盘链接", URL: "https://115cdn.com/s/inception115"},
			&tg.KeyboardButtonURL{Text: "加入频道", URL: "https://t.me/example"},
		}}},
	}
	got4, ok := findReply([]tg.Message{mkMsg(101, "🎬 盗梦空间 (2010)\n📦 大小：18.5GB\n🏷 4K HDR 中字", resButtonMarkup)}, botID, 100, nil)
	if !ok || got4.ID != 101 || len(got4.Buttons) != 2 || got4.Buttons[0].URL != "https://115cdn.com/s/inception115" || got4.Buttons[1].URL != "" {
		t.Fatalf("resource URL button snapshot mismatch: got=%+v ok=%v", got4, ok)
	}
}

func TestConnectTimeoutBounds(t *testing.T) {
	shortCtx, cancelShort := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancelShort()
	if _, err := connectTimeout(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("sub-200ms remaining got err=%v", err)
	}
	longCtx, cancelLong := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelLong()
	if d, err := connectTimeout(longCtx); err != nil || d != 15*time.Second {
		t.Fatalf("30s deadline got d=%v err=%v", d, err)
	}
	midCtx, cancelMid := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelMid()
	if d, err := connectTimeout(midCtx); err != nil || d <= 4*time.Second || d > 5*time.Second {
		t.Fatalf("5s deadline got d=%v err=%v", d, err)
	}
}

func TestGogramConnectionsReuseResetAndUnauthorized(t *testing.T) {
	var connects atomic.Int32
	var pools GogramConnections
	pools.connect = func(ctx context.Context, cfg Config) (*gogramConversation, error) {
		connects.Add(1)
		if cfg.Session == "bad" {
			return nil, resources.Unauthorized
		}
		raw, err := tg.NewClient(tg.ClientConfig{AppID: cfg.AppID, AppHash: cfg.AppHash, MemorySession: true, NoPreconnect: true, DisableCache: true, NoUpdates: true, LogLevel: tg.LogDisable})
		if err != nil {
			return nil, err
		}
		tctx, tcancel := context.WithCancel(context.Background())
		fctx, ffail := context.WithCancelCause(tctx)
		done := make(chan struct{})
		close(done)
		return &gogramConversation{
			client: &telegramClient{
				Client:      raw,
				tunnel:      &tunnelState{stop: tcancel, failure: fctx, fail: ffail},
				connectDone: done,
			},
		}, nil
	}
	cfg := Config{AppID: 123, AppHash: "h", Session: "good", Bot: "ayclub_bot"}
	c1, err := pools.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Closing an inactive/non-TCP fake client triggers release & disconnect cleanly without panic.
	c1.Close()
	c1.Close()

	// Unauthorized error is cached per config until Reset or config change.
	badCfg := cfg
	badCfg.Session = "bad"
	if _, err := pools.Open(context.Background(), badCfg); !errors.Is(err, resources.Unauthorized) {
		t.Fatalf("want Unauthorized, got %v", err)
	}
	before := connects.Load()
	if _, err := pools.Open(context.Background(), badCfg); !errors.Is(err, resources.Unauthorized) || connects.Load() != before {
		t.Fatalf("rejected session reconnected: connects=%d before=%d err=%v", connects.Load(), before, err)
	}
	pools.Reset()
	if _, err := pools.Open(context.Background(), badCfg); !errors.Is(err, resources.Unauthorized) || connects.Load() != before+1 {
		t.Fatalf("Reset did not clear rejected state: connects=%d before=%d err=%v", connects.Load(), before, err)
	}
	pools.Reset()
}

func TestMonthlyQuotaPersistFailureLogsWarningRetainsLockAndRetries(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 6, 15, 10, 0, 0, 0, china)
	var logs bytes.Buffer
	var recordCalls atomic.Int32
	var failPersist atomic.Bool
	failPersist.Store(true)

	opens := 0
	engine := NewEngine(func(context.Context, Config) (Conversation, error) {
		opens++
		return &fakeConversation{messages: []Message{{ID: 11, Text: "本月搜索次数已用尽，请下月再试"}}}, nil
	})
	engine.now = func() time.Time { return now }
	engine.SetLogger(logx.New(logx.Options{Writer: &logs}))
	engine.SetQuotaRecorder(func(_ context.Context, _ Snapshot, _ time.Time) error {
		n := recordCalls.Add(1)
		// First call is pre-send persist (succeeds), second is post-backoff persist (fails), third is retry (succeeds).
		if n == 2 && failPersist.Load() {
			return errors.New("disk busy")
		}
		return nil
	})

	q := resources.Query{Title: "Fixture", MediaType: "movie"}
	if _, err := engine.Search(ctx, testConfig(), q); !errors.Is(err, resources.MonthlyQuotaExhausted) {
		t.Fatalf("expected MonthlyQuotaExhausted, got %v", err)
	}
	if !strings.Contains(logs.String(), "Aiying quota persistence failed") {
		t.Fatalf("expected redacted persistence warning log, got %s", logs.String())
	}

	// Next search MUST stay locked in memory (no second Telegram open) and retry persistence!
	failPersist.Store(false)
	if _, err := engine.Search(ctx, testConfig(), q); !errors.Is(err, resources.MonthlyQuotaExhausted) {
		t.Fatalf("in-memory lock was bypassed after persist failure: %v", err)
	}
	if opens != 1 {
		t.Fatalf("expected 1 Telegram open, got %d", opens)
	}
	if recordCalls.Load() < 3 {
		t.Fatalf("expected persistence retry on locked search, got %d record calls", recordCalls.Load())
	}
}

func TestSearchQueueAndMinIntervalDoNotConsumeSearchTimeout(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var opens atomic.Int32

	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		n := opens.Add(1)
		if n == 1 {
			return &fakeConversation{
				onSend: func(ctx context.Context) error {
					close(firstStarted)
					select {
					case <-releaseFirst:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
				messages: []Message{{ID: 11, Text: "Show1 https://115.com/s/first1"}},
			}, nil
		}
		return &fakeConversation{
			onSend: func(ctx context.Context) error {
				// Confirm search 2 still gets a fresh search timeout after waiting > Timeout in queue + min_interval.
				dl, ok := ctx.Deadline()
				if !ok || time.Until(dl) < 50*time.Millisecond {
					return errors.New("search timeout was consumed by queue/min_interval wait")
				}
				return nil
			},
			messages: []Message{{ID: 12, Text: "Show2 https://115.com/s/second2"}},
		}, nil
	})

	cfg := testConfig()
	cfg.Timeout = 80 * time.Millisecond
	cfg.MinInterval = 40 * time.Millisecond

	errCh1 := make(chan error, 1)
	go func() {
		_, err := e.Search(context.Background(), cfg, resources.Query{Title: "Show1", MediaType: "movie"})
		errCh1 <- err
	}()
	<-firstStarted

	errCh2 := make(chan error, 1)
	go func() {
		res, err := e.Search(context.Background(), cfg, resources.Query{Title: "Show2", MediaType: "movie"})
		if err == nil && len(res.Candidates) != 1 {
			err = errors.New("missing candidate for search 2")
		}
		errCh2 <- err
	}()

	// Hold slot for 60ms + 40ms min_interval = 100ms > 80ms cfg.Timeout!
	time.Sleep(60 * time.Millisecond)
	close(releaseFirst)

	if err := <-errCh1; err != nil {
		t.Fatalf("search 1 failed: %v", err)
	}
	if err := <-errCh2; err != nil {
		t.Fatalf("search 2 failed (queue/min_interval ate cfg.Timeout): %v", err)
	}
	if opens.Load() != 2 {
		t.Fatalf("expected 2 opens, got %d", opens.Load())
	}
}

func TestSearchInsufficientRemainingDeadlineFailsFastWithoutOpen(t *testing.T) {
	var opens atomic.Int32
	var logs bytes.Buffer
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		opens.Add(1)
		return &fakeConversation{messages: []Message{{ID: 11, Text: "Fixture https://115.com/s/x"}}}, nil
	})
	e.SetLogger(logx.New(logx.Options{Writer: &logs}))

	cfg := testConfig()
	cfg.AppHash = "super-secret-hash-xyz"
	cfg.Session = "1BvXSecretSessionTokenString1234567890abcdef"
	cfg.Proxy = "http://user:proxypass@192.0.2.5:8080"

	shortParent, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	_, err := e.Search(shortParent, cfg, resources.Query{Title: "Fixture", MediaType: "tv", TMDBID: 108545})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded for <6s remaining deadline, got %v", err)
	}
	if opens.Load() != 0 {
		t.Fatalf("expected 0 Telegram opens on insufficient deadline, got %d", opens.Load())
	}
	out := logs.String()
	if !strings.Contains(out, `"stage":"deadline_guard"`) || !strings.Contains(out, `"reason":"insufficient_remaining_deadline"`) {
		t.Fatalf("expected sanitized deadline_guard warn log, got %s", out)
	}
	for _, secret := range []string{"super-secret-hash-xyz", "1BvXSecret", "proxypass", "192.0.2.5"} {
		if strings.Contains(out, secret) {
			t.Fatalf("search failure log leaked %q: %s", secret, out)
		}
	}
}

func TestSearchSendTransientErrorReconnectsAndRetriesOnce(t *testing.T) {
	// (a) Idempotent conversation (reusing same RandomID) retries once on msgID==0 + transient transport error.
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"eof", io.EOF},
		{"econnreset", syscall.ECONNRESET},
		{"tls_error", errors.New("tls: bad record MAC")},
	} {
		t.Run("same_random_id_"+tc.name, func(t *testing.T) {
			var opens, closes atomic.Int32
			var seenRandomIDs []int64
			var logs bytes.Buffer
			e := NewEngine(func(context.Context, Config) (Conversation, error) {
				n := opens.Add(1)
				return &fakeIdempotentConversation{
					fakeConversation: fakeConversation{
						closed:   func() { closes.Add(1) },
						messages: []Message{{ID: 11, Text: "Show https://115.com/s/retried1"}},
					},
					onSendID: func(_ context.Context, rid int64) (int32, error) {
						seenRandomIDs = append(seenRandomIDs, rid)
						if n == 1 {
							return 0, tc.err
						}
						return 10, nil
					},
				}, nil
			})
			e.SetLogger(logx.New(logx.Options{Writer: &logs}))

			res, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Show", MediaType: "movie", TMDBID: 123})
			if err != nil || len(res.Candidates) != 1 {
				t.Fatalf("expected single idempotent reconnect retry to succeed, res=%+v err=%v", res, err)
			}
			state, _ := e.Status()
			if opens.Load() != 2 || closes.Load() != 2 || state.Queries != 1 {
				t.Fatalf("opens=%d closes=%d queries=%d (want 2, 2, 1)", opens.Load(), closes.Load(), state.Queries)
			}
			if len(seenRandomIDs) != 2 || seenRandomIDs[0] == 0 || seenRandomIDs[0] != seenRandomIDs[1] {
				t.Fatalf("retry must reuse identical non-zero RandomID, got %v", seenRandomIDs)
			}
		})
	}

	// (b) msgID > 0 + EOF MUST NEVER retry (even on an idempotent conversation).
	t.Run("nonzero_msgid_with_eof_never_retries", func(t *testing.T) {
		var opens atomic.Int32
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			opens.Add(1)
			return &fakeIdempotentConversation{
				onSendID: func(context.Context, int64) (int32, error) {
					return 10, io.EOF
				},
			}, nil
		})
		if _, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Show", MediaType: "movie", TMDBID: 124}); err == nil {
			t.Fatal("expected error when Send returns msgID>0 with EOF")
		}
		if opens.Load() != 1 {
			t.Fatalf("msgID>0 + EOF must never retry, got opens=%d", opens.Load())
		}
	})

	// (c) Ambiguous post-write EOF on a conversation that CANNOT reuse RandomID must NOT retry.
	t.Run("non_idempotent_ambiguous_eof_never_retries", func(t *testing.T) {
		var opens atomic.Int32
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			opens.Add(1)
			return &fakeConversation{
				onSend: func(context.Context) error { return io.EOF },
			}, nil
		})
		if _, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Show", MediaType: "movie", TMDBID: 125}); err == nil {
			t.Fatal("expected error on ambiguous EOF without RandomID reuse")
		}
		if opens.Load() != 1 {
			t.Fatalf("ambiguous EOF without RandomID reuse must never retry, got opens=%d", opens.Load())
		}
	})

	// (d) Proven pre-send disconnect (ErrPreSendDisconnected) on non-idempotent conversation retries once.
	t.Run("pre_send_disconnected_retries_once", func(t *testing.T) {
		var opens atomic.Int32
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			n := opens.Add(1)
			return &fakeConversation{
				onSend: func(context.Context) error {
					if n == 1 {
						return ErrPreSendDisconnected
					}
					return nil
				},
				messages: []Message{{ID: 11, Text: "Show https://115.com/s/presend1"}},
			}, nil
		})
		res, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Show", MediaType: "movie", TMDBID: 126})
		if err != nil || len(res.Candidates) != 1 || opens.Load() != 2 {
			t.Fatalf("expected pre-send disconnect retry to succeed: res=%+v err=%v opens=%d", res, err, opens.Load())
		}
	})

	// (e) Persistent transient failure with same RandomID stops after 1 retry (total 2 opens).
	t.Run("persistent_eof_stops_after_one_retry", func(t *testing.T) {
		var opens atomic.Int32
		var logs bytes.Buffer
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			opens.Add(1)
			return &fakeIdempotentConversation{
				onSendID: func(context.Context, int64) (int32, error) {
					return 0, io.EOF
				},
			}, nil
		})
		e.SetLogger(logx.New(logx.Options{Writer: &logs}))
		if _, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Show", MediaType: "movie", TMDBID: 456}); err == nil {
			t.Fatal("expected error when retry Send also fails with EOF")
		}
		if opens.Load() != 2 {
			t.Fatalf("expected at most 1 retry (2 opens), got %d", opens.Load())
		}
		if !strings.Contains(logs.String(), `"stage":"send_retry"`) {
			t.Fatalf("expected send_retry warning log, got %s", logs.String())
		}
	})
}

func TestSearchOpenSlowLeavesInsufficientDeadlineNoQuotaOrSend(t *testing.T) {
	var sendCalls, closeCalls atomic.Int32
	var logs bytes.Buffer
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		// Consume enough of the 6.2s caller deadline so < 6s remains once Open() returns.
		time.Sleep(350 * time.Millisecond)
		return &fakeConversation{
			onSend: func(context.Context) error {
				sendCalls.Add(1)
				return nil
			},
			closed: func() { closeCalls.Add(1) },
		}, nil
	})
	e.SetLogger(logx.New(logx.Options{Writer: &logs}))

	parentCtx, cancel := context.WithTimeout(context.Background(), 6200*time.Millisecond)
	defer cancel()

	cfg := testConfig()
	cfg.Timeout = 10 * time.Second
	_, err := e.Search(parentCtx, cfg, resources.Query{Title: "SlowOpen", MediaType: "tv", TMDBID: 901})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded after slow Open left <6s, got %v", err)
	}
	state, _ := e.Status()
	if sendCalls.Load() != 0 || state.Queries != 0 || closeCalls.Load() != 1 {
		t.Fatalf("expected 0 sends, 0 quota queries, 1 close; got sends=%d queries=%d closes=%d",
			sendCalls.Load(), state.Queries, closeCalls.Load())
	}
	if !strings.Contains(logs.String(), `"stage":"open_deadline_guard"`) {
		t.Fatalf("expected open_deadline_guard warn log, got %s", logs.String())
	}
}

func TestSearchReconnectInsufficientDeadlineSkipsRetryAndRollsBackPreAccounting(t *testing.T) {
	var opens, sends atomic.Int32
	var logs bytes.Buffer
	var lastSaved Snapshot
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		n := opens.Add(1)
		if n == 2 {
			// Slow reconnect consumes remaining margin below 6s.
			time.Sleep(350 * time.Millisecond)
		}
		return &fakeConversation{
			onSend: func(context.Context) error {
				sends.Add(1)
				if n == 1 {
					return ErrPreSendDisconnected
				}
				return nil
			},
			messages: []Message{{ID: 11, Text: "Show https://115.com/s/never"}},
		}, nil
	})
	e.SetLogger(logx.New(logx.Options{Writer: &logs}))
	e.SetQuotaRecorder(func(_ context.Context, snap Snapshot, _ time.Time) error {
		lastSaved = snap
		return nil
	})

	parentCtx, cancel := context.WithTimeout(context.Background(), 6200*time.Millisecond)
	defer cancel()

	cfg := testConfig()
	cfg.Timeout = 10 * time.Second
	_, err := e.Search(parentCtx, cfg, resources.Query{Title: "RetryBudget", MediaType: "tv", TMDBID: 902})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded when reconnect leaves <6s, got %v", err)
	}
	state, _ := e.Status()
	if opens.Load() != 2 || sends.Load() != 1 || state.Queries != 0 || lastSaved.Queries != 0 {
		t.Fatalf("expected 2 opens, 1 pre-send fail (0 retry sends), and rolled-back queries=0; got opens=%d sends=%d memQueries=%d savedQueries=%d",
			opens.Load(), sends.Load(), state.Queries, lastSaved.Queries)
	}
	if !strings.Contains(logs.String(), `"stage":"retry_deadline_guard"`) {
		t.Fatalf("expected retry_deadline_guard warn log, got %s", logs.String())
	}
}

func TestGogramSendPositiveIDPreservedAcrossTunnelEOFAndNoRetry(t *testing.T) {
	newConvWithPostSendEOF := func() *gogramConversation {
		tctx, tcancel := context.WithCancel(context.Background())
		fctx, ffail := context.WithCancelCause(tctx)
		done := make(chan struct{})
		close(done)
		tunnel := &tunnelState{stop: tcancel, failure: fctx, fail: ffail}
		return &gogramConversation{
			client: &telegramClient{
				tunnel:      tunnel,
				connectDone: done,
			},
			peer:        &tg.InputPeerUser{UserID: 999, AccessHash: 1},
			isConnected: func() bool { return true },
			sendRPC: func(context.Context, *tg.MessagesSendMessageParams) (any, error) {
				// Simulate tunnel EOF right after the SDK received ID=10.
				tunnel.report(fmt.Errorf("%w: %w", resources.Failed, ErrTransientTransport))
				return &tg.UpdateShortSentMessage{ID: 10}, nil
			},
		}
	}

	// 1. Direct SendWithRandomID preserves positive msgID=10 even when tunnel hit EOF.
	conv := newConvWithPostSendEOF()
	id, err := conv.SendWithRandomID(context.Background(), "Severance", 12345)
	if id != 10 || err == nil || !conv.broken.Load() {
		t.Fatalf("expected positive id=10 with broken=true on post-response tunnel EOF, got id=%d err=%v broken=%v", id, err, conv.broken.Load())
	}
	conv.client.tunnel.stop()

	// 2. Engine.Search must NOT retry Send() when positive msgID=10 was returned before tunnel EOF.
	var opens atomic.Int32
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		opens.Add(1)
		c := newConvWithPostSendEOF()
		c.onClose = func(gc *gogramConversation) { gc.client.tunnel.stop() }
		return c, nil
	})
	if _, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "Severance", MediaType: "tv", TMDBID: 903}); err == nil {
		t.Fatal("expected error after post-send tunnel EOF")
	}
	if opens.Load() != 1 {
		t.Fatalf("Engine must NOT retry when Send returned positive ID=10 + tunnel EOF; got opens=%d", opens.Load())
	}
}

func TestGogramConnectionsConcurrentResetDuringDialDoesNotDeadlockOrLeak(t *testing.T) {
	dialStarted := make(chan struct{})
	releaseDial := make(chan struct{})
	var pools GogramConnections
	pools.connect = func(ctx context.Context, cfg Config) (*gogramConversation, error) {
		close(dialStarted)
		<-releaseDial
		raw, err := tg.NewClient(tg.ClientConfig{AppID: cfg.AppID, AppHash: cfg.AppHash, MemorySession: true, NoPreconnect: true, DisableCache: true, NoUpdates: true, LogLevel: tg.LogDisable})
		if err != nil {
			return nil, err
		}
		tctx, tcancel := context.WithCancel(context.Background())
		fctx, ffail := context.WithCancelCause(tctx)
		done := make(chan struct{})
		close(done)
		return &gogramConversation{
			client: &telegramClient{
				Client:      raw,
				tunnel:      &tunnelState{stop: tcancel, failure: fctx, fail: ffail},
				connectDone: done,
			},
		}, nil
	}

	cfg := Config{AppID: 123, AppHash: "h", Session: "good", Bot: "ayclub_bot"}
	openDone := make(chan error, 1)
	go func() {
		_, err := pools.Open(context.Background(), cfg)
		openDone <- err
	}()

	<-dialStarted
	// Reset must complete immediately without blocking on in-flight dial.
	resetDone := make(chan struct{})
	go func() {
		pools.Reset()
		close(resetDone)
	}()
	select {
	case <-resetDone:
	case <-time.After(time.Second):
		t.Fatal("Reset deadlocked while Open was dialing")
	}

	close(releaseDial)
	if err := <-openDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected stale dial after Reset to return context.Canceled, got %v", err)
	}
	pools.mu.Lock()
	cur := pools.current
	pools.mu.Unlock()
	if cur != nil {
		t.Fatal("stale conversation leaked into pools.current after Reset")
	}
}

func TestLatestDeadlineCapsDynamicProviderByContextHardDeadline(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider func() (time.Time, bool)
	}{
		{
			name: "late_28s_waiter_capped_by_5s_work_hard_deadline",
			provider: func() (time.Time, bool) {
				return time.Now().Add(28 * time.Second), true
			},
		},
		{
			name: "no_deadline_waiter_capped_by_5s_work_hard_deadline",
			provider: func() (time.Time, bool) {
				return time.Time{}, false
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var opens atomic.Int32
			var logs bytes.Buffer
			e := NewEngine(func(context.Context, Config) (Conversation, error) {
				opens.Add(1)
				return &fakeConversation{messages: []Message{{ID: 11, Text: "Show https://115.com/s/x"}}}, nil
			})
			e.SetLogger(logx.New(logx.Options{Writer: &logs}))

			baseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			hardDL, _ := baseCtx.Deadline()
			workCtx := WithDeadlineProvider(baseCtx, tc.provider)

			gotDL, ok := LatestDeadline(workCtx)
			if !ok || !gotDL.Equal(hardDL) {
				t.Fatalf("LatestDeadline(workCtx) = (%v, %v), want (%v, true)", gotDL, ok, hardDL)
			}

			_, err := e.Search(workCtx, testConfig(), resources.Query{Title: "Capped5s", MediaType: "tv", TMDBID: 961})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected context.DeadlineExceeded when effective deadline is 5s < 6s, got %v", err)
			}
			state, _ := e.Status()
			if opens.Load() != 0 || state.Queries != 0 {
				t.Fatalf("expected 0 opens and 0 quota queries, got opens=%d queries=%d", opens.Load(), state.Queries)
			}
			if !strings.Contains(logs.String(), `"stage":"deadline_guard"`) {
				t.Fatalf("expected deadline_guard warning log, got %s", logs.String())
			}
		})
	}
}

func TestSearchSlowQuotaPersistLeavesInsufficientDeadlineRollsBackAndSkipsSend(t *testing.T) {
	now := time.Now()
	today := now.In(china).Format("2006-01-02")
	prevLast := now.Add(-10 * time.Second)

	var sendCalls, closeCalls atomic.Int32
	var logs bytes.Buffer
	e := NewEngine(func(context.Context, Config) (Conversation, error) {
		return &fakeIdempotentConversation{
			fakeConversation: fakeConversation{
				onSend: func(context.Context) error {
					sendCalls.Add(1)
					return nil
				},
				closed: func() { closeCalls.Add(1) },
			},
			onSendID: func(context.Context, int64) (int32, error) {
				sendCalls.Add(1)
				return 10, nil
			},
		}, nil
	})
	e.SetLogger(logx.New(logx.Options{Writer: &logs}))
	e.RestoreQuota(Snapshot{Day: today, Queries: 2}, prevLast)

	type persistedRecord struct {
		snap Snapshot
		last time.Time
	}
	var recMu sync.Mutex
	var records []persistedRecord
	e.SetQuotaRecorder(func(_ context.Context, snap Snapshot, stamp time.Time) error {
		recMu.Lock()
		callIdx := len(records) + 1
		records = append(records, persistedRecord{snap: snap, last: stamp})
		recMu.Unlock()
		if callIdx == 1 {
			// Slow initial pre-send quota persistence consumes 350ms of 6.2s budget, leaving ~5.85s < 6s.
			time.Sleep(350 * time.Millisecond)
		}
		return nil
	})

	parentCtx, cancel := context.WithTimeout(context.Background(), 6200*time.Millisecond)
	defer cancel()

	cfg := testConfig()
	cfg.Timeout = 10 * time.Second
	_, err := e.Search(parentCtx, cfg, resources.Query{Title: "SlowPersist", MediaType: "tv", TMDBID: 962})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded after slow quota persist left <6s, got %v", err)
	}
	if sendCalls.Load() != 0 || closeCalls.Load() != 1 {
		t.Fatalf("expected 0 Send calls and 1 Close call, got sends=%d closes=%d", sendCalls.Load(), closeCalls.Load())
	}

	e.mu.Lock()
	memState := e.snapshotLocked()
	memLast := e.last
	pending := e.pendingPersist
	e.mu.Unlock()
	if memState.Queries != 2 || !memLast.Equal(prevLast) || pending {
		t.Fatalf("in-memory pre-accounting did not roll back cleanly: queries=%d (want 2) last=%v (want %v) pending=%v",
			memState.Queries, memLast, prevLast, pending)
	}

	recMu.Lock()
	gotRecords := append([]persistedRecord(nil), records...)
	recMu.Unlock()
	if len(gotRecords) != 2 {
		t.Fatalf("expected 2 quotaRecorder writes (pre-send increment + rollback), got %d: %+v", len(gotRecords), gotRecords)
	}
	if gotRecords[0].snap.Queries != 3 {
		t.Fatalf("expected 1st persist write to have pre-accounted Queries=3, got %+v", gotRecords[0])
	}
	if gotRecords[1].snap.Queries != 2 || !gotRecords[1].last.Equal(prevLast) {
		t.Fatalf("expected 2nd persist write to roll back to Queries=2 and prevLast=%v, got %+v", prevLast, gotRecords[1])
	}
	if !strings.Contains(logs.String(), `"stage":"persist_deadline_guard"`) {
		t.Fatalf("expected persist_deadline_guard warning log, got %s", logs.String())
	}
}

func TestSearchPreRPCTunnelAuthInvalidDoesNotRetryAndRollsBackQuota(t *testing.T) {
	wrapped := preSendUnauthorizedError{}
	if !errors.Is(wrapped, resources.Unauthorized) || resources.Reason(wrapped) != resources.Unauthorized {
		t.Fatalf("preSendUnauthorizedError must unwrap to resources.Unauthorized: Is=%v Reason=%v",
			errors.Is(wrapped, resources.Unauthorized), resources.Reason(wrapped))
	}
	if !isConfirmedUnsent(wrapped) || isTransientTransportError(wrapped) {
		t.Fatalf("preSendUnauthorizedError flags mismatch: confirmedUnsent=%v transient=%v",
			isConfirmedUnsent(wrapped), isTransientTransportError(wrapped))
	}

	newAuthInvalidOnlineConv := func(rpcCalls *atomic.Int32) *gogramConversation {
		tctx, tcancel := context.WithCancel(context.Background())
		fctx, ffail := context.WithCancelCause(tctx)
		done := make(chan struct{})
		close(done)
		tunnel := &tunnelState{stop: tcancel, failure: fctx, fail: ffail}
		tunnel.authInvalid.Store(true)
		return &gogramConversation{
			client: &telegramClient{
				tunnel:      tunnel,
				connectDone: done,
			},
			peer:        &tg.InputPeerUser{UserID: 999, AccessHash: 1},
			isConnected: func() bool { return true },
			onClose:     func(gc *gogramConversation) { gc.client.tunnel.stop() },
			sendRPC: func(context.Context, *tg.MessagesSendMessageParams) (any, error) {
				rpcCalls.Add(1)
				return &tg.UpdateShortSentMessage{ID: 10}, nil
			},
		}
	}

	t.Run("first_send_pre_rpc_auth_invalid_no_retry_and_rolls_back", func(t *testing.T) {
		now := time.Date(2026, 7, 10, 14, 0, 0, 0, china)
		today := now.Format("2006-01-02")
		prevLast := now.Add(-15 * time.Second)

		var opens, rpcCalls atomic.Int32
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			opens.Add(1)
			return newAuthInvalidOnlineConv(&rpcCalls), nil
		})
		e.now = func() time.Time { return now }
		e.RestoreQuota(Snapshot{Day: today, Queries: 2}, prevLast)

		var savedSnap Snapshot
		var savedLast time.Time
		var persistCalls atomic.Int32
		e.SetQuotaRecorder(func(_ context.Context, snap Snapshot, stamp time.Time) error {
			persistCalls.Add(1)
			savedSnap, savedLast = snap, stamp
			return nil
		})

		_, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "AuthInvalid1", MediaType: "movie", TMDBID: 963})
		if !errors.Is(err, resources.Unauthorized) || resources.Reason(err) != resources.Unauthorized {
			t.Fatalf("expected resources.Unauthorized, got err=%v reason=%v", err, resources.Reason(err))
		}
		if opens.Load() != 1 || rpcCalls.Load() != 0 {
			t.Fatalf("expected 1 open (no retry) and 0 sendRPC calls, got opens=%d rpcCalls=%d", opens.Load(), rpcCalls.Load())
		}

		e.mu.Lock()
		memState := e.snapshotLocked()
		memLast := e.last
		e.mu.Unlock()
		if memState.Queries != 2 || !memLast.Equal(prevLast) {
			t.Fatalf("in-memory Queries/last not rolled back: queries=%d (want 2) last=%v (want %v)", memState.Queries, memLast, prevLast)
		}
		if persistCalls.Load() != 2 || savedSnap.Queries != 2 || !savedLast.Equal(prevLast) {
			t.Fatalf("persisted Queries/last not rolled back: persistCalls=%d savedSnap=%+v savedLast=%v (want prevLast=%v)",
				persistCalls.Load(), savedSnap, savedLast, prevLast)
		}
	})

	t.Run("retry_send_pre_rpc_auth_invalid_no_further_retry_and_rolls_back", func(t *testing.T) {
		now := time.Date(2026, 7, 10, 14, 0, 0, 0, china)
		today := now.Format("2006-01-02")
		prevLast := now.Add(-15 * time.Second)

		var opens, rpcCalls atomic.Int32
		e := NewEngine(func(context.Context, Config) (Conversation, error) {
			n := opens.Add(1)
			if n == 1 {
				// Attempt 1 disconnects before RPC (confirmed unsent), triggering single reconnect.
				tctx, tcancel := context.WithCancel(context.Background())
				fctx, ffail := context.WithCancelCause(tctx)
				done := make(chan struct{})
				close(done)
				return &gogramConversation{
					client: &telegramClient{
						tunnel:      &tunnelState{stop: tcancel, failure: fctx, fail: ffail},
						connectDone: done,
					},
					peer:        &tg.InputPeerUser{UserID: 999, AccessHash: 1},
					isConnected: func() bool { return false },
					onClose:     func(gc *gogramConversation) { gc.client.tunnel.stop() },
				}, nil
			}
			// Attempt 2 appears online but tunnel.authInvalid is already set before RPC.
			return newAuthInvalidOnlineConv(&rpcCalls), nil
		})
		e.now = func() time.Time { return now }
		e.RestoreQuota(Snapshot{Day: today, Queries: 2}, prevLast)

		var savedSnap Snapshot
		var savedLast time.Time
		var persistCalls atomic.Int32
		e.SetQuotaRecorder(func(_ context.Context, snap Snapshot, stamp time.Time) error {
			persistCalls.Add(1)
			savedSnap, savedLast = snap, stamp
			return nil
		})

		_, err := e.Search(context.Background(), testConfig(), resources.Query{Title: "AuthInvalid2", MediaType: "movie", TMDBID: 964})
		if !errors.Is(err, resources.Unauthorized) || resources.Reason(err) != resources.Unauthorized {
			t.Fatalf("expected resources.Unauthorized on retry pre-RPC authInvalid, got err=%v reason=%v", err, resources.Reason(err))
		}
		if opens.Load() != 2 || rpcCalls.Load() != 0 {
			t.Fatalf("expected 2 opens (1 reconnect, 0 retries after Unauthorized) and 0 sendRPC calls, got opens=%d rpcCalls=%d",
				opens.Load(), rpcCalls.Load())
		}

		e.mu.Lock()
		memState := e.snapshotLocked()
		memLast := e.last
		e.mu.Unlock()
		if memState.Queries != 2 || !memLast.Equal(prevLast) {
			t.Fatalf("in-memory Queries/last not rolled back after retry authInvalid: queries=%d last=%v", memState.Queries, memLast)
		}
		if persistCalls.Load() != 2 || savedSnap.Queries != 2 || !savedLast.Equal(prevLast) {
			t.Fatalf("persisted Queries/last not rolled back after retry authInvalid: persistCalls=%d savedSnap=%+v savedLast=%v",
				persistCalls.Load(), savedSnap, savedLast)
		}
	})
}
