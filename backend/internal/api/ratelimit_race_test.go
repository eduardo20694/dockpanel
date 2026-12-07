package api

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestRateLimitLocalConcurrent(t *testing.T) {
	const goroutines = 64
	const perG = 100
	key := fmt.Sprintf("race-exact-%p", &struct{}{})
	loginLimiter.reset(key)

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < perG; j++ {
				_ = rateLimitLocal(key)
			}
		}()
	}
	wg.Wait()

	if got, want := loginLimiter.count(key, time.Minute), goroutines*perG; got != want {
		t.Fatalf("rateLimitLocal concurrent count = %d, want %d", got, want)
	}
}

func TestWindowLimiterStaysBounded(t *testing.T) {
	l := newWindowLimiter(100)
	for i := 0; i < 5000; i++ {
		l.hit(fmt.Sprintf("ip-%d", i), time.Minute)
	}
	l.mu.Lock()
	n := len(l.entries)
	l.mu.Unlock()
	if n > 100 {
		t.Fatalf("limiter grew to %d entries", n)
	}
}
