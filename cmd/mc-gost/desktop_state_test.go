package main

import (
	"sync"
	"testing"
)

func TestWindowHolderRemembersActivationBeforeWindow(t *testing.T) {
	var h windowHolder
	h.Activate()
	h.Activate()

	var calls int
	h.SetWindow(func() { calls++ })
	if calls != 1 {
		t.Fatalf("activation calls after SetWindow = %d, want 1", calls)
	}

	h.Activate()
	if calls != 2 {
		t.Fatalf("activation calls after Activate = %d, want 2", calls)
	}
}

func TestWindowHolderConcurrentActivation(t *testing.T) {
	var h windowHolder
	var mu sync.Mutex
	calls := 0
	done := make(chan struct{})

	h.SetWindow(func() {
		mu.Lock()
		calls++
		mu.Unlock()
	})

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.Activate()
		}()
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if calls != 32 {
		t.Fatalf("activation calls = %d, want 32", calls)
	}
}

func TestShutdownStateRunsOnce(t *testing.T) {
	var s shutdownState
	calls := 0
	s.Set(func() { calls++ })
	s.Shutdown()
	s.Shutdown()
	if calls != 1 {
		t.Fatalf("shutdown calls = %d, want 1", calls)
	}
}

func TestShutdownStateBeforeSet(t *testing.T) {
	var s shutdownState
	s.Shutdown()
	calls := 0
	s.Set(func() { calls++ })
	if calls != 1 {
		t.Fatalf("shutdown calls = %d, want 1", calls)
	}
	s.Shutdown()
	if calls != 1 {
		t.Fatalf("shutdown calls after second Shutdown = %d, want 1", calls)
	}
}

func TestShutdownStateConcurrent(t *testing.T) {
	var s shutdownState
	var mu sync.Mutex
	calls := 0

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.Shutdown()
		}()
		go func() {
			defer wg.Done()
			s.Set(func() {
				mu.Lock()
				calls++
				mu.Unlock()
			})
		}()
	}
	wg.Wait()
	s.Shutdown()

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("shutdown calls = %d, want 1", calls)
	}
}
