package bilibili

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

func TestR73IParseRetryAfterMatrix(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		raw      string
		wantDur  time.Duration
		wantOK   bool
		wantOver bool
	}{
		{name: "empty", raw: "", wantDur: 0, wantOK: false, wantOver: false},
		{name: "spaces", raw: "   ", wantDur: 0, wantOK: false, wantOver: false},
		{name: "zero", raw: "0", wantDur: 0, wantOK: true, wantOver: false},
		{name: "leading_zeros_only", raw: "0000", wantDur: 0, wantOK: true, wantOver: false},
		{name: "one", raw: "1", wantDur: time.Second, wantOK: true, wantOver: false},
		{name: "sixty", raw: "60", wantDur: 60 * time.Second, wantOK: true, wantOver: false},
		{name: "sixty_one", raw: "61", wantDur: 61 * time.Second, wantOK: true, wantOver: false},
		{name: "leading_zeros_61", raw: "000000000000000000000000061", wantDur: 61 * time.Second, wantOK: true, wantOver: false},
		{name: "exact_max_representable", raw: "9223372036", wantDur: MaxRepresentableRetryAfter, wantOK: true, wantOver: false},
		{name: "max_plus_one", raw: "9223372037", wantDur: MaxRepresentableRetryAfter, wantOK: true, wantOver: true},
		{name: "mul_wrap_18446744074", raw: "18446744074", wantDur: MaxRepresentableRetryAfter, wantOK: true, wantOver: true},
		{name: "parseint_overflow_huge", raw: "999999999999999999999999999", wantDur: MaxRepresentableRetryAfter, wantOK: true, wantOver: true},
		{name: "http_date_future_120s", raw: now.Add(120 * time.Second).Format(httpTimeFormat()), wantDur: 120 * time.Second, wantOK: true, wantOver: false},
		{name: "http_date_future_72h", raw: now.Add(72 * time.Hour).Format(httpTimeFormat()), wantDur: 72 * time.Hour, wantOK: true, wantOver: false},
		{name: "http_date_past", raw: now.Add(-10 * time.Second).Format(httpTimeFormat()), wantDur: 0, wantOK: true, wantOver: false},
		{name: "http_date_now", raw: now.Format(httpTimeFormat()), wantDur: 0, wantOK: true, wantOver: false},
		{name: "http_date_far_future_overflow", raw: "Fri, 31 Dec 9999 23:59:59 GMT", wantDur: MaxRepresentableRetryAfter, wantOK: true, wantOver: true},
		{name: "malformed_negative_1", raw: "-1", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_negative_60", raw: "-60", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_plus_60", raw: "+60", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_suffix_s", raw: "60s", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_decimal", raw: "12.5", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_spaces", raw: "60 60", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_underscore", raw: "1_000", wantDur: 0, wantOK: false, wantOver: false},
		{name: "malformed_alpha", raw: "abc", wantDur: 0, wantOK: false, wantOver: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, ok, over := parseRetryAfter(tc.raw, now)
			if d != tc.wantDur || ok != tc.wantOK || over != tc.wantOver {
				t.Fatalf("parseRetryAfter(%q) = (%v, %v, %v), want (%v, %v, %v)",
					tc.raw, d, ok, over, tc.wantDur, tc.wantOK, tc.wantOver)
			}
		})
	}
}

func httpTimeFormat() string {
	return "Mon, 02 Jan 2006 15:04:05 GMT"
}

func TestR73ICeilDurationSecondsAndFormatRetryAt(t *testing.T) {
	if got := ceilDurationSeconds(0); got != 0 {
		t.Fatalf("ceil(0)=%d", got)
	}
	if got := ceilDurationSeconds(1); got != 1 {
		t.Fatalf("ceil(1ns)=%d", got)
	}
	if got := ceilDurationSeconds(time.Second); got != 1 {
		t.Fatalf("ceil(1s)=%d", got)
	}
	if got := ceilDurationSeconds(time.Second + 1); got != 2 {
		t.Fatalf("ceil(1s+1ns)=%d", got)
	}
	if got := ceilDurationSeconds(MaxRepresentableRetryAfter); got != MaxRepresentableRetryAfterSeconds {
		t.Fatalf("ceil(max)=%d want=%d", got, MaxRepresentableRetryAfterSeconds)
	}
	if got := ceilDurationSeconds(time.Duration(math.MaxInt64)); got != MaxRepresentableRetryAfterSeconds+1 {
		t.Fatalf("ceil(MaxInt64)=%d want=%d", got, MaxRepresentableRetryAfterSeconds+1)
	}

	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	sameDay := formatRetryAt(now, now.Add(61*time.Second))
	if len(sameDay) != len("15:04:05") {
		t.Fatalf("expected same-day HH:MM:SS format, got %q", sameDay)
	}
	multiDay := formatRetryAt(now, now.Add(72*time.Hour))
	if !strings.Contains(multiDay, "2026-12-29") {
		t.Fatalf("expected multi-day YYYY-MM-DD format, got %q", multiDay)
	}
	if ancient := formatRetryAt(now, time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)); ancient != "" {
		t.Fatalf("must not fabricate ancient date, got %q", ancient)
	}
}

