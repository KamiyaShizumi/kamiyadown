package lan

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type DirectBufferTier string

const (
	DirectBufferSmall  DirectBufferTier = "small"
	DirectBufferMedium DirectBufferTier = "medium"
	DirectBufferLarge  DirectBufferTier = "large"

	DirectBufferSmallBytes  = 4 << 20  // 4 MiB (16 × 256 KiB)
	DirectBufferMediumBytes = 16 << 20 // 16 MiB (64 × 256 KiB, default)
	DirectBufferLargeBytes  = 48 << 20 // 48 MiB (192 × 256 KiB)

	// GlobalDirectBufferHardCapBytes hard-caps aggregate direct-mode RAM across all concurrent transfers.
	GlobalDirectBufferHardCapBytes = 96 << 20 // 96 MiB (384 × 256 KiB)

	// DirectMinReservedChunks guarantees each active direct stream a 2 MiB fairness floor without pre-allocation.
	DirectMinReservedChunks = 8
)

type DirectBufferSpec struct {
	Tier          DirectBufferTier `json:"tier"`
	Label         string           `json:"label"`
	CapacityBytes int64            `json:"capacityBytes"`
	CapacityMB    int              `json:"capacityMb"`
	ChunkBytes    int              `json:"chunkBytes"`
	MaxChunks     int              `json:"maxChunks"`
	TempDiskBytes int64            `json:"tempDiskBytes"`
}

func NormalizeDirectBufferTier(raw string) DirectBufferTier {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(DirectBufferSmall):
		return DirectBufferSmall
	case string(DirectBufferLarge):
		return DirectBufferLarge
	default:
		return DirectBufferMedium
	}
}

func ValidateDirectBufferTier(raw string) error {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(DirectBufferSmall), string(DirectBufferMedium), string(DirectBufferLarge):
		return nil
	default:
		return fmt.Errorf("无效的直传主机缓冲档位：%s（仅支持 small / medium / large）", raw)
	}
}

func SpecForDirectBufferTier(tier DirectBufferTier) DirectBufferSpec {
	switch NormalizeDirectBufferTier(string(tier)) {
	case DirectBufferSmall:
		return DirectBufferSpec{
			Tier:          DirectBufferSmall,
			Label:         "小档",
			CapacityBytes: DirectBufferSmallBytes,
			CapacityMB:    4,
			ChunkBytes:    DirectBufferBytes,
			MaxChunks:     DirectBufferSmallBytes / DirectBufferBytes,
			TempDiskBytes: 0,
		}
	case DirectBufferLarge:
		return DirectBufferSpec{
			Tier:          DirectBufferLarge,
			Label:         "大档",
			CapacityBytes: DirectBufferLargeBytes,
			CapacityMB:    48,
			ChunkBytes:    DirectBufferBytes,
			MaxChunks:     DirectBufferLargeBytes / DirectBufferBytes,
			TempDiskBytes: 0,
		}
	default:
		return DirectBufferSpec{
			Tier:          DirectBufferMedium,
			Label:         "中档",
			CapacityBytes: DirectBufferMediumBytes,
			CapacityMB:    16,
			ChunkBytes:    DirectBufferBytes,
			MaxChunks:     DirectBufferMediumBytes / DirectBufferBytes,
			TempDiskBytes: 0,
		}
	}
}

// DirectBufferBudget enforces a cross-concurrent hard RAM cap and per-stream fairness floor
// over pooled 256 KiB chunks. No memory is pre-allocated on reservation.
type DirectBufferBudget struct {
	mu                  sync.Mutex
	capChunks           int
	inUseChunks         int
	peakChunks          int
	reservedFloorChunks int
	waiters             int
	notifyCh            chan struct{}
}

func NewDirectBufferBudget(capBytes int64) *DirectBufferBudget {
	chunks := int(capBytes / DirectBufferBytes)
	if chunks < 1 {
		chunks = 1
	}
	return &DirectBufferBudget{
		capChunks: chunks,
		notifyCh:  make(chan struct{}),
	}
}

var GlobalDirectBufferBudget = NewDirectBufferBudget(GlobalDirectBufferHardCapBytes)

// broadcastLocked only allocates a new channel when at least one producer is actually blocked.
func (b *DirectBufferBudget) broadcastLocked() {
	if b.waiters == 0 {
		return
	}
	close(b.notifyCh)
	b.notifyCh = make(chan struct{})
}

