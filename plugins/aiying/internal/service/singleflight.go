package service

import (
	"context"
	"sync"
	"time"

	"dev.09a.aiying/internal/aiying"
)

const defaultSearchFlightBudget = 28 * time.Second

type waiterDeadline struct {
	deadline    time.Time
	hasDeadline bool
}

type flightResult struct {
	resp      ActionResponse
	fromCache bool
}

type searchFlight struct {
	done            chan struct{}
	workCtx         context.Context
	cancel          context.CancelFunc
	completed       bool
	nextWaiterID    uint64
	waiterDeadlines map[uint64]waiterDeadline
	result          flightResult
}

func (c *searchFlight) addWaiterLocked(ctx context.Context) uint64 {
	c.nextWaiterID++
	id := c.nextWaiterID
	dl, ok := ctx.Deadline()
	c.waiterDeadlines[id] = waiterDeadline{deadline: dl, hasDeadline: ok}
	return id
}

type searchFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*searchFlight
}

// Do coalesces concurrent searches sharing the same key.
//
// Key invariants:
//   - The leader executes fn with an independent bounded workCtx (never derived
//     from the initiating caller's ctx) plus a dynamic LatestDeadline provider
//     reflecting the latest deadline among all currently live waiters.
//   - If an existing flight's workCtx is already expired/canceled under g.mu,
//     it is evicted immediately and replaced with a fresh flight.
//   - When the last live waiter leaves on ctx.Done(), the map entry is evicted
//     atomically under g.mu before workCancel() fires.
//   - Panics inside fn are recovered so they can never crash the sidecar.
func (g *searchFlightGroup) Do(
	ctx context.Context,
	key string,
	budget time.Duration,
	fn func(context.Context) flightResult,
	onPanic func() ActionResponse,
) (flightResult, bool) {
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
		if call.workCtx.Err() != nil {
			// Existing flight's workCtx has already expired/canceled even if fn
			// is still unwinding; evict immediately and start a fresh flight.
			delete(g.calls, key)
		} else {
			waiterID := call.addWaiterLocked(ctx)
			g.mu.Unlock()
			return g.wait(ctx, key, call, waiterID)
		}
	}

	baseCtx, workCancel := context.WithTimeout(context.Background(), budget)
	call := &searchFlight{
		done:            make(chan struct{}),
		workCtx:         baseCtx,
		cancel:          workCancel,
		waiterDeadlines: make(map[uint64]waiterDeadline, 2),
	}
	waiterID := call.addWaiterLocked(ctx)
	g.calls[key] = call
	g.mu.Unlock()

	latestDeadline := func() (time.Time, bool) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if len(call.waiterDeadlines) == 0 {
			return baseCtx.Deadline()
		}
		var latest time.Time
		for _, wd := range call.waiterDeadlines {
			if !wd.hasDeadline {
				// At least one live waiter has no caller deadline; let cfg.Timeout / workCtx bound it.
				return time.Time{}, false
			}
			if latest.IsZero() || wd.deadline.After(latest) {
				latest = wd.deadline
			}
		}
		return latest, !latest.IsZero()
	}
	workCtx := aiying.WithDeadlineProvider(baseCtx, latestDeadline)

	go func() {
		var res flightResult
		defer func() {
			if r := recover(); r != nil {
				res = flightResult{resp: onPanic(), fromCache: false}
			}
			call.result = res
			g.mu.Lock()
			call.completed = true
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			g.mu.Unlock()
			workCancel()
			close(call.done)
		}()
		res = fn(workCtx)
	}()

	return g.wait(ctx, key, call, waiterID)
}

func runSafely(ctx context.Context, fn func(context.Context) flightResult, onPanic func() ActionResponse) (res flightResult) {
	defer func() {
		if r := recover(); r != nil {
			res = flightResult{resp: onPanic(), fromCache: false}
		}
	}()
	return fn(ctx)
}

func (g *searchFlightGroup) wait(ctx context.Context, key string, call *searchFlight, waiterID uint64) (flightResult, bool) {
	select {
	case <-call.done:
		return call.result, true
	default:
	}

	select {
	case <-call.done:
		return call.result, true
	case <-ctx.Done():
		g.mu.Lock()
		delete(call.waiterDeadlines, waiterID)
		shouldCancel := false
		if !call.completed && len(call.waiterDeadlines) == 0 {
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			shouldCancel = true
		}
		g.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return flightResult{}, false
	}
}