func TestR73IOriginLimiterOverflowAndSimulatedClock(t *testing.T) {
	origNow := ThrottleNow
	defer func() { ThrottleNow = origNow }()

	simNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ThrottleNow = func() time.Time { return simNow }

	t.Run("overflow_429_persists_and_blocks_without_timer", func(t *testing.T) {
		lim := NewOriginThrottleRegistry().Get("http://origin-a.invalid")
		e1, rel1, err := lim.Acquire(context.Background(), 4, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, effCap, until, _, rerr := lim.Record429WithOverflow(e1, 4, MaxRepresentableRetryAfter, true, true)
		rel1()
		var rlErr *RateLimitError
		if !errors.As(rerr, &rlErr) || !rlErr.Overflow || !until.IsZero() || !rlErr.Until.IsZero() {
			t.Fatalf("expected overflow RateLimitError with zero Until, got cap=%d until=%v err=%v", effCap, until, rerr)
		}
		if !strings.Contains(rlErr.Message, "超出可表示范围") {
			t.Fatalf("expected explicit unrepresentable message, got %q", rlErr.Message)
		}
		if lim.AllowDispatch(e1, 4) {
			t.Fatal("AllowDispatch must remain false during overflow cooldown")
		}
		// Advance simulated clock by 10 minutes: overflow cooldown must NOT auto-reset.
		simNow = simNow.Add(10 * time.Minute)
		_, reason, stUntil := lim.Status(4)
		if !stUntil.IsZero() || !strings.Contains(reason, "超出可表示范围") {
			t.Fatalf("Status must return zero until with explicit overflow reason, got until=%v reason=%q", stUntil, reason)
		}
		_, _, aerr := lim.Acquire(context.Background(), 4, nil)
		if !errors.As(aerr, &rlErr) || !rlErr.Overflow {
			t.Fatalf("expected immediate overflow Acquire error, got %v", aerr)
		}
		// Subsequent shorter 429 must NOT clear overflow.
		_, _, until2, _, rerr2 := lim.Record429WithOverflow(e1, 4, 5*time.Second, true, false)
		if !errors.As(rerr2, &rlErr) || !rlErr.Overflow || !until2.IsZero() {
			t.Fatalf("shorter 429 cleared overflow state: until=%v err=%v", until2, rerr2)
		}
		// Pre-canceled context still returns context.Canceled.
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, _, cerr := lim.Acquire(cctx, 4, nil); !errors.Is(cerr, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", cerr)
		}
	})

	t.Run("overflow_503_blocks_without_timer", func(t *testing.T) {
		lim := NewOriginThrottleRegistry().Get("http://origin-b.invalid")
		_, until, err := lim.RecordCooldownWithOverflow(MaxRepresentableRetryAfter, true, true, 503)
		var rlErr *RateLimitError
		if !errors.As(err, &rlErr) || !rlErr.Overflow || !until.IsZero() {
			t.Fatalf("expected overflow 503 RateLimitError, got until=%v err=%v", until, err)
		}
		if lim.AllowDispatch(0, 2) {
			t.Fatal("AllowDispatch must be false after overflow 503")
		}
		if _, _, aerr := lim.Acquire(context.Background(), 2, nil); !errors.As(aerr, &rlErr) || !rlErr.Overflow {
			t.Fatalf("expected immediate overflow error after 503, got %v", aerr)
		}
	})

	t.Run("normal_long_gt_60s_preserves_exact_deadline", func(t *testing.T) {
		simNow = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		lim := NewOriginThrottleRegistry().Get("http://origin-c.invalid")
		e1, rel1, err := lim.Acquire(context.Background(), 2, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantUntil := simNow.Add(48 * time.Hour)
		_, _, until, _, rerr := lim.Record429WithOverflow(e1, 2, 48*time.Hour, true, false)
		rel1()
		var rlErr *RateLimitError
		if !errors.As(rerr, &rlErr) || rlErr.Overflow || !until.Equal(wantUntil) {
			t.Fatalf("expected exact 48h deadline %v, got until=%v err=%v", wantUntil, until, rerr)
		}
		if !strings.Contains(rlErr.Message, "172800") {
			t.Fatalf("expected exact 172800 seconds in message, got %q", rlErr.Message)
		}
		// Advance past 48h -> Acquire must succeed.
		simNow = wantUntil.Add(time.Second)
		_, rel2, err2 := lim.Acquire(context.Background(), 2, nil)
		if err2 != nil {
			t.Fatalf("expected Acquire to succeed after 48h elapsed, got %v", err2)
		}
		rel2()
	})
}