func (b *DirectBufferBudget) ReserveFloor(n int) int {
	if n <= 0 {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	avail := b.capChunks - b.reservedFloorChunks
	if avail <= 0 {
		return 0
	}
	if n > avail {
		n = avail
	}
	b.reservedFloorChunks += n
	return n
}

func (b *DirectBufferBudget) ReleaseFloor(n int) {
	if n <= 0 {
		return
	}
	b.mu.Lock()
	b.reservedFloorChunks -= n
	if b.reservedFloorChunks < 0 {
		b.reservedFloorChunks = 0
	}
	b.broadcastLocked()
	b.mu.Unlock()
}

// AcquireChunk blocks until both the per-stream tier limit and global hard cap allow one more chunk.
// Streams at or above their floor leave room for other streams' reserved unused floor.
func (b *DirectBufferBudget) AcquireChunk(ctx context.Context, streamAllocated, streamFloor, streamMax int) (time.Duration, bool, error) {
	var waited time.Duration
	var waitStart time.Time
	for {
		if err := ctx.Err(); err != nil {
			if !waitStart.IsZero() {
				waited = time.Since(waitStart)
			}
			return waited, !waitStart.IsZero(), err
		}
		b.mu.Lock()
		canGlobal := b.inUseChunks < b.capChunks
		if canGlobal && streamAllocated >= streamFloor {
			otherFloor := b.reservedFloorChunks - streamFloor
			if otherFloor < 0 {
				otherFloor = 0
			}
			free := b.capChunks - b.inUseChunks
			if free <= otherFloor {
				canGlobal = false
			}
		}
		if streamAllocated < streamMax && canGlobal {
			b.inUseChunks++
			if b.inUseChunks > b.peakChunks {
				b.peakChunks = b.inUseChunks
			}
			b.mu.Unlock()
			if !waitStart.IsZero() {
				waited = time.Since(waitStart)
			}
			return waited, !waitStart.IsZero(), nil
		}
		ch := b.notifyCh
		b.waiters++
		b.mu.Unlock()

		if waitStart.IsZero() {
			waitStart = time.Now()
		}
		select {
		case <-ch:
			b.mu.Lock()
			b.waiters--
			b.mu.Unlock()
		case <-ctx.Done():
			b.mu.Lock()
			b.waiters--
			b.mu.Unlock()
			return time.Since(waitStart), true, ctx.Err()
		}
	}
}

func (b *DirectBufferBudget) ReleaseChunk() {
	b.mu.Lock()
	if b.inUseChunks > 0 {
		b.inUseChunks--
	}
	b.broadcastLocked()
	b.mu.Unlock()
}

func (b *DirectBufferBudget) InUseBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(b.inUseChunks) * DirectBufferBytes
}

func (b *DirectBufferBudget) PeakBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(b.peakChunks) * DirectBufferBytes
}

func (b *DirectBufferBudget) CapBytes() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return int64(b.capChunks) * DirectBufferBytes
}

func (b *DirectBufferBudget) ResetPeak() {
	b.mu.Lock()
	b.peakChunks = b.inUseChunks
	b.mu.Unlock()
}

type DirectBufferStats struct {
	Written            int64
	TTFB               time.Duration
	PeakBufferedBytes  int64
	BackpressureStalls int64
	BackpressureWait   time.Duration
	CopyErr            error
	ReadErr            error
}

type ringChunk struct {
	bufPtr *[]byte
	r      int
	w      int
}

// directStreamBuffer uses an inline circular ring of ringChunk values and 1-buffered
// notification channels so steady-state reads/writes incur zero heap allocations.
type directStreamBuffer struct {
	mu          sync.Mutex
	budget      *DirectBufferBudget
	floorChunks int
	maxChunks   int
	ring        []ringChunk
	headIdx     int
	tailIdx     int
	count       int
	peakAlloc   int
	prodDone    bool
	prodErr     error
	consClosed  bool
	dataReady   chan struct{} // buffered(1), zero-alloc signal
	spaceReady  chan struct{} // buffered(1), zero-alloc signal
	stalls      int64
	stallWait   time.Duration
}

func newDirectStreamBuffer(budget *DirectBufferBudget, spec DirectBufferSpec) *directStreamBuffer {
	floor := DirectMinReservedChunks
	if floor > spec.MaxChunks {
		floor = spec.MaxChunks
	}
	grantedFloor := budget.ReserveFloor(floor)
	return &directStreamBuffer{
		budget:      budget,
		floorChunks: grantedFloor,
		maxChunks:   spec.MaxChunks,
		ring:        make([]ringChunk, spec.MaxChunks),
		dataReady:   make(chan struct{}, 1),
		spaceReady:  make(chan struct{}, 1),
	}
}

