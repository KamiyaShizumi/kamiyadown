// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type wireCountingBody struct {
	io.ReadCloser
	bytes *atomic.Int64
	done  func()
	once  atomic.Bool
}

func (b *wireCountingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.bytes.Add(int64(n))
	}
	return n, err
}

func (b *wireCountingBody) Close() error {
	err := b.ReadCloser.Close()
	if b.once.CompareAndSwap(false, true) && b.done != nil {
		b.done()
	}
	return err
}

type wireCountingTransport struct {
	base         http.RoundTripper
	totalReqs    atomic.Int64
	status200    atomic.Int64
	status206    atomic.Int64
	status429    atomic.Int64
	status5xx    atomic.Int64
	otherStatus  atomic.Int64
	wireBytes    atomic.Int64
	inFlight     atomic.Int64
	peakInFlight atomic.Int64
}

func (rt *wireCountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.totalReqs.Add(1)
	cur := rt.inFlight.Add(1)
	for {
		p := rt.peakInFlight.Load()
		if cur <= p || rt.peakInFlight.CompareAndSwap(p, cur) {
			break
		}
	}
	resp, err := rt.base.RoundTrip(req)
	if err != nil {
		rt.inFlight.Add(-1)
		return nil, err
	}
	switch {
	case resp.StatusCode == 200:
		rt.status200.Add(1)
	case resp.StatusCode == 206:
		rt.status206.Add(1)
	case resp.StatusCode == 429:
		rt.status429.Add(1)
	case resp.StatusCode >= 500:
		rt.status5xx.Add(1)
	default:
		rt.otherStatus.Add(1)
	}
	resp.Body = &wireCountingBody{
		ReadCloser: resp.Body,
		bytes:      &rt.wireBytes,
		done:       func() { rt.inFlight.Add(-1) },
	}
	return resp, nil
}

type liveCDNRun struct {
	Bvid          string  `json:"bvid"`
	Cid           int     `json:"cid"`
	QualityID     int     `json:"quality_id"`
	Codec         string  `json:"codec"`
	Tier          int     `json:"tier"`
	Status        string  `json:"status"`
	FileBytes     int64   `json:"file_bytes"`
	WireBytes     int64   `json:"wire_bytes"`
	Amplification float64 `json:"amplification"`
	ElapsedMs     float64 `json:"elapsed_ms"`
	ThroughputMiB float64 `json:"throughput_mib_s"`
	CPUMs         float64 `json:"cpu_ms"`
	PeakRSSMiB    float64 `json:"peak_rss_mib"`
	TotalReqs     int64   `json:"total_reqs"`
	PeakInFlight  int64   `json:"peak_in_flight"`
	Status200     int64   `json:"status_200"`
	Status206     int64   `json:"status_206"`
	Status429     int64   `json:"status_429"`
	Status5xx     int64   `json:"status_5xx"`
	OtherStatus   int64   `json:"other_status"`
	SHA256        string  `json:"sha256,omitempty"`
	VideoStreams  int     `json:"video_streams"`
	AudioStreams  int     `json:"audio_streams"`
	Resolution    string  `json:"resolution,omitempty"`
	DurationSec   float64 `json:"duration_sec,omitempty"`
	DeletedAfter  bool    `json:"deleted_after"`
	Err           string  `json:"err,omitempty"`
}

func sha256File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func probeMediaFile(ffprobe, path string) (vCount, aCount int, res string, dur float64) {
	if ffprobe == "" {
		return -1, -1, "", 0
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "stream=codec_type,width,height:format=duration", "-of", "json", path).Output()
	if err != nil {
		return -1, -1, "", 0
	}
	var parsed struct {
		Streams []struct {
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &parsed) != nil {
		return -1, -1, "", 0
	}
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			vCount++
			if res == "" && s.Width > 0 && s.Height > 0 {
				res = fmt.Sprintf("%dx%d", s.Width, s.Height)
			}
		case "audio":
			aCount++
		}
	}
	_, _ = fmt.Sscanf(parsed.Format.Duration, "%f", &dur)
	return vCount, aCount, res, dur
}

