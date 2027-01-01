//go:build darwin && cgo

package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

type confirmationTestResult struct {
	ok  bool
	err error
}

func startTestConfirmation(b *darwinConfirmations, ctx context.Context) (<-chan uint64, <-chan confirmationTestResult) {
	queue := make(chan uint64, 1)
	done := make(chan confirmationTestResult, 1)
	go func() {
		ok, err := b.confirm(ctx, func(ticket uint64) { queue <- ticket })
		done <- confirmationTestResult{ok, err}
	}()
	return queue, done
}

func awaitConfirmationTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation worker waited for AppKit")
		var zero T
		return zero
	}
}

func TestDarwinConfirmationTimesOutWhileMainQueueIsBlocked(t *testing.T) {
	var bridge darwinConfirmations
	// Model the dispatch queue without starting AppKit or releasing the callback.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	queued, done := startTestConfirmation(&bridge, ctx)
	ticket := awaitConfirmationTest(t, queued)
	if result := awaitConfirmationTest(t, done); result.ok || !errors.Is(result.err, context.DeadlineExceeded) {
		t.Fatalf("queued confirmation did not expire: %+v", result)
	}
	if bridge.active(ticket) {
		t.Fatal("an expired request could still be shown")
	}
	if ok, err := bridge.confirm(context.Background(), func(uint64) { t.Error("queued another alert behind the stalled main thread") }); ok || !errors.Is(err, errDarwinConfirmationBusy) {
		t.Fatalf("unacknowledged dialog did not keep its slot: %v %v", ok, err)
	}
	bridge.finish(ticket, darwinConfirmationResult{confirmed: true}) // stale result after expiry
	queued, done = startTestConfirmation(&bridge, context.Background())
	next := awaitConfirmationTest(t, queued)
	if next == ticket || !bridge.active(next) {
		t.Fatal("new request was not assigned a separate, active ticket")
	}
	bridge.finish(ticket, darwinConfirmationResult{confirmed: true}) // duplicate stale receipt
	if !bridge.active(next) {
		t.Fatal("stale receipt consumed the new request")
	}
	bridge.finish(next, darwinConfirmationResult{}) // canceled by the user
	if result := awaitConfirmationTest(t, done); result.ok || result.err != nil {
		t.Fatalf("user cancellation: %+v", result)
	}
}

func TestDarwinConfirmationCancelWhileVisibleRejectsLateClick(t *testing.T) {
	var bridge darwinConfirmations
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queued, done := startTestConfirmation(&bridge, ctx)
	ticket := awaitConfirmationTest(t, queued)
	if !bridge.active(ticket) {
		t.Fatal("live confirmation could not open")
	}
	if ok, err := bridge.confirm(context.Background(), func(uint64) { t.Error("queued a concurrent alert") }); ok || !errors.Is(err, errDarwinConfirmationBusy) {
		t.Fatalf("concurrent result: %v %v", ok, err)
	}
	cancel() // tray quit or recovery cancellation
	bridge.finish(ticket, darwinConfirmationResult{confirmed: true})
	if result := awaitConfirmationTest(t, done); result.ok || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("a canceled request accepted a late click: %+v", result)
	}
	if ok, err := bridge.confirm(ctx, func(uint64) { t.Error("queued with an already canceled context") }); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled context: %v %v", ok, err)
	}
}

func TestDarwinConfirmationAcceptsOnlyCurrentTimelyResult(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result darwinConfirmationResult
		want   bool
		err    error
	}{
		{"affirmative", darwinConfirmationResult{confirmed: true}, true, nil},
		{"dismissed", darwinConfirmationResult{}, false, nil},
		{"native already modal", darwinConfirmationResult{busy: true}, false, errDarwinConfirmationBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bridge darwinConfirmations
			queued, done := startTestConfirmation(&bridge, context.Background())
			ticket := awaitConfirmationTest(t, queued)
			bridge.finish(ticket, tc.result)
			if result := awaitConfirmationTest(t, done); result.ok != tc.want || !errors.Is(result.err, tc.err) {
				t.Fatalf("confirmation result: %+v", result)
			}
		})
	}
}
