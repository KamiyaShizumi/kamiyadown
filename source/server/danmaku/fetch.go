package danmaku

import (
	"context"
	"errors"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	dmWebViewURL = "https://api.bilibili.com/x/v2/dm/web/view"
	dmWebSegURL  = "https://api.bilibili.com/x/v2/dm/web/seg.so"
)

func fetchBytes(ctx context.Context, client *bilibili.BiliClient, rawURL string, params map[string]string) ([]byte, int, error) {
	c := *client
	c.Context = ctx
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		resp, err := c.SimpleGET(rawURL, params)
		if err != nil {
			var statusErr *bilibili.HTTPStatusError
			if errors.As(err, &statusErr) {
				if statusErr.Code == 304 {
					return nil, 304, nil
				}
				if statusErr.Code >= 400 && statusErr.Code < 500 && statusErr.Code != 429 {
					return nil, statusErr.Code, err
				}
			}
			lastErr = err
			select {
			case <-ctx.Done():
				return nil, 0, ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 250 * time.Millisecond):
			}
			continue
		}
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024))
		resp.Body.Close()
		if rerr != nil {
			lastErr = rerr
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
	if client == nil {
		return nil, FetchStats{}, errors.New("danmaku client is nil")
	}
	if cid <= 0 {
		return nil, FetchStats{}, errors.New("invalid cid for danmaku")
	}
	var stats FetchStats

	// 1. Fetch web/view metadata (gracefully fall back to duration calculation if unavailable).
	var meta ViewMeta
	viewParams := map[string]string{
		"type": "1",
		"oid":  strconv.Itoa(cid),
	}
	if aid := BVToAid(bvid); aid > 0 {
		viewParams["pid"] = strconv.FormatInt(aid, 10)
	}
	viewRaw, _, viewErr := fetchBytes(ctx, client, dmWebViewURL, viewParams)
	if viewErr == nil && len(viewRaw) > 0 {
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

	// 2. Fetch seg.so segments concurrently.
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

	var doneSegs atomic.Int32
	var totalItems atomic.Int32
	workers := 4
	if totalSegs < workers {
		workers = totalSegs
	}
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for seg := range jobs {
				raw, status, err := fetchBytes(ctx, client, dmWebSegURL, map[string]string{
					"type":          "1",
					"oid":           strconv.Itoa(cid),
					"segment_index": strconv.Itoa(seg),
				})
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
		target := strings.TrimSpace(rawURL)
		if strings.HasPrefix(target, "http://") {
			target = "https://" + strings.TrimPrefix(target, "http://")
		}
		raw, status, err := fetchBytes(ctx, client, target, nil)
		if err != nil && strings.HasPrefix(rawURL, "http://") {
			raw, status, err = fetchBytes(ctx, client, rawURL, nil)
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
			case 8:
				stats.SkippedCode++
			default:
				stats.NormalCount++
			}
		}
	}
	if len(all) == 0 && segErrors > 0 && firstErr != nil {
		return nil, stats, fmt.Errorf("弹幕分段拉取失败：%w", firstErr)
	}
	if segErrors > 0 && len(all) > 0 {
		stats.Warning = fmt.Sprintf("部分弹幕分段拉取失败（%d 个分段）", segErrors)
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Progress != all[j].Progress {
			return all[i].Progress < all[j].Progress
		}
		if all[i].CTime != all[j].CTime {
			return all[i].CTime < all[j].CTime
		}
		return all[i].ID < all[j].ID
	})
	stats.UniqueCount = len(all)
	return all, stats, nil
}
