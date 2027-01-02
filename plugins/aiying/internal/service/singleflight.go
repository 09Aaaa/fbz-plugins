package service

import (
	"context"
	"sync"
)

type searchFlight struct {
	done    chan struct{}
	mu      sync.Mutex
	waiters int
	cancel  context.CancelFunc
	resp    ActionResponse
}

type searchFlightGroup struct {
	mu    sync.Mutex
	calls map[string]*searchFlight
}

// Do coalesces concurrent searches sharing the same cacheKey.
// Each caller can cancel independently without aborting other waiting callers;
// the underlying leader context is canceled only when all waiters leave.
func (g *searchFlightGroup) Do(ctx context.Context, key string, fn func(context.Context) ActionResponse) (ActionResponse, bool) {
	if key == "" {
		return fn(ctx), true
	}

	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*searchFlight)
	}
	if call, ok := g.calls[key]; ok {
		call.mu.Lock()
		call.waiters++
		call.mu.Unlock()
		g.mu.Unlock()
		return g.wait(ctx, call)
	}

	var flightCtx context.Context
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); ok {
		flightCtx, cancel = context.WithDeadline(context.WithoutCancel(ctx), deadline)
	} else {
		flightCtx, cancel = context.WithCancel(context.WithoutCancel(ctx))
	}

	call := &searchFlight{
		done:    make(chan struct{}),
		waiters: 1,
		cancel:  cancel,
	}
	g.calls[key] = call
	g.mu.Unlock()

	go func() {
		defer func() {
			g.mu.Lock()
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			g.mu.Unlock()
			cancel()
			close(call.done)
		}()
		call.resp = fn(flightCtx)
	}()

	return g.wait(ctx, call)
}

func (g *searchFlightGroup) wait(ctx context.Context, call *searchFlight) (ActionResponse, bool) {
	select {
	case <-call.done:
		return call.resp, true
	default:
	}

	select {
	case <-call.done:
		return call.resp, true
	case <-ctx.Done():
		call.mu.Lock()
		call.waiters--
		shouldCancel := call.waiters == 0
		call.mu.Unlock()
		if shouldCancel {
			call.cancel()
		}
		return ActionResponse{}, false
	}
}
