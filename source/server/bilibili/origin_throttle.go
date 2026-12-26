package bilibili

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
	// MaxConsecutive429Waves bounds distinct consecutive HTTP 429 waves before aborting.
	MaxConsecutive429Waves = 5
	originIdleResetAfter   = 5 * time.Minute
	waveCoalesceWindow     = 350 * time.Millisecond
)

var (
	// MaxWaitableRetryAfter caps automatic in-process sleeping for an explicit Retry-After.
	// Longer waits are still recorded in full on the origin so callers fail fast without truncating.
	MaxWaitableRetryAfter = 60 * time.Second
	// Default429BaseBackoff is the starting conservative backoff when Retry-After is missing or invalid.
	Default429BaseBackoff = time.Second
	// ThrottleNow is overridable in tests.
	ThrottleNow = time.Now
	// OriginThrottles is the single process-wide per-origin coordinator shared by media, subtitle, danmaku, and LAN direct paths.
	OriginThrottles = NewOriginThrottleRegistry()
)

// RateLimitError carries structured rate-limit metadata without leaking sensitive URLs or tokens.
type RateLimitError struct {
	RetryAfter time.Duration
	Until      time.Time
	Reason     string
	Message    string
}

func (e *RateLimitError) Error() string {
	return e.Message
}

func normalizeOriginKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// OriginThrottleRegistry stores one OriginLimiter per normalized scheme://host[:port].
type OriginThrottleRegistry struct {
	mu       sync.Mutex
	limiters map[string]*OriginLimiter
}

func NewOriginThrottleRegistry() *OriginThrottleRegistry {
	return &OriginThrottleRegistry{
		limiters: make(map[string]*OriginLimiter),
	}
}

