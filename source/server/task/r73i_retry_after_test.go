package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestR73IRetryAfterOverflowMustFailClosed(t *testing.T) {
	values := []struct {
		raw      string
		overflow bool
	}{
		{"61", false},
		{"9223372036", false},
		{"9223372037", true},
		{"18446744074", true},
		{"999999999999999999999999999", true},
	}

	for _, code := range []int{429, 503} {
		for _, vc := range values {
			t.Run(fmt.Sprintf("code%d_value%s", code, vc.raw), func(t *testing.T) {
				resetOriginThrottlesForTest()
				var primaryCalls, mirrorCalls, otherCalls atomic.Int64
				primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					primaryCalls.Add(1)
					w.Header().Set("Retry-After", vc.raw)
					w.WriteHeader(code)
				}))
				defer primary.Close()
				mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mirrorCalls.Add(1)
					w.Header().Set("Content-Length", "16")
					_, _ = w.Write([]byte("0123456789abcdef"))
				}))
				defer mirror.Close()
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					otherCalls.Add(1)
					w.Header().Set("Content-Length", "16")
					_, _ = w.Write([]byte("fedcba9876543210"))
				}))
				defer other.Close()

				tk := newTestTask(t)
				sentinel := []byte("preserve-user-file")
				sentPath := filepath.Join(tk.Folder, "keep.txt")
				if err := os.WriteFile(sentPath, sentinel, 0o600); err != nil {
					t.Fatal(err)
				}
				tk.ctx, tk.cancel = context.WithTimeout(context.Background(), 2500*time.Millisecond)
				defer tk.cancel()

				err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{primary.URL + "/bytes?token=FAKE_TOK", mirror.URL + "/bytes"}, tk, "video", DownloadOptions{Threads: 1, NoOverwrite: true})
				if err == nil {
					t.Fatal("error expected")
				}
				if primaryCalls.Load() != 1 {
					t.Fatalf("expected exactly 1 primary request, got %d", primaryCalls.Load())
				}
				if mirrorCalls.Load() != 0 {
					t.Fatalf("must not bypass to backup mirror, got %d mirror requests", mirrorCalls.Load())
				}
				if tk.ctx.Err() != nil {
					t.Fatalf("did not fail quickly; task timeout reached")
				}
				if strings.Contains(err.Error(), "FAKE_TOK") || strings.Contains(err.Error(), primary.URL) {
					t.Fatalf("error leaked raw URL or token: %v", err)
				}
				var rlErr *bilibili.RateLimitError
				if !errors.As(err, &rlErr) {
					t.Fatalf("expected *bilibili.RateLimitError, got %T: %v", err, err)
				}
				if vc.overflow {
					if !rlErr.Overflow || !rlErr.Until.IsZero() || !strings.Contains(rlErr.Message, "超出可表示范围") {
						t.Fatalf("expected overflow RateLimitError without fake Until, got %+v", rlErr)
					}
				} else if rlErr.Overflow {
					t.Fatalf("representable value %s must not be marked overflow: %+v", vc.raw, rlErr)
				}

				// Second independent task on the SAME origin must issue 0 new requests.
				tk2 := newTestTask(t)
				tk2.ctx, tk2.cancel = context.WithTimeout(context.Background(), time.Second)
				defer tk2.cancel()
				err2 := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{primary.URL + "/second"}, tk2, "video", DownloadOptions{Threads: 1, NoOverwrite: true})
				if err2 == nil || primaryCalls.Load() != 1 {
					t.Fatalf("second task on cooled origin issued extra request: calls=%d err=%v", primaryCalls.Load(), err2)
				}

				// Unrelated origin must continue working normally.
				tk3 := newTestTask(t)
				tk3.ctx, tk3.cancel = context.WithTimeout(context.Background(), 2*time.Second)
				defer tk3.cancel()
				if err3 := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{other.URL + "/ok"}, tk3, "video", DownloadOptions{Threads: 1, NoOverwrite: true}); err3 != nil {
					t.Fatalf("unrelated origin blocked: %v", err3)
				}
				if otherCalls.Load() != 1 {
					t.Fatalf("expected 1 unrelated origin request, got %d", otherCalls.Load())
				}

				gotSent, rerr := os.ReadFile(sentPath)
				if rerr != nil || !bytes.Equal(gotSent, sentinel) {
					t.Fatalf("sentinel file altered: err=%v got=%q", rerr, gotSent)
				}
			})
		}
	}
}

