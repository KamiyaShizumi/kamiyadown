package util

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestSemaphorePriorityPromoteAndFIFO(t *testing.T) {
	sem := NewSemaphore(1)
	if err := sem.AcquireContextWithID(context.Background(), 1, 0); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var order []int64
	var wg sync.WaitGroup

	enqueue := func(id int64) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sem.AcquireContextWithID(context.Background(), id, 0); err != nil {
				t.Errorf("task %d acquire failed: %v", id, err)
				return
			}
			mu.Lock()
			order = append(order, id)
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			sem.Release()
		}()
	}

	enqueue(2)
	enqueue(3)
	enqueue(4)

	deadline := time.Now().Add(2 * time.Second)
	for len(sem.WaitingEntries()) < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(sem.WaitingEntries()); got != 3 {
		t.Fatalf("expected 3 waiters, got %d", got)
	}

	// Promote task 4 to front; must not preempt active holder (task 1).
	p1, already1, ok1 := sem.Promote(4)
	if !ok1 || already1 || p1 <= 0 {
		t.Fatalf("unexpected first Promote(4): prio=%d already=%v ok=%v", p1, already1, ok1)
	}
	// Repeating Promote(4) is idempotent.
	p2, already2, ok2 := sem.Promote(4)
	if !ok2 || !already2 || p2 != p1 {
		t.Fatalf("expected idempotent Promote(4): prio=%d already=%v ok=%v", p2, already2, ok2)
	}
	// Promoting running task 1 fails cleanly.
	if _, _, ok := sem.Promote(1); ok {
		t.Fatal("expected Promote on running task 1 to return false")
	}

	// Verify live queue order is [4, 2, 3].
	entries := sem.WaitingEntries()
	if len(entries) != 3 || entries[0].ID != 4 || entries[1].ID != 2 || entries[2].ID != 3 {
		t.Fatalf("unexpected waiting order: %+v", entries)
	}

	// Release task 1 and verify execution order is [4, 2, 3].
	sem.Release()
	wg.Wait()

	if len(order) != 3 || order[0] != 4 || order[1] != 2 || order[2] != 3 {
		t.Fatalf("expected execution order [4 2 3], got %v", order)
	}
}

func TestSemaphoreCancelWaiterSafety(t *testing.T) {
	sem := NewSemaphore(1)
	if err := sem.AcquireContextWithID(context.Background(), 10, 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- sem.AcquireContextWithID(ctx, 11, 0)
	}()
	deadline := time.Now().Add(time.Second)
	for len(sem.WaitingEntries()) < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if got := len(sem.WaitingEntries()); got != 0 {
		t.Fatalf("expected 0 waiters after cancel, got %d", got)
	}
	sem.Release()
}

func TestSemaphoreHoldAndResume(t *testing.T) {
	sem := NewSemaphore(1)
	if err := sem.AcquireContextWithID(context.Background(), 1, 0); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var order []int64
	var wg sync.WaitGroup
	enqueue := func(id int64) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sem.AcquireContextWithID(context.Background(), id, 0); err != nil {
				t.Errorf("task %d acquire failed: %v", id, err)
				return
			}
			mu.Lock()
			order = append(order, id)
			mu.Unlock()
			sem.Release()
		}()
	}
	enqueue(2)
	enqueue(3)
	deadline := time.Now().Add(time.Second)
	for len(sem.WaitingEntries()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := sem.Hold(1); ok {
		t.Fatal("must not hold running task 1")
	}
	if already, ok := sem.Hold(2); !ok || already {
		t.Fatalf("expected first Hold(2) ok=true already=false, got already=%v ok=%v", already, ok)
	}
	if already, ok := sem.Hold(2); !ok || !already {
		t.Fatalf("expected repeat Hold(2) idempotent, got already=%v ok=%v", already, ok)
	}
	if _, _, ok := sem.Promote(2); ok {
		t.Fatal("must not promote held task 2")
	}

	// Release task 1 -> task 3 must acquire and finish while task 2 remains held!
	sem.Release()
	deadline = time.Now().Add(time.Second)
	for {
		mu.Lock()
		n := len(order)
		mu.Unlock()
		if n >= 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	if len(order) != 1 || order[0] != 3 {
		t.Fatalf("expected only task 3 to run while task 2 is held, got %v", order)
	}
	mu.Unlock()

	// Resume task 2 -> runs immediately since slot is free.
	if already, ok := sem.Resume(2); !ok || already {
		t.Fatalf("expected Resume(2) ok=true already=false, got already=%v ok=%v", already, ok)
	}
	wg.Wait()
	if len(order) != 2 || order[0] != 3 || order[1] != 2 {
		t.Fatalf("expected order [3 2], got %v", order)
	}
}
