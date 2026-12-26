package danmaku

import (
	"context"
	"errors"
	"io"
	"kamiyadown/bilibili"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	dmWebViewURL = "https://api.bilibili.com/x/v2/dm/web/view"
	dmWebSegURL  = "https://api.bilibili.com/x/v2/dm/web/seg.so"
)

// SetEndpointsForTest temporarily overrides the danmaku view and segment endpoints for isolated tests.
func SetEndpointsForTest(viewURL, segURL string) func() {
	prevView, prevSeg := dmWebViewURL, dmWebSegURL
	dmWebViewURL = viewURL
	dmWebSegURL = segURL
	return func() {
		dmWebViewURL = prevView
		dmWebSegURL = prevSeg
	}
}

// FetchOptions configures shared origin rate-limiting and concurrency for danmaku fetching.
type FetchOptions struct {
	MaxWorkers  int
	AcquireSlot func(ctx context.Context) (func(), error)
	OnThrottle  func(until time.Time, effectiveCap int, reason string)
}

func acquireDanmakuPermits(ctx context.Context, originLim *bilibili.OriginLimiter, callerMax int, opts FetchOptions) (uint64, func(), error) {
	for {
		reqEpoch, originRelease, oerr := originLim.Acquire(ctx, callerMax, opts.OnThrottle)
		if oerr != nil {
			return 0, nil, oerr
		}
		var slotRelease func()
		if opts.AcquireSlot != nil {
			var aerr error
			slotRelease, aerr = opts.AcquireSlot(ctx)
			if aerr != nil {
				originRelease()
				return 0, nil, aerr
			}
		} else {
			slotRelease = func() {}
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
		return reqEpoch, releaseAll, nil
	}
}

func fetchBytes(ctx context.Context, client *bilibili.BiliClient, rawURL string, params map[string]string, opts FetchOptions) ([]byte, int, error) {
	c := *client
	c.Context = ctx
	callerMax := opts.MaxWorkers
	if callerMax < 1 {
		callerMax = 1
	}
	originLim := bilibili.OriginThrottles.Get(rawURL)
	var lastErr error
	non429Attempts := 0
	rate429Attempts := 0
	const max429Attempts = bilibili.MaxConsecutive429Waves + 2

	for non429Attempts < 3 && rate429Attempts < max429Attempts {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		reqEpoch, release, perr := acquireDanmakuPermits(ctx, originLim, callerMax, opts)
		if perr != nil {
			return nil, 0, perr
		}
		resp, err := c.SimpleGET(rawURL, params)
		if err != nil {
			var statusErr *bilibili.HTTPStatusError
			if errors.As(err, &statusErr) && statusErr.Code == 429 {
				rate429Attempts++
				// Commit cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
				_, effCap, until, _, rerr := originLim.Record429WithOverflow(reqEpoch, callerMax, statusErr.RetryAfter, statusErr.RetryAfterValid, statusErr.RetryAfterOverflow)
				release()
				if opts.OnThrottle != nil {
					_, reason, _ := originLim.Status(callerMax)
					opts.OnThrottle(until, effCap, reason)
				}
				if rerr != nil {
					return nil, 429, rerr
				}
				lastErr = err
				continue
			}
			if errors.As(err, &statusErr) && statusErr.Code == 503 && (statusErr.RetryAfter > 0 || statusErr.RetryAfterOverflow) {
				_, until, cerr := originLim.RecordCooldownWithOverflow(statusErr.RetryAfter, statusErr.RetryAfterValid, statusErr.RetryAfterOverflow, statusErr.Code)
				release()
				if opts.OnThrottle != nil {
					effCap, reason, _ := originLim.Status(callerMax)
					opts.OnThrottle(until, effCap, reason)
				}
				if cerr != nil {
					return nil, 503, cerr
				}
				lastErr = err
				non429Attempts++
				if non429Attempts >= 3 {
					break
				}
				continue
			}
			release()
			if errors.As(err, &statusErr) {
				if statusErr.Code == 304 {
					return nil, 304, nil
				}
				if statusErr.Code >= 400 && statusErr.Code < 500 {
					return nil, statusErr.Code, err
				}
			}
			lastErr = err
			non429Attempts++
			if non429Attempts >= 3 {
				break
			}
			timer := time.NewTimer(time.Duration(non429Attempts) * 250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, 0, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		originLim.RecordSuccess(reqEpoch)
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
		resp.Body.Close()
		release()
		if rerr != nil {
			lastErr = rerr
			non429Attempts++
			continue
		}
		return body, resp.StatusCode, nil
	}
	return nil, 0, lastErr
}

// BVToAid decodes a Bilibili BV1... video ID into its numeric av ID, or returns 0 if invalid.
func BVToAid(bvid string) int64 {
	s := strings.TrimSpace(bvid)
	if len(s) != 12 || (!strings.HasPrefix(s, "BV1") && !strings.HasPrefix(s, "bv1")) {
		return 0
	}
	const alphabet = "FcwAPNKTMug3GV5Lj7EJnHpWsx4tb8haYeviqBz6rkCy12mUSDQX9RdoZf"
	const xorCode int64 = 23442827791579
	const maskCode int64 = 2251799813685247
	const base int64 = 58
	arr := []byte(s)
	arr[3], arr[9] = arr[9], arr[3]
	arr[4], arr[7] = arr[7], arr[4]
	var tmp int64
	for _, ch := range arr[3:] {
		idx := strings.IndexByte(alphabet, ch)
		if idx < 0 {
			return 0
		}
		tmp = tmp*base + int64(idx)
	}
	return (tmp & maskCode) ^ xorCode
}

// FetchAll fetches all danmaku segments and specialDms packages for a video cid.
func FetchAll(
	ctx context.Context,
	client *bilibili.BiliClient,
	bvid string,
	cid int,
	durationSec int,
	onProgress func(doneSegs, totalSegs, count int),
) ([]Elem, FetchStats, error) {
	return FetchAllWithOptions(ctx, client, bvid, cid, durationSec, FetchOptions{MaxWorkers: 4}, onProgress)
}

// FetchAllWithOptions fetches all danmaku segments while sharing the process-wide origin throttle coordinator.
func FetchAllWithOptions(
	ctx context.Context,
	client *bilibili.BiliClient,
	bvid string,
	cid int,
	durationSec int,
	opts FetchOptions,
	onProgress func(doneSegs, totalSegs, count int),
) ([]Elem, FetchStats, error) {
	if client == nil {
		return nil, FetchStats{}, errors.New("danmaku client is nil")
	}
	if cid <= 0 {
		return nil, FetchStats{}, errors.New("invalid cid for danmaku")
	}
	workers := opts.MaxWorkers
	if workers <= 0 {
		workers = 4
	} else if workers > 4 {
		workers = 4
	}
	opts.MaxWorkers = workers

	var stats FetchStats

	// 1. Fetch web/view metadata (gracefully fall back to duration calculation on non-fatal errors,
	//    but immediately propagate cancelation and fatal rate-limit errors).
	var meta ViewMeta
	viewParams := map[string]string{
		"type": "1",
		"oid":  strconv.Itoa(cid),
	}
	if aid := BVToAid(bvid); aid > 0 {
		viewParams["pid"] = strconv.FormatInt(aid, 10)
	}
	viewRaw, _, viewErr := fetchBytes(ctx, client, dmWebViewURL, viewParams, opts)
	if viewErr != nil {
		var rlErr *bilibili.RateLimitError
		if errors.Is(viewErr, context.Canceled) || errors.Is(viewErr, context.DeadlineExceeded) || errors.As(viewErr, &rlErr) {
			return nil, stats, viewErr
		}
	} else if len(viewRaw) > 0 {
		if decoded, err := DecodeWebViewReply(viewRaw); err == nil {
			meta = decoded
		}
	}
	if meta.State == 1 {
		stats.Closed = true
		stats.Warning = "该视频已关闭弹幕"
		return nil, stats, nil
	}

	pageSizeSec := int(meta.PageSizeMs / 1000)
	if pageSizeSec <= 0 {
		pageSizeSec = 360
	}
	totalSegs := int(meta.TotalSegs)
	if durationSec > 0 {
		durSegs := (durationSec + 5 + pageSizeSec - 1) / pageSizeSec
		if durSegs < 1 {
			durSegs = 1
		}
		if totalSegs <= 0 || totalSegs > durSegs {
			totalSegs = durSegs
		}
	} else if totalSegs <= 0 {
		totalSegs = 1
	}
	if totalSegs > 200 {
		totalSegs = 200
	}
	stats.TotalSegs = totalSegs
	stats.SpecialURLs = len(meta.SpecialDMs)
	if onProgress != nil {
		onProgress(0, totalSegs, 0)
	}

	// 2. Fetch seg.so segments concurrently (strictly bounded by opts.MaxWorkers and origin throttle).
	type segResult struct {
		elems []Elem
		err   error
	}
	results := make([]segResult, totalSegs+len(meta.SpecialDMs))
	jobs := make(chan int, totalSegs)
	for seg := 1; seg <= totalSegs; seg++ {
		jobs <- seg
	}
	close(jobs)

	segCtx, segCancel := context.WithCancel(ctx)
	defer segCancel()

	var doneSegs atomic.Int32
	var totalItems atomic.Int32
	if totalSegs < workers {
		workers = totalSegs
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seg := range jobs {
				if segCtx.Err() != nil {
					results[seg-1] = segResult{err: segCtx.Err()}
					continue
				}
				raw, status, err := fetchBytes(segCtx, client, dmWebSegURL, map[string]string{
					"type":          "1",
					"oid":           strconv.Itoa(cid),
					"segment_index": strconv.Itoa(seg),
				}, opts)
				var rlErr *bilibili.RateLimitError
				if errors.As(err, &rlErr) {
					results[seg-1] = segResult{err: err}
					segCancel()
					continue
				}
				var elems []Elem
				if err == nil && status != 304 && len(raw) > 0 {
					var state int32
					elems, state, err = DecodeSegReply(raw)
					if state == 1 {
						elems = nil
					}
				}
				results[seg-1] = segResult{elems: elems, err: err}
				d := int(doneSegs.Add(1))
				c := int(totalItems.Add(int32(len(elems))))
				if onProgress != nil {
					onProgress(d, totalSegs, c)
				}
			}
		}()
	}
	wg.Wait()

	// 3. Fetch specialDms .bin packages (Mode 9 BAS / special danmaku).
	for idx, rawURL := range meta.SpecialDMs {
		if ctx.Err() != nil {
			results[totalSegs+idx] = segResult{err: ctx.Err()}
			continue
		}
		target := strings.TrimSpace(rawURL)
		if strings.HasPrefix(target, "http://") {
			target = "https://" + strings.TrimPrefix(target, "http://")
		}
		raw, status, err := fetchBytes(ctx, client, target, nil, opts)
		var rlErr *bilibili.RateLimitError
		if err != nil && status != 429 && !errors.As(err, &rlErr) && strings.HasPrefix(rawURL, "http://") {
			raw, status, err = fetchBytes(ctx, client, rawURL, nil, opts)
		}
		var elems []Elem
		if err == nil && status != 304 && len(raw) > 0 {
			elems, _, err = DecodeSegReply(raw)
		}
		results[totalSegs+idx] = segResult{elems: elems, err: err}
	}

	// 4. Merge, deduplicate by ID, and tally statistics.
	totalRaw := 0
	for _, r := range results {
		if r.err == nil {
			totalRaw += len(r.elems)
		}
	}
	seenCap := totalRaw
	if seenCap < 64 {
		seenCap = 64
	}
	seen := make(map[int64]struct{}, seenCap)
	all := make([]Elem, 0, totalRaw)
	var segErrors int
	var firstErr error
	for i, r := range results {
		if r.err != nil {
			segErrors++
			if firstErr == nil {
				firstErr = r.err
			}
			continue
		}
		if i < totalSegs {
			stats.DoneSegs++
		}
		stats.RawCount += len(r.elems)
		for _, e := range r.elems {
			if e.ID != 0 {
				if _, exists := seen[e.ID]; exists {
					continue
				}
				seen[e.ID] = struct{}{}
			}
			all = append(all, e)
			switch e.Mode {
			case 7:
				stats.Mode7Count++
			case 9:
				stats.Mode9Count++
			default:
				stats.NormalCount++
			}
		}
	}
	if len(all) == 0 && firstErr != nil {
		return nil, stats, firstErr
	}
	if segErrors > 0 && firstErr != nil {
		stats.Warning = firstErr.Error()
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Progress != all[j].Progress {
			return all[i].Progress < all[j].Progress
		}
		return all[i].ID < all[j].ID
	})
	stats.UniqueCount = len(all)
	return all, stats, nil
}
