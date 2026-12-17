package util

import (
	"context"
	"sync"
)

type Semaphore struct {
	mu    sync.Mutex
	limit int
	inUse int
	wait  []chan struct{}
	wg    sync.WaitGroup
}

func NewSemaphore(concurrency int) *Semaphore {
	if concurrency < 1 {
		concurrency = 1
	}
	return &Semaphore{limit: concurrency}
}

func (s *Semaphore) SetLimit(limit int) {
	if limit < 1 {
		limit = 1
	}
	s.mu.Lock()
	s.limit = limit
	s.notifyLocked()
	s.mu.Unlock()
}

func (s *Semaphore) Limit() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limit
}

func (s *Semaphore) notifyLocked() {
	for s.inUse < s.limit && len(s.wait) > 0 {
		ch := s.wait[0]
		s.wait = s.wait[1:]
		s.inUse++
		s.wg.Add(1)
		close(ch)
	}
}

func (s *Semaphore) Acquire() {
	_ = s.AcquireContext(context.Background())
}

func (s *Semaphore) Release() {
	s.mu.Lock()
	if s.inUse > 0 {
		s.inUse--
	}
	s.wg.Done()
	s.notifyLocked()
	s.mu.Unlock()
}

func (s *Semaphore) Wait() {
	s.wg.Wait()
}

func (s *Semaphore) AcquireContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.inUse < s.limit {
		s.inUse++
		s.wg.Add(1)
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.wait = append(s.wait, ch)
	s.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		removed := false
		for i, w := range s.wait {
			if w == ch {
				s.wait = append(s.wait[:i], s.wait[i+1:]...)
				removed = true
				break
			}
		}
		s.mu.Unlock()
		if !removed {
			// Slot was granted concurrently with cancellation; release it cleanly.
			s.Release()
		}
		return ctx.Err()
	}
}