func fetchPublicVideoOnlyStream(bvid string, cid, qualityID int, codecPrefix string) ([]string, string, error) {
	apiClient := &bilibili.BiliClient{PublicOnly: true}
	pi, err := apiClient.GetPlayInfo(bvid, cid)
	if err != nil {
		return nil, "", fmt.Errorf("playurl failed: %w", err)
	}
	if pi.Dash == nil || len(pi.Dash.Video) == 0 {
		return nil, "", fmt.Errorf("no DASH video streams returned")
	}
	for _, v := range pi.Dash.Video {
		if int(v.ID) == qualityID && strings.HasPrefix(strings.ToLower(v.Codecs), strings.ToLower(codecPrefix)) {
			urls := append([]string{v.BaseURL}, v.BackupURL...)
			return urls, v.Codecs, nil
		}
	}
	return nil, "", fmt.Errorf("requested stream id=%d codecPrefix=%s not found", qualityID, codecPrefix)
}

func TestR73LiveBiliCDNLargeFiles(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("KAMIYADOWN_LIVE_CDN_OUT"))
	if outDir == "" {
		t.Skip("set KAMIYADOWN_LIVE_CDN_OUT to run opt-in live Bilibili CDN large-file test")
	}
	ffprobe := strings.TrimSpace(os.Getenv("KAMIYADOWN_FFPROBE_EXE"))
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}

	sources := []struct {
		bvid        string
		cid         int
		qualityID   int
		codecPrefix string
		title       string
	}{
		{"BV1hJ411Q7CC", 132529633, 16, "avc1", "云层月亮星空高清晚会背景视频素材 (dash_audios=0, ~44.15 MiB)"},
		{"BV1DE411Y71Y", 128842387, 32, "avc1", "动感灯条时尚演艺晚会灯光视频 (dash_audios=0, ~37.61 MiB)"},
	}

	tiers := []int{1, 4, 8, 16}
	const maxSingleBytes int64 = 96 * 1024 * 1024
	const maxTotalBytes int64 = 500 * 1024 * 1024
	var totalWireBytes int64
	var runs []liveCDNRun
	retainedFiles := 0

	for _, src := range sources {
		resetOriginThrottlesForTest()
		urls, matchedCodec, err := fetchPublicVideoOnlyStream(src.bvid, src.cid, src.qualityID, src.codecPrefix)
		if err != nil {
			runs = append(runs, liveCDNRun{
				Bvid: src.bvid, Cid: src.cid, QualityID: src.qualityID, Status: "METADATA_ERROR", Err: err.Error(),
			})
			continue
		}
		var baselineSHA string
		for ti, tier := range tiers {
			if totalWireBytes >= maxTotalBytes {
				runs = append(runs, liveCDNRun{
					Bvid: src.bvid, Cid: src.cid, QualityID: src.qualityID, Codec: matchedCodec, Tier: tier,
					Status: "SKIPPED_TRAFFIC_BUDGET",
				})
				continue
			}
			if ti > 0 {
				time.Sleep(3 * time.Second)
			}
			baseTransport := &http.Transport{
				Proxy:                 nil,
				DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				DisableCompression:    true,
				ForceAttemptHTTP2:     true,
				MaxIdleConns:          128,
				MaxIdleConnsPerHost:   32,
				MaxConnsPerHost:       48,
				ReadBufferSize:        256 * 1024,
				WriteBufferSize:       64 * 1024,
				IdleConnTimeout:       90 * time.Second,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 20 * time.Second,
			}
			rt := &wireCountingTransport{base: baseTransport}
			dlClient := &bilibili.BiliClient{
				PublicOnly: true,
				HTTPClient: &http.Client{Transport: rt},
			}
			tk := newTestTask(t)
			pm0 := readProcMetrics()
			start := time.Now()
			dlErr := DownloadMediaWithOptions(dlClient, urls, tk, "video", DownloadOptions{
				Threads:      tier,
				MaxFileBytes: maxSingleBytes,
			})
			elapsed := time.Since(start)
			pm1 := readProcMetrics()
			baseTransport.CloseIdleConnections()

			row := liveCDNRun{
				Bvid:         src.bvid,
				Cid:          src.cid,
				QualityID:    src.qualityID,
				Codec:        matchedCodec,
				Tier:         tier,
				WireBytes:    rt.wireBytes.Load(),
				ElapsedMs:    float64(elapsed.Microseconds()) / 1000.0,
				CPUMs:        pm1.CPUMs - pm0.CPUMs,
				PeakRSSMiB:   float64(pm1.PeakWorkingSetBytes) / (1024 * 1024),
				TotalReqs:    rt.totalReqs.Load(),
				PeakInFlight: rt.peakInFlight.Load(),
				Status200:    rt.status200.Load(),
				Status206:    rt.status206.Load(),
				Status429:    rt.status429.Load(),
				Status5xx:    rt.status5xx.Load(),
				OtherStatus:  rt.otherStatus.Load(),
			}
			if row.CPUMs < 0 {
				row.CPUMs = 0
			}
			totalWireBytes += row.WireBytes
			outFile := filepath.Join(tk.Folder, "1.video")
			if dlErr != nil {
				row.Status = "FAILED"
				row.Err = dlErr.Error()
				_ = os.Remove(outFile)
				row.DeletedAfter = true
				runs = append(runs, row)
				if rt.status429.Load() > 0 {
					t.Logf("stopping %s after HTTP 429 on tier %d", src.bvid, tier)
					break
				}
				continue
			}
			sum, sz, serr := sha256File(outFile)
			if serr != nil {
				row.Status = "HASH_ERROR"
				row.Err = serr.Error()
			} else {
				row.SHA256 = sum
				row.FileBytes = sz
				if elapsed > 0 {
					row.ThroughputMiB = (float64(sz) / (1024 * 1024)) / elapsed.Seconds()
				}
				if sz > 0 {
					row.Amplification = float64(row.WireBytes) / float64(sz)
				}
				vc, ac, res, dur := probeMediaFile(ffprobe, outFile)
				row.VideoStreams = vc
				row.AudioStreams = ac
				row.Resolution = res
				row.DurationSec = dur
				if baselineSHA == "" {
					baselineSHA = sum
				}
				if sum == baselineSHA && (ac == 0 || ac == -1) {
					row.Status = "PASS"
				} else {
					row.Status = "MISMATCH"
				}
			}
			if rmErr := os.Remove(outFile); rmErr == nil || os.IsNotExist(rmErr) {
				row.DeletedAfter = true
			} else {
				retainedFiles++
			}
			t.Logf("%s tier=%2d status=%s bytes=%d wire=%d amp=%.4f elapsed=%.0fms tp=%.2fMiB/s peak=%d reqs=%d 206=%d 429=%d A=%d",
				src.bvid, tier, row.Status, row.FileBytes, row.WireBytes, row.Amplification, row.ElapsedMs, row.ThroughputMiB, row.PeakInFlight, row.TotalReqs, row.Status206, row.Status429, row.AudioStreams)
			runs = append(runs, row)
		}
	}

	report := map[string]any{
		"total_wire_bytes":     totalWireBytes,
		"total_wire_mib":       float64(totalWireBytes) / (1024 * 1024),
		"budget_mib":           500,
		"retained_media_files": retainedFiles,
		"auth_used":            "none (PublicOnly=true, zero cookies)",
		"audio_fetched":        false,
		"runs":                 runs,
	}
	rawJSON, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "report.json"), rawJSON, 0644); err != nil {
		t.Fatal(err)
	}
	var md strings.Builder
	md.WriteString("# Real Bilibili CDN Large-File 1/4/8/16-Lane Verification (R73)\n\n")
	md.WriteString(fmt.Sprintf("- **Total Wire Traffic**: %.2f MiB / 500 MiB budget\n", float64(totalWireBytes)/(1024*1024)))
	md.WriteString(fmt.Sprintf("- **Auth**: None (`PublicOnly=true`, zero cookies, zero audio tracks fetched)\n"))
	md.WriteString(fmt.Sprintf("- **Retained Media Files**: `%d`\n\n", retainedFiles))
	md.WriteString("| BVID | CID | Codec | Tier | Status | File (MiB) | Wire (MiB) | Amp | Elapsed (ms) | TP (MiB/s) | Peak In-Flight | Reqs (200/206/429) | V/A | Res | SHA-256 (12) |\n")
	md.WriteString("|---|---:|---|---:|:---:|---:|---:|---:|---:|---:|---:|---:|:---:|---|---|\n")
	for _, r := range runs {
		s12 := r.SHA256
		if len(s12) > 12 {
			s12 = s12[:12]
		}
		md.WriteString(fmt.Sprintf("| %s | %d | %s | %d | %s | %.2f | %.2f | %.4f | %.0f | %.2f | %d | %d (%d/%d/%d) | %d/%d | %s | `%s` |\n",
			r.Bvid, r.Cid, r.Codec, r.Tier, r.Status, float64(r.FileBytes)/(1024*1024), float64(r.WireBytes)/(1024*1024), r.Amplification, r.ElapsedMs, r.ThroughputMiB, r.PeakInFlight, r.TotalReqs, r.Status200, r.Status206, r.Status429, r.VideoStreams, r.AudioStreams, r.Resolution, s12))
	}
	_ = os.WriteFile(filepath.Join(outDir, "REPORT.md"), []byte(md.String()), 0644)
}
