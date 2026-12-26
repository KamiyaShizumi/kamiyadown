// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package util

import (
	"context"
	"sort"
	"sync"
)

type WaitInfo struct {
	ID       int64
	Priority int64
	Held     bool
}

type waitEntry struct {
	id       int64
	priority int64
	seq      uint64
	held     bool
	ch       chan struct{}
}

type Semaphore struct {
	mu         sync.Mutex
	limit      int
	inUse      int
	nextSeq    uint64
	promoteSeq int64
	wait       []*waitEntry
	wg         sync.WaitGroup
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

func (s *Semaphore) sortWaitLocked() {
	if len(s.wait) <= 1 {
		return
	}
	sort.SliceStable(s.wait, func(i, j int) bool {
		a, b := s.wait[i], s.wait[j]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		// Keep strict batch creation order for normal (priority 0) keyed waiters.
		if a.priority == 0 && a.id > 0 && b.id > 0 && a.id != b.id {
			return a.id < b.id
		}
		return a.seq < b.seq
	})
}

func (s *Semaphore) notifyLocked() {
	for s.inUse < s.limit && len(s.wait) > 0 {
		idx := -1
		for i, w := range s.wait {
			if !w.held {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		entry := s.wait[idx]
		s.wait = append(s.wait[:idx], s.wait[idx+1:]...)
		s.inUse++
		s.wg.Add(1)
		close(entry.ch)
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
	return s.AcquireContextWithID(ctx, 0, 0)
}

// AcquireContextWithID acquires a slot honoring priority (higher first) and FIFO within the same priority.
// It never preempts already-running holders.
func (s *Semaphore) AcquireContextWithID(ctx context.Context, id int64, initialPriority int64) error {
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
	s.nextSeq++
	if initialPriority > s.promoteSeq {
		s.promoteSeq = initialPriority
	}
	entry := &waitEntry{
		id:       id,
		priority: initialPriority,
		seq:      s.nextSeq,
		ch:       make(chan struct{}),
	}
	s.wait = append(s.wait, entry)
	s.sortWaitLocked()
	s.mu.Unlock()

	select {
	case <-entry.ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		removed := false
		for i, w := range s.wait {
			if w == entry {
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

// Promote moves a non-held waiting entry to the front of the queue without preempting running holders.
// Calling Promote repeatedly on the current prioritized head is idempotent.
func (s *Semaphore) Promote(id int64) (priority int64, alreadyFirst bool, ok bool) {
	if id <= 0 {
		return 0, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	firstActiveIdx := -1
	for i, w := range s.wait {
		if firstActiveIdx < 0 && !w.held {
			firstActiveIdx = i
		}
		if w.id == id {
			idx = i
		}
	}
	if idx < 0 || s.wait[idx].held {
		return 0, false, false
	}
	if idx == firstActiveIdx && s.wait[idx].priority > 0 {
		return s.wait[idx].priority, true, true
	}
	s.promoteSeq++
	s.wait[idx].priority = s.promoteSeq
	prio := s.promoteSeq
	s.sortWaitLocked()
	return prio, false, true
}

// Hold marks a waiting entry as held so it does not consume a slot or start running.
// Returns ok=false if the entry already acquired a slot or is not waiting.
func (s *Semaphore) Hold(id int64) (alreadyHeld bool, ok bool) {
	if id <= 0 {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.wait {
		if w.id == id {
			if w.held {
				return true, true
			}
			w.held = true
			return false, true
		}
	}
	return false, false
}

// Resume releases a held waiting entry back into the active queue and notifies if a slot is free.
// Returns ok=false if the entry already acquired a slot or is not waiting.
func (s *Semaphore) Resume(id int64) (alreadyWaiting bool, ok bool) {
	if id <= 0 {
		return false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.wait {
		if w.id == id {
			if !w.held {
				return true, true
			}
			w.held = false
			s.sortWaitLocked()
			s.notifyLocked()
			return false, true
		}
	}
	return false, false
}

// WaitingEntries returns a snapshot of currently waiting entries in next-to-run order.
func (s *Semaphore) WaitingEntries() []WaitInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]WaitInfo, len(s.wait))
	for i, w := range s.wait {
		out[i] = WaitInfo{ID: w.id, Priority: w.priority, Held: w.held}
	}
	return out
}