func (s *directStreamBuffer) signalData() {
	select {
	case s.dataReady <- struct{}{}:
	default:
	}
}

func (s *directStreamBuffer) signalSpace() {
	select {
	case s.spaceReady <- struct{}{}:
	default:
	}
}

func (s *directStreamBuffer) runProducer(ctx context.Context, src io.Reader) {
	defer func() {
		s.mu.Lock()
		s.prodDone = true
		s.mu.Unlock()
		s.signalData()
	}()

	hasTail := false
	tailSlot := 0
	var tailBuf *[]byte
	tailW := 0

	for {
		if ctx.Err() != nil {
			s.mu.Lock()
			if s.prodErr == nil {
				s.prodErr = ctx.Err()
			}
			s.mu.Unlock()
			return
		}

		if !hasTail || tailW >= DirectBufferBytes {
			for {
				s.mu.Lock()
				if s.consClosed {
					s.mu.Unlock()
					return
				}
				alloc := s.count
				s.mu.Unlock()

				if alloc < s.maxChunks {
					waited, stalled, err := s.budget.AcquireChunk(ctx, alloc, s.floorChunks, s.maxChunks)
					if err != nil {
						s.mu.Lock()
						s.prodErr = err
						s.mu.Unlock()
						return
					}
					if stalled {
						s.mu.Lock()
						s.stalls++
						s.stallWait += waited
						s.mu.Unlock()
					}
					bufPtr := directBufferPool.Get().(*[]byte)
					s.mu.Lock()
					if s.consClosed {
						s.mu.Unlock()
						directBufferPool.Put(bufPtr)
						s.budget.ReleaseChunk()
						return
					}
					tailSlot = s.tailIdx
					s.ring[tailSlot] = ringChunk{bufPtr: bufPtr}
					s.tailIdx++
					if s.tailIdx == s.maxChunks {
						s.tailIdx = 0
					}
					s.count++
					if s.count > s.peakAlloc {
						s.peakAlloc = s.count
					}
					s.mu.Unlock()
					tailBuf = bufPtr
					tailW = 0
					hasTail = true
					break
				}

				waitStart := time.Now()
				select {
				case <-s.spaceReady:
					s.mu.Lock()
					s.stalls++
					s.stallWait += time.Since(waitStart)
					s.mu.Unlock()
				case <-ctx.Done():
					s.mu.Lock()
					s.stalls++
					s.stallWait += time.Since(waitStart)
					s.prodErr = ctx.Err()
					s.mu.Unlock()
					return
				}
			}
		}

		dst := (*tailBuf)[tailW:]
		n, rerr := src.Read(dst)

		if n > 0 {
			tailW += n

			s.mu.Lock()
			s.ring[tailSlot].w = tailW
			closed := s.consClosed
			s.mu.Unlock()

			s.signalData()
			if closed {
				return
			}
		}
		if rerr != nil {
			s.mu.Lock()
			if rerr != io.EOF {
				s.prodErr = rerr
			}
			s.mu.Unlock()
			s.signalData()
			return
		}
	}
}

func (s *directStreamBuffer) releaseAll() {
	s.mu.Lock()
	s.consClosed = true
	count := s.count
	head := s.headIdx
	maxC := s.maxChunks
	floor := s.floorChunks
	s.floorChunks = 0
	var toFree []*[]byte
	if count > 0 {
		toFree = make([]*[]byte, 0, count)
		for i := 0; i < count; i++ {
			idx := (head + i) % maxC
			if s.ring[idx].bufPtr != nil {
				toFree = append(toFree, s.ring[idx].bufPtr)
				s.ring[idx].bufPtr = nil
			}
		}
	}
	s.count = 0
	s.headIdx = 0
	s.tailIdx = 0
	s.mu.Unlock()

	s.signalSpace()
	s.signalData()

	for _, ptr := range toFree {
		directBufferPool.Put(ptr)
	}
	for i := 0; i < count; i++ {
		s.budget.ReleaseChunk()
	}
	s.budget.ReleaseFloor(floor)
}

