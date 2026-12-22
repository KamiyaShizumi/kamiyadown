package task

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxConsecutive429Waves = 5
	originIdleResetAfter   = 5 * time.Minute
	waveCoalesceWindow     = 350 * time.Millisecond
)

var (
	default429BaseBackoff = time.Second
	throttleNow           = time.Now
	originThrottles       = newOriginThrottleRegistry()
)

func normalizeOriginKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

type originThrottleRegistry struct {
	mu       sync.Mutex
	limiters map[string]*originLimiter
}

func newOriginThrottleRegistry() *originThrottleRegistry {
	return &originThrottleRegistry{
		limiters: make(map[string]*originLimiter),
	}
}

func (r *originThrottleRegistry) Get(rawURL string) *originLimiter {
	key := normalizeOriginKey(rawURL)
	if key == "" {
		key = "default"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	lim, ok := r.limiters[key]
	if !ok {
		lim = &originLimiter{
			origin:   key,
			notifyCh: make(chan struct{}),
		}
		r.limiters[key] = lim
	}
	return lim
}

// resetOriginThrottlesForTest clears per-origin adaptive throttle state between isolated tests.
func resetOriginThrottlesForTest() {
	originThrottles.mu.Lock()
	originThrottles.limiters = make(map[string]*originLimiter)
	originThrottles.mu.Unlock()
}

type originLimiter struct {
	origin string

	mu               sync.Mutex
	notifyCh         chan struct{}
	active           int
	cap              int // 0 = no adaptive cap; >=1 once throttled by HTTP 429
	cooldownUntil    time.Time
	waveEpoch        uint64
	last429At        time.Time
	last429WaveAt    time.Time
	consecutiveWaves int
	reason           string
}

func (o *originLimiter) broadcastLocked() {
	close(o.notifyCh)
	o.notifyCh = make(chan struct{})
}

func (o *originLimiter) maybeResetIdleLocked(now time.Time) {
	if o.cap > 0 && !o.last429At.IsZero() && now.After(o.cooldownUntil) && now.Sub(o.last429At) >= originIdleResetAfter {
		o.cap = 0
		o.consecutiveWaves = 0
		o.reason = ""
		o.cooldownUntil = time.Time{}
	}
}

func (o *originLimiter) effectiveCapLocked(callerMax int) int {
	if callerMax < 1 {
		callerMax = 1
	}
	if o.cap > 0 && o.cap < callerMax {
		return o.cap
	}
	return callerMax
}

// Acquire waits out any active origin cooldown and respects the adaptive concurrency cap
// without holding any mutex or semaphore while sleeping.
func (o *originLimiter) Acquire(ctx context.Context, callerMax int, onWait func(until time.Time, effectiveCap int, reason string)) (uint64, func(), error) {
	if callerMax < 1 {
		callerMax = 1
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		now := throttleNow()
		o.mu.Lock()
		o.maybeResetIdleLocked(now)
		effCap := o.effectiveCapLocked(callerMax)
		if now.Before(o.cooldownUntil) {
			until := o.cooldownUntil
			remaining := until.Sub(now)
			reason := o.reason
			o.mu.Unlock()
			if onWait != nil {
				onWait(until, effCap, reason)
			}
			if remaining > maxWaitableRetryAfter {
				return 0, nil, fmt.Errorf("源站仍处于限流冷却期，还需等待 %d 秒（超出自动等待上限 %d 秒），请稍后重试", int(math.Ceil(remaining.Seconds())), int(maxWaitableRetryAfter.Seconds()))
			}
			timer := time.NewTimer(remaining)
			select {
			case <-ctx.Done():
				timer.Stop()
				return 0, nil, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if o.active < effCap {
			o.active++
			epoch := o.waveEpoch
			o.mu.Unlock()
			var once sync.Once
			release := func() {
				once.Do(func() {
					o.mu.Lock()
					if o.active > 0 {
						o.active--
					}
					o.broadcastLocked()
					o.mu.Unlock()
				})
			}
			return epoch, release, nil
		}
		ch := o.notifyCh
		o.mu.Unlock()
		select {
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		case <-ch:
		}
	}
}

// AllowDispatch performs the final cooldown/epoch/cap gate right before issuing an HTTP request
// (after acquiring task/global semaphore slots that may have queued).
func (o *originLimiter) AllowDispatch(reqEpoch uint64, callerMax int) bool {
	now := throttleNow()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.maybeResetIdleLocked(now)
	if now.Before(o.cooldownUntil) {
		return false
	}
	if reqEpoch != o.waveEpoch {
		return false
	}
	if o.cap > 0 && o.active > o.effectiveCapLocked(callerMax) {
		return false
	}
	return true
}

// Record429 records an HTTP 429 response BEFORE the caller releases its active permit so woken
// waiters immediately observe the committed cooldown and reduced concurrency cap.
// Simultaneous 429s from the same wave are coalesced into a single concurrency step-down.
// Explicit Retry-After values exceeding maxWaitableRetryAfter are recorded in full (never truncated)
// and then fail fast with an actionable error.
func (o *originLimiter) Record429(reqEpoch uint64, callerMax int, retryAfter time.Duration, hasValidRetryAfter bool) (coalesced bool, effectiveCap int, cooldownUntil time.Time, waveCount int, err error) {
	if callerMax < 1 {
		callerMax = 1
	}

	now := throttleNow()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.maybeResetIdleLocked(now)

	var waitDur time.Duration
	if hasValidRetryAfter {
		waitDur = retryAfter
		if waitDur < 100*time.Millisecond {
			waitDur = 100 * time.Millisecond
		}
	} else {
		shift := o.consecutiveWaves
		if shift < 0 {
			shift = 0
		} else if shift > 4 {
			shift = 4
		}
		waitDur = default429BaseBackoff << uint(shift)
		if waitDur > 16*time.Second {
			waitDur = 16 * time.Second
		}
	}
	candidateUntil := now.Add(waitDur)
	tooLong := hasValidRetryAfter && retryAfter > maxWaitableRetryAfter

	inCooldown := !o.cooldownUntil.IsZero() && now.Before(o.cooldownUntil)
	inRecentWave := o.waveEpoch > 0 && now.Sub(o.last429WaveAt) <= waveCoalesceWindow && o.active > 0
	if reqEpoch < o.waveEpoch || inCooldown || inRecentWave {
		coalesced = true
		if candidateUntil.After(o.cooldownUntil) {
			o.cooldownUntil = candidateUntil
		}
		o.last429At = now
		effCap := o.effectiveCapLocked(callerMax)
		if tooLong {
			o.reason = fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒，请稍后重试", int(math.Ceil(retryAfter.Seconds())))
		}
		o.broadcastLocked()
		if tooLong {
			return true, effCap, o.cooldownUntil, o.consecutiveWaves, fmt.Errorf("源站限流（HTTP 429），要求等待 %d 秒（超出自动等待上限 %d 秒），请稍后重试", int(math.Ceil(retryAfter.Seconds())), int(maxWaitableRetryAfter.Seconds()))
		}
		return true, effCap, o.cooldownUntil, o.consecutiveWaves, nil
	}

	// Distinct new 429 wave: step down concurrency once and extend cooldown.
	o.waveEpoch++
	o.consecutiveWaves++
	o.last429WaveAt = now
	o.last429At = now

	base := o.effectiveCapLocked(callerMax)
	nextCap := base / 2
	if nextCap < 1 {
		nextCap = 1
	}
	if callerMax == 1 {
		nextCap = 1
	}
	o.cap = nextCap
	if candidateUntil.After(o.cooldownUntil) {
		o.cooldownUntil = candidateUntil
	}
	if tooLong {
		o.reason = fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒，请稍后重试", int(math.Ceil(retryAfter.Seconds())))
	} else if hasValidRetryAfter {
		o.reason = fmt.Sprintf("源站限流（HTTP 429），已降并发至 %d 路", nextCap)
	} else {
		o.reason = fmt.Sprintf("源站限流（HTTP 429，保守退避），已降并发至 %d 路", nextCap)
	}
	o.broadcastLocked()

	if tooLong {
		return false, nextCap, o.cooldownUntil, o.consecutiveWaves, fmt.Errorf("源站限流（HTTP 429），要求等待 %d 秒（超出自动等待上限 %d 秒），请稍后重试", int(math.Ceil(retryAfter.Seconds())), int(maxWaitableRetryAfter.Seconds()))
	}
	if o.consecutiveWaves > maxConsecutive429Waves {
		return false, nextCap, o.cooldownUntil, o.consecutiveWaves, fmt.Errorf("源站持续限流（HTTP 429），已停止重试，请稍后再试")
	}
	return false, nextCap, o.cooldownUntil, o.consecutiveWaves, nil
}

// RecordSuccess clears the consecutive-wave counter after a post-cooldown request succeeds
// while preserving the converged adaptive concurrency cap.
func (o *originLimiter) RecordSuccess(reqEpoch uint64) {
	now := throttleNow()
	o.mu.Lock()
	if reqEpoch == o.waveEpoch && !o.last429WaveAt.IsZero() && now.After(o.cooldownUntil) {
		o.consecutiveWaves = 0
	}
	o.mu.Unlock()
}

// Status returns the current effective concurrency cap, human-readable reason, and active cooldown deadline.
func (o *originLimiter) Status(callerMax int) (effectiveCap int, reason string, cooldownUntil time.Time) {
	now := throttleNow()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.maybeResetIdleLocked(now)
	effCap := o.effectiveCapLocked(callerMax)
	if !o.cooldownUntil.IsZero() && now.Before(o.cooldownUntil) {
		cooldownUntil = o.cooldownUntil
	}
	return effCap, o.reason, cooldownUntil
}
