package service

import (
	"context"
	"sync"
	"time"
)

const defaultSearchFlightBudget = 28 * time.Second

type searchFlight struct {
	done      chan struct{}
	waiters   int
	completed bool
	cancel    context.CancelFunc
	resp      ActionResponse
}

type searchFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*searchFlight
}

// Do coalesces concurrent searches sharing the same cacheKey.
//
// The leader executes fn with an independent bounded workCtx (never derived
// from the initiating caller's ctx) so one caller's short deadline or
// cancellation cannot abort other waiting callers. Waiter accounting and map
// eviction happen atomically under g.mu: when the last waiter leaves, the
// entry is removed from g.calls before workCancel() fires so a late-arriving
// caller always starts a fresh flight instead of attaching to a canceled one.
// Panics inside fn are recovered so they can never crash the sidecar process.
func (g *searchFlightGroup) Do(
	ctx context.Context,
	key string,
	budget time.Duration,
	fn func(context.Context) ActionResponse,
	onPanic func() ActionResponse,
) (ActionResponse, bool) {
	if budget <= 0 {
		budget = defaultSearchFlightBudget
	}
	if onPanic == nil {
		onPanic = func() ActionResponse {
			return errResponse("internal_error", "爱影搜索内部异常，请稍后重试")
		}
	}
	if key == "" {
		return runSafely(ctx, fn, onPanic), true
	}

	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*searchFlight)
	}
	if call, ok := g.calls[key]; ok {
		call.waiters++
		g.mu.Unlock()
		return g.wait(ctx, key, call)
	}

	workCtx, workCancel := context.WithTimeout(context.Background(), budget)
	call := &searchFlight{
		done:    make(chan struct{}),
		waiters: 1,
		cancel:  workCancel,
	}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		var resp ActionResponse
		defer func() {
			if r := recover(); r != nil {
				resp = onPanic()
			}
			call.resp = resp
			g.mu.Lock()
			call.completed = true
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			g.mu.Unlock()
			workCancel()
			close(call.done)
		}()
		resp = fn(workCtx)
	}()

	return g.wait(ctx, key, call)
}

func runSafely(ctx context.Context, fn func(context.Context) ActionResponse, onPanic func() ActionResponse) (resp ActionResponse) {
	defer func() {
		if r := recover(); r != nil {
			resp = onPanic()
		}
	}()
	return fn(ctx)
}

func (g *searchFlightGroup) wait(ctx context.Context, key string, call *searchFlight) (ActionResponse, bool) {
	select {
	case <-call.done:
		return call.resp, true
	default:
	}

	select {
	case <-call.done:
		return call.resp, true
	case <-ctx.Done():
		g.mu.Lock()
		call.waiters--
		shouldCancel := false
		if !call.completed && call.waiters == 0 {
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			shouldCancel = true
		}
		g.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return ActionResponse{}, false
	}
}
