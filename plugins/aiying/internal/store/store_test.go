package store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dev.09a.aiying/internal/aiying"
	"dev.09a.aiying/internal/resources"
)

func openTest(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db, dir
}

func TestAtomicReservationsAndFailClosed(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Now()
	task := Task{EpisodeKey: EpisodeKey{"show", 1, 2}, TMDBID: 42, Status: Pending}
	if err := s.Enqueue(ctx, []Task{task}, now); err != nil {
		t.Fatal(err)
	}
	transfer := Transfer{Key: "115:example", Series: "show", Season: 1, Episodes: []int{2}, Tasks: []Task{task}}
	invalid := transfer
	invalid.Tasks = append(invalid.Tasks, Task{EpisodeKey: EpisodeKey{"show", 1, 3}, Status: Pending})
	if err := s.ReserveTransfer(ctx, invalid, now); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if mark, err := s.TransferStatus(ctx, transfer.Key); err != nil || mark != "" {
		t.Fatal(mark, err)
	}
	if rows, err := s.Due(ctx, now, 10); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}

	var accepted atomic.Int32
	var group sync.WaitGroup
	for range 10 {
		group.Add(1)
		go func() {
			defer group.Done()
			err := s.ReserveTransfer(ctx, transfer, now)
			if err == nil {
				accepted.Add(1)
			} else if !errors.Is(err, ErrConflict) {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	if accepted.Load() != 1 {
		t.Fatal(accepted.Load())
	}
	if err := s.FinishTransfer(ctx, transfer, false, false, time.Time{}, now); err != nil {
		t.Fatal(err)
	}
	if status, err := s.TransferStatus(ctx, transfer.Key); err != nil || status != "pending" {
		t.Fatal(status, err)
	}
	if tasks, err := s.Due(ctx, now.Add(time.Hour), 10); err != nil || len(tasks) != 0 {
		t.Fatal(tasks, err)
	}
	if err := s.FinishTransfer(ctx, transfer, false, true, time.Time{}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReserveTransfer(ctx, transfer, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTransfer(ctx, transfer, true, false, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if status, err := s.TransferStatus(ctx, transfer.Key); err != nil || status != "confirmed" {
		t.Fatal(status, err)
	}
	scope := Scope{TMDBID: 42, MediaType: "tv", Seasons: map[int][]int{1: {2}}}
	if _, blocked, err := s.BeginDispatch(ctx, "request", "idem-1", scope, now); err != nil || !blocked {
		t.Fatal(blocked, err)
	}
}

func TestRecoveryAndQuotaPersistence(t *testing.T) {
	s, dir := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	until := time.Date(2027, 1, 1, 0, 5, 0, 0, time.FixedZone("Asia/Shanghai", 8*3600))
	var mode string
	var busy int
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy); err != nil || busy != 5000 {
		t.Fatal(busy, err)
	}
	if duplicate, err := Open(dir); err == nil {
		duplicate.Close()
		t.Fatal("allowed two service owners")
	}
	state := aiying.Snapshot{Day: "2026-12-31", Queries: 10, BackoffUntil: &until, BackoffReason: resources.MonthlyQuotaExhausted}
	if err := s.SaveQuota(ctx, state, now); err != nil {
		t.Fatal(err)
	}
	scope := Scope{TMDBID: 42, MediaType: "tv", Seasons: map[int][]int{1: {3}}}
	if state, blocked, err := s.BeginDispatch(ctx, "A", "idem-a", scope, now); err != nil || blocked || state.Status != "" {
		t.Fatal(state, blocked, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RecoverDispatches(ctx, now); err != nil {
		t.Fatal(err)
	}
	if state, blocked, err := s.BeginDispatch(ctx, "A", "idem-a2", scope, now); err != nil || blocked || state.Status != "unconfirmed" {
		t.Fatal(state, blocked, err)
	}
	if _, blocked, err := s.BeginDispatch(ctx, "B", "idem-b", scope, now); err != nil || !blocked {
		t.Fatal(blocked, err)
	}
	disjoint := Scope{TMDBID: 42, MediaType: "tv", Seasons: map[int][]int{1: {4}}}
	if _, blocked, err := s.BeginDispatch(ctx, "C", "idem-c", disjoint, now); err != nil || blocked {
		t.Fatal(blocked, err)
	}
	got, last, err := s.LoadQuota(ctx)
	if err != nil || got.BackoffUntil == nil || !got.BackoffUntil.Equal(until) ||
		got.BackoffReason != resources.MonthlyQuotaExhausted || !last.Equal(now) {
		t.Fatal(got, last, err)
	}
	for i := 0; i < 2; i++ {
		if first, err := s.ClaimNotice(ctx, string(got.BackoffReason), until, now); err != nil || first != (i == 0) {
			t.Fatal(first, err)
		}
	}
}

func TestPartialDispatchExpiresAfterCooldown(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	scope := Scope{TMDBID: 99, MediaType: "tv", Seasons: map[int][]int{1: {1, 2}}}

	if state, blocked, err := s.BeginDispatch(ctx, "req-partial", "idem-1", scope, now); err != nil || blocked || state.Status != "" {
		t.Fatal(state, blocked, err)
	}
	cooldown := now.Add(6 * time.Hour)
	if err := s.FinishDispatch(ctx, "req-partial", "partial", map[string]string{"outcome": "partial"}, cooldown, now); err != nil {
		t.Fatal(err)
	}

	// Within cooldown: returns cached partial even with a new idempotency key.
	if state, blocked, err := s.BeginDispatch(ctx, "req-partial", "idem-2", scope, now.Add(time.Hour)); err != nil || blocked || state.Status != "partial" {
		t.Fatalf("expected cached partial within cooldown, got %+v blocked=%v err=%v", state, blocked, err)
	}

	// After cooldown expires: same idempotency key still replays cached partial.
	if state, blocked, err := s.BeginDispatch(ctx, "req-partial", "idem-1", scope, cooldown.Add(time.Second)); err != nil || blocked || state.Status != "partial" {
		t.Fatalf("expected cached partial for identical idempotency key, got %+v blocked=%v err=%v", state, blocked, err)
	}

	// After cooldown expires with new idempotency key: re-enters processing to fill remaining episodes.
	if state, blocked, err := s.BeginDispatch(ctx, "req-partial", "idem-3", scope, cooldown.Add(time.Second)); err != nil || blocked || state.Status != "" {
		t.Fatalf("expected expired partial to allow re-entry, got %+v blocked=%v err=%v", state, blocked, err)
	}

	// Complete as accepted: accepted stays permanently idempotent even after cooldown.
	if err := s.FinishDispatch(ctx, "req-partial", "accepted", map[string]string{"outcome": "accepted"}, cooldown.Add(6*time.Hour), cooldown.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if state, blocked, err := s.BeginDispatch(ctx, "req-partial", "idem-4", scope, cooldown.Add(48*time.Hour)); err != nil || blocked || state.Status != "accepted" {
		t.Fatalf("expected accepted to stay permanently idempotent, got %+v blocked=%v err=%v", state, blocked, err)
	}
}
