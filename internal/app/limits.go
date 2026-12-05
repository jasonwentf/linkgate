package app

import (
	"context"
	"sync"
)

// concurrencyLimit survives reloads so old and new requests share the same budget.
type concurrencyLimit struct {
	mu          sync.Mutex
	limit, used int
	changed     chan struct{}
	// Only the global limiter tags slots. Taking and releasing them together
	// with used keeps status consistent and excludes group slots waiting on it.
	perGroup map[string]int
}

func newConcurrencyLimit(n int) *concurrencyLimit {
	return &concurrencyLimit{limit: n, changed: make(chan struct{})}
}
func (l *concurrencyLimit) acquire(ctx context.Context, group string) bool {
	for {
		l.mu.Lock()
		if l.used < l.limit {
			l.used++
			if group != "" {
				if l.perGroup == nil {
					l.perGroup = make(map[string]int)
				}
				l.perGroup[group]++
			}
			l.mu.Unlock()
			return true
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}
func (l *concurrencyLimit) release(group string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used--
	if group != "" {
		if l.perGroup[group] == 1 {
			delete(l.perGroup, group)
		} else {
			l.perGroup[group]--
		}
	}
	close(l.changed)
	l.changed = make(chan struct{})
}
func (l *concurrencyLimit) activity() (used, limit int, perGroup map[string]int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	perGroup = make(map[string]int, len(l.perGroup))
	for name, n := range l.perGroup {
		perGroup[name] = n
	}
	return l.used, l.limit, perGroup
}

func (l *concurrencyLimit) resize(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.limit = n
	close(l.changed)
	l.changed = make(chan struct{})
}
