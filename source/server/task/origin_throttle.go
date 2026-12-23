package task

import (
	"context"
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"sync"
	"time"
)

const maxConsecutive429Waves = bilibili.MaxConsecutive429Waves

type originLimiter = bilibili.OriginLimiter

var (
	default429BaseBackoff = time.Second
	originThrottles       = bilibili.OriginThrottles
)

// resetOriginThrottlesForTest clears per-origin adaptive throttle state between isolated tests.
func resetOriginThrottlesForTest() {
	bilibili.OriginThrottles.ResetForTest()
}

// AcquireGlobalConnSlot acquires the optional per-task semaphore followed by GlobalMediaConnSem.
// The returned release function is safe to call multiple times.
func AcquireGlobalConnSlot(ctx context.Context, taskSem *util.Semaphore) (func(), error) {
	return acquireConnSlots(ctx, taskSem)
}

// AcquireOriginPermits acquires the shared per-origin permit and global/task connection slot
// in strict deadlock-free order (Origin -> Task -> Global) and re-checks AllowDispatch before returning.
func AcquireOriginPermits(ctx context.Context, rawURL string, callerMax int, taskSem *util.Semaphore, onWait func(until time.Time, effCap int, reason string)) (*bilibili.OriginLimiter, uint64, func(), error) {
	originLim := bilibili.OriginThrottles.Get(rawURL)
	for {
		reqEpoch, originRelease, oerr := originLim.Acquire(ctx, callerMax, onWait)
		if oerr != nil {
			return nil, 0, nil, oerr
		}
		slotRelease, aerr := acquireConnSlots(ctx, taskSem)
		if aerr != nil {
			originRelease()
			return nil, 0, nil, aerr
		}
		if !originLim.AllowDispatch(reqEpoch, callerMax) {
			slotRelease()
			originRelease()
			continue
		}
		var once sync.Once
		releaseAll := func() {
			once.Do(func() {
				slotRelease()
				originRelease()
			})
		}
		return originLim, reqEpoch, releaseAll, nil
	}
}