// StreamViaDirectBuffer streams src -> w through a bounded, lazily allocated inline circular ring buffer
// adhering to tier capacity and GlobalDirectBufferBudget. The very first read is signaled and flushed
// immediately without waiting for the buffer (or even a single 256 KiB chunk) to fill.
func StreamViaDirectBuffer(
	ctx context.Context,
	w http.ResponseWriter,
	src io.Reader,
	srcCloser io.Closer,
	tier DirectBufferTier,
	firstChunkGate func(firstBytes []byte) error,
	onBytes func(int64),
) DirectBufferStats {
	startTime := time.Now()
	spec := SpecForDirectBufferTier(tier)
	ring := newDirectStreamBuffer(GlobalDirectBufferBudget, spec)

	prodCtx, prodCancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		ring.runProducer(prodCtx, src)
	}()

	closeProducer := func() {
		prodCancel()
		ring.mu.Lock()
		ring.consClosed = true
		ring.mu.Unlock()
		ring.signalSpace()
		if srcCloser != nil {
			_ = srcCloser.Close()
		}
		<-doneCh
		ring.releaseAll()
	}
	defer closeProducer()

	rc := http.NewResponseController(w)
	setDeadline := func() {
		if directWriteTimeout > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(directWriteTimeout))
		}
	}
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()

	flusher, canFlush := w.(http.Flusher)
	var written int64
	var copyErr error
	var ttfb time.Duration
	var lastFlush time.Time
	var lastDeadline time.Time
	gatePassed := firstChunkGate == nil
	flushedFirst := false

	for {
		ring.mu.Lock()
		var slice []byte
		var headSlot int
		if ring.count > 0 {
			h := &ring.ring[ring.headIdx]
			if h.r < h.w {
				headSlot = ring.headIdx
				slice = (*h.bufPtr)[h.r:h.w]
			}
		}
		prodDone := ring.prodDone
		prodErr := ring.prodErr
		ring.mu.Unlock()

		if len(slice) > 0 {
			if !gatePassed {
				if err := firstChunkGate(slice); err != nil {
					copyErr = err
					break
				}
				gatePassed = true
			}
			now := time.Now()
			if lastDeadline.IsZero() || now.Sub(lastDeadline) >= directDeadlineInterval {
				setDeadline()
				lastDeadline = now
			}
			wn, werr := w.Write(slice)
			if wn > 0 {
				if written == 0 {
					ttfb = time.Since(startTime)
				}
				written += int64(wn)
				if onBytes != nil {
					onBytes(written)
				}
				var freedPtr *[]byte
				ring.mu.Lock()
				h := &ring.ring[headSlot]
				h.r += wn
				if h.r >= h.w && (h.r >= DirectBufferBytes || ring.prodDone) {
					freedPtr = h.bufPtr
					h.bufPtr = nil
					h.r = 0
					h.w = 0
					ring.headIdx++
					if ring.headIdx == ring.maxChunks {
						ring.headIdx = 0
					}
					ring.count--
				}
				ring.mu.Unlock()
				if freedPtr != nil {
					directBufferPool.Put(freedPtr)
					ring.budget.ReleaseChunk()
					ring.signalSpace()
				}
			}
			if werr != nil {
				copyErr = werr
				break
			}
			if wn != len(slice) {
				copyErr = io.ErrShortWrite
				break
			}
			if canFlush && (!flushedFirst || now.Sub(lastFlush) >= directFlushInterval) {
				flusher.Flush()
				flushedFirst = true
				lastFlush = now
			}
			continue
		}

		if prodDone {
			if prodErr != nil && !errors.Is(prodErr, io.EOF) {
				copyErr = prodErr
			}
			break
		}
		select {
		case <-ring.dataReady:
		case <-ctx.Done():
			copyErr = ctx.Err()
			goto finish
		}
	}

finish:
	prodCancel()
	ring.mu.Lock()
	ring.consClosed = true
	ring.mu.Unlock()
	ring.signalSpace()
	if srcCloser != nil {
		_ = srcCloser.Close()
	}
	<-doneCh

	ring.mu.Lock()
	peak := int64(ring.peakAlloc) * DirectBufferBytes
	stalls := ring.stalls
	stallWait := ring.stallWait
	readErr := ring.prodErr
	ring.mu.Unlock()

	return DirectBufferStats{
		Written:            written,
		TTFB:               ttfb,
		PeakBufferedBytes:  peak,
		BackpressureStalls: stalls,
		BackpressureWait:   stallWait,
		CopyErr:            copyErr,
		ReadErr:            readErr,
	}
}