func TestR73IRetryAfterConcurrentRangeSubtitleDanmakuSharedCooldown(t *testing.T) {
	t.Run("concurrent_range_429_overflow_no_mirror_bypass", func(t *testing.T) {
		resetOriginThrottlesForTest()
		payload := deterministicPayload(2 * 1024 * 1024)
		var calls, mirrorCalls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			if n >= 2 {
				w.Header().Set("Retry-After", "18446744074")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r73i-range-v1"`)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-262143/%d", len(payload)))
			w.Header().Set("Content-Length", "262144")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[:262144])
		}))
		defer srv.Close()
		mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mirrorCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer mirror.Close()

		tk := newTestTask(t)
		tk.ctx, tk.cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer tk.cancel()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/r", mirror.URL + "/r"}, tk, "video", DownloadOptions{Threads: 4, NoOverwrite: true})
		var rlErr *bilibili.RateLimitError
		if !errors.As(err, &rlErr) || !rlErr.Overflow {
			t.Fatalf("expected overflow RateLimitError on concurrent range, got %v", err)
		}
		if mirrorCalls.Load() != 0 {
			t.Fatalf("mirror bypassed during concurrent range overflow: %d", mirrorCalls.Load())
		}
	})

	for _, code := range []int{429, 503} {
		t.Run(fmt.Sprintf("subtitle_%d_overflow_shares_cooldown", code), func(t *testing.T) {
			resetOriginThrottlesForTest()
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "999999999999999999999999999")
				w.WriteHeader(code)
			}))
			defer srv.Close()

			tk := newTestTask(t)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _, err := downloadSubtitleTrack(ctx, &bilibili.BiliClient{}, TrackSpec{
				Kind: "subtitle", URL: srv.URL + "/sub.srt", SubFormat: "srt",
			}, filepath.Join(tk.Folder, "sub"), tk, 1, nil)
			var rlErr *bilibili.RateLimitError
			if !errors.As(err, &rlErr) || !rlErr.Overflow || calls.Load() != 1 {
				t.Fatalf("subtitle %d overflow failed: calls=%d err=%v", code, calls.Load(), err)
			}
			// Subsequent media download on same origin must issue 0 requests.
			tk.ctx, tk.cancel = context.WithTimeout(context.Background(), time.Second)
			defer tk.cancel()
			err2 := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/media"}, tk, "video", DownloadOptions{Threads: 1, NoOverwrite: true})
			if !errors.As(err2, &rlErr) || !rlErr.Overflow || calls.Load() != 1 {
				t.Fatalf("media after subtitle %d overflow leaked request: calls=%d err=%v", code, calls.Load(), err2)
			}
		})

		t.Run(fmt.Sprintf("danmaku_%d_overflow_shares_cooldown", code), func(t *testing.T) {
			resetOriginThrottlesForTest()
			var calls atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "18446744074")
				w.WriteHeader(code)
			}))
			defer srv.Close()
			restore := danmaku.SetEndpointsForTest(srv.URL+"/dm/view", srv.URL+"/dm/seg.so")
			defer restore()

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_, _, err := danmaku.FetchAllWithOptions(ctx, &bilibili.BiliClient{}, "BV1TEST12345", 1001, 60, danmaku.FetchOptions{MaxWorkers: 2}, nil)
			var rlErr *bilibili.RateLimitError
			if !errors.As(err, &rlErr) || !rlErr.Overflow || calls.Load() != 1 {
				t.Fatalf("danmaku %d overflow failed: calls=%d err=%v", code, calls.Load(), err)
			}
			_, _, err2 := danmaku.FetchAllWithOptions(ctx, &bilibili.BiliClient{}, "BV1TEST12345", 1002, 60, danmaku.FetchOptions{MaxWorkers: 2}, nil)
			if !errors.As(err2, &rlErr) || !rlErr.Overflow || calls.Load() != 1 {
				t.Fatalf("second danmaku fetch leaked request: calls=%d err=%v", code, err2)
			}
		})
	}
}

func TestR73IRetryAfterMalformedFallsBackSafelyAndCancelWorks(t *testing.T) {
	for _, bad := range []string{"-5", "+60", "abc", "60s"} {
		t.Run("malformed_"+bad, func(t *testing.T) {
			resetOriginThrottlesForTest()
			var calls atomic.Int64
			payload := []byte("ok-after-malformed")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", bad)
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				_, _ = w.Write(payload)
			}))
			defer srv.Close()

			tk := newTestTask(t)
			tk.ctx, tk.cancel = context.WithTimeout(context.Background(), 3*time.Second)
			defer tk.cancel()
			if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/m"}, tk, "video", DownloadOptions{Threads: 1, NoOverwrite: true}); err != nil {
				t.Fatalf("malformed Retry-After %q must fall back safely, got %v", bad, err)
			}
			if calls.Load() != 2 {
				t.Fatalf("expected 2 requests for malformed %q, got %d", bad, calls.Load())
			}
		})
	}

	t.Run("cancel_during_short_cooldown", func(t *testing.T) {
		resetOriginThrottlesForTest()
		var calls atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		tk := newTestTask(t)
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		done := make(chan error, 1)
		start := time.Now()
		go func() {
			done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/c"}, tk, "video", DownloadOptions{Threads: 1, NoOverwrite: true})
		}()
		deadline := time.Now().Add(time.Second)
		for calls.Load() < 1 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(40 * time.Millisecond)
		tk.cancel()
		err := <-done
		elapsed := time.Since(start)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if elapsed > 800*time.Millisecond {
			t.Fatalf("cancel during cooldown took too long: %v", elapsed)
		}
	})
}