func (r *OriginThrottleRegistry) Get(rawURL string) *OriginLimiter {
	key := normalizeOriginKey(rawURL)
	if key == "" {
		key = "default"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	lim, ok := r.limiters[key]
	if !ok {
		lim = &OriginLimiter{
			origin:   key,
			notifyCh: make(chan struct{}),
		}
		r.limiters[key] = lim
	}
	return lim
}

// ResetForTest clears all per-origin adaptive throttle state between isolated tests.
func (r *OriginThrottleRegistry) ResetForTest() {
	r.mu.Lock()
	r.limiters = make(map[string]*OriginLimiter)
	r.mu.Unlock()
}

// OriginLimiter coordinates cooldown windows and adaptive concurrency per origin.
type OriginLimiter struct {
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

func (o *OriginLimiter) broadcastLocked() {
	close(o.notifyCh)
	o.notifyCh = make(chan struct{})
}

func (o *OriginLimiter) maybeResetIdleLocked(now time.Time) {
	if o.cap > 0 && !o.last429At.IsZero() && now.After(o.cooldownUntil) && now.Sub(o.last429At) >= originIdleResetAfter {
		o.cap = 0
		o.consecutiveWaves = 0
		o.reason = ""
		o.cooldownUntil = time.Time{}
	}
}

func (o *OriginLimiter) effectiveCapLocked(callerMax int) int {
	if callerMax < 1 {
		callerMax = 1
	}
	if o.cap > 0 && o.cap < callerMax {
		return o.cap
	}
	return callerMax
}

// ActiveCountForTest returns the current active permit count on this origin.
func (o *OriginLimiter) ActiveCountForTest() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.active
}

// Acquire waits out any active origin cooldown and respects the adaptive concurrency cap
// without holding any mutex or semaphore while sleeping.
func (o *OriginLimiter) Acquire(ctx context.Context, callerMax int, onWait func(until time.Time, effectiveCap int, reason string)) (uint64, func(), error) {
	if callerMax < 1 {
		callerMax = 1
	}
	for {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		now := ThrottleNow()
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
			if remaining > MaxWaitableRetryAfter {
				secs := int(math.Ceil(remaining.Seconds()))
				msg := fmt.Sprintf("源站仍处于限流冷却期，还需等待 %d 秒，请于 %s 后重试", secs, until.Local().Format("15:04:05"))
				return 0, nil, &RateLimitError{
					RetryAfter: remaining,
					Until:      until,
					Reason:     reason,
					Message:    msg,
				}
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
func (o *OriginLimiter) AllowDispatch(reqEpoch uint64, callerMax int) bool {
	now := ThrottleNow()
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
// Explicit Retry-After values exceeding MaxWaitableRetryAfter are recorded in full (never truncated)
// and then fail fast with an actionable *RateLimitError including the retry-at wall-clock time.
func (o *OriginLimiter) Record429(reqEpoch uint64, callerMax int, retryAfter time.Duration, hasValidRetryAfter bool) (coalesced bool, effectiveCap int, cooldownUntil time.Time, waveCount int, err error) {
	if callerMax < 1 {
		callerMax = 1
	}

	now := ThrottleNow()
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
		waitDur = Default429BaseBackoff << uint(shift)
		if waitDur > 16*time.Second {
			waitDur = 16 * time.Second
		}
	}
	candidateUntil := now.Add(waitDur)
	tooLong := hasValidRetryAfter && retryAfter > MaxWaitableRetryAfter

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
			secs := int(math.Ceil(retryAfter.Seconds()))
			o.reason = fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒，请于 %s 后重试", secs, o.cooldownUntil.Local().Format("15:04:05"))
		}
		o.broadcastLocked()
		if tooLong {
			secs := int(math.Ceil(retryAfter.Seconds()))
			msg := fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒（超出自动等待上限 %d 秒），请于 %s 后重试", secs, int(MaxWaitableRetryAfter.Seconds()), o.cooldownUntil.Local().Format("15:04:05"))
			return true, effCap, o.cooldownUntil, o.consecutiveWaves, &RateLimitError{
				RetryAfter: retryAfter,
				Until:      o.cooldownUntil,
				Reason:     o.reason,
				Message:    msg,
			}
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
		secs := int(math.Ceil(retryAfter.Seconds()))
		o.reason = fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒，请于 %s 后重试", secs, o.cooldownUntil.Local().Format("15:04:05"))
	} else if hasValidRetryAfter {
		o.reason = fmt.Sprintf("源站限流（HTTP 429），已降并发至 %d 路", nextCap)
	} else {
		o.reason = fmt.Sprintf("源站限流（HTTP 429，保守退避），已降并发至 %d 路", nextCap)
	}
	o.broadcastLocked()

	if tooLong {
		secs := int(math.Ceil(retryAfter.Seconds()))
		msg := fmt.Sprintf("源站限流（HTTP 429），要求等待 %d 秒（超出自动等待上限 %d 秒），请于 %s 后重试", secs, int(MaxWaitableRetryAfter.Seconds()), o.cooldownUntil.Local().Format("15:04:05"))
		return false, nextCap, o.cooldownUntil, o.consecutiveWaves, &RateLimitError{
			RetryAfter: retryAfter,
			Until:      o.cooldownUntil,
			Reason:     o.reason,
			Message:    msg,
		}
	}
	if o.consecutiveWaves > MaxConsecutive429Waves {
		return false, nextCap, o.cooldownUntil, o.consecutiveWaves, &RateLimitError{
			RetryAfter: waitDur,
			Until:      o.cooldownUntil,
			Reason:     o.reason,
			Message:    fmt.Sprintf("源站持续限流（HTTP 429），已停止重试，请于 %s 后再试", o.cooldownUntil.Local().Format("15:04:05")),
		}
	}
	return false, nextCap, o.cooldownUntil, o.consecutiveWaves, nil
}

// RecordCooldown records a non-429 Retry-After cooldown (e.g. HTTP 503) on this origin
// monotonically so sibling tasks/tracks wait together without altering 429 adaptive caps.
// Explicit Retry-After values exceeding MaxWaitableRetryAfter are recorded in full and fail fast.
func (o *OriginLimiter) RecordCooldown(waitDur time.Duration, hasValidRetryAfter bool, statusCode int) (effectiveCap int, cooldownUntil time.Time, err error) {
	if waitDur <= 0 {
		o.mu.Lock()
		defer o.mu.Unlock()
		return o.cap, o.cooldownUntil, nil
	}
	now := ThrottleNow()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.maybeResetIdleLocked(now)

	candidateUntil := now.Add(waitDur)
	if candidateUntil.After(o.cooldownUntil) {
		o.cooldownUntil = candidateUntil
	}
	tooLong := hasValidRetryAfter && waitDur > MaxWaitableRetryAfter
	if tooLong {
		secs := int(math.Ceil(waitDur.Seconds()))
		o.reason = fmt.Sprintf("源站临时限流（HTTP %d），要求等待 %d 秒，请于 %s 后重试", statusCode, secs, o.cooldownUntil.Local().Format("15:04:05"))
	} else if o.reason == "" {
		o.reason = fmt.Sprintf("源站临时繁忙（HTTP %d），冷却等待中", statusCode)
	}
	o.broadcastLocked()
	if tooLong {
		secs := int(math.Ceil(waitDur.Seconds()))
		msg := fmt.Sprintf("源站临时限流（HTTP %d），要求等待 %d 秒（超出自动等待上限 %d 秒），请于 %s 后重试", statusCode, secs, int(MaxWaitableRetryAfter.Seconds()), o.cooldownUntil.Local().Format("15:04:05"))
		return o.cap, o.cooldownUntil, &RateLimitError{
			RetryAfter: waitDur,
			Until:      o.cooldownUntil,
			Reason:     o.reason,
			Message:    msg,
		}
	}
	return o.cap, o.cooldownUntil, nil
}

// RecordSuccess clears the consecutive-wave counter after a post-cooldown request succeeds
// while preserving the converged adaptive concurrency cap.
func (o *OriginLimiter) RecordSuccess(reqEpoch uint64) {
	now := ThrottleNow()
	o.mu.Lock()
	if reqEpoch == o.waveEpoch && !o.last429WaveAt.IsZero() && now.After(o.cooldownUntil) {
		o.consecutiveWaves = 0
	}
	o.mu.Unlock()
}

// Status returns the current effective concurrency cap, human-readable reason, and active cooldown deadline.
func (o *OriginLimiter) Status(callerMax int) (effectiveCap int, reason string, cooldownUntil time.Time) {
	now := ThrottleNow()
	o.mu.Lock()
	defer o.mu.Unlock()
	o.maybeResetIdleLocked(now)
	effCap := o.effectiveCapLocked(callerMax)
	if !o.cooldownUntil.IsZero() && now.Before(o.cooldownUntil) {
		cooldownUntil = o.cooldownUntil
	}
	return effCap, o.reason, cooldownUntil
}
