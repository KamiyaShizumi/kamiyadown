package task

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/service"
	"kamiyadown/util"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// TrackSpec describes one independent selectable track for MKV-only multi-track muxing.
type TrackSpec struct {
	Key        string   `json:"key"`
	Kind       string   `json:"kind"` // video | audio | subtitle
	URL        string   `json:"url"`
	BackupURLs []string `json:"backupUrls,omitempty"`
	Format     int      `json:"format,omitempty"`
	Codec      string   `json:"codec,omitempty"`
	Label      string   `json:"label,omitempty"`
	Language   string   `json:"language,omitempty"`
	Title      string   `json:"title,omitempty"`
	Width      int      `json:"width,omitempty"`
	Height     int      `json:"height,omitempty"`
	Bandwidth  int      `json:"bandwidth,omitempty"`
	Default    bool     `json:"default,omitempty"`
	SubFormat  string   `json:"subFormat,omitempty"` // srt | vtt | ass | bcc
}

// MultiTrackSpec lists the user-selected tracks to mux into a single MKV container.
type MultiTrackSpec struct {
	Tracks []TrackSpec `json:"tracks"`
}

type downloadedTrack struct {
	spec TrackSpec
	path string
}

const maxSubtitleBytes = 4 * 1024 * 1024

func normalizeMKVLang(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "zh" || strings.HasPrefix(s, "zh-") || s == "chi" || s == "zho" || strings.HasPrefix(s, "ai-zh"):
		return "chi"
	case s == "en" || strings.HasPrefix(s, "en-") || s == "eng" || strings.HasPrefix(s, "ai-en"):
		return "eng"
	case s == "ja" || strings.HasPrefix(s, "ja-") || s == "jp" || s == "jpn" || strings.HasPrefix(s, "ai-ja"):
		return "jpn"
	case s == "ko" || strings.HasPrefix(s, "ko-") || s == "kor" || strings.HasPrefix(s, "ai-ko"):
		return "kor"
	case s == "fr" || strings.HasPrefix(s, "fr-") || s == "fra" || s == "fre":
		return "fra"
	case s == "de" || strings.HasPrefix(s, "de-") || s == "deu" || s == "ger":
		return "deu"
	case s == "es" || strings.HasPrefix(s, "es-") || s == "spa":
		return "spa"
	case s == "ru" || strings.HasPrefix(s, "ru-") || s == "rus":
		return "rus"
	case len(s) == 3 && s[0] >= 'a' && s[0] <= 'z' && s[1] >= 'a' && s[1] <= 'z' && s[2] >= 'a' && s[2] <= 'z':
		return s
	default:
		return "und"
	}
}

func formatSRTTime(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	ms := int64(seconds*1000 + 0.5)
	h := ms / 3600000
	ms %= 3600000
	m := ms / 60000
	ms %= 60000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

func convertBCCToSRT(raw []byte) ([]byte, error) {
	var bcc struct {
		Body []struct {
			From    float64 `json:"from"`
			To      float64 `json:"to"`
			Content string  `json:"content"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &bcc); err != nil {
		return nil, err
	}
	if len(bcc.Body) == 0 {
		return nil, errors.New("字幕内容为空")
	}
	var sb strings.Builder
	idx := 0
	for _, cue := range bcc.Body {
		text := strings.TrimSpace(cue.Content)
		if text == "" {
			continue
		}
		idx++
		fmt.Fprintf(&sb, "%d\n%s --> %s\n%s\n\n", idx, formatSRTTime(cue.From), formatSRTTime(cue.To), text)
	}
	if idx == 0 {
		return nil, errors.New("字幕无有效条目")
	}
	return []byte(sb.String()), nil
}

func downloadSubtitleTrack(ctx context.Context, client *bilibili.BiliClient, tr TrackSpec, basePath string, t *Task, threads int, taskSem *util.Semaphore) (string, string, error) {
	if threads < 1 {
		threads = 1
	}
	c := *client
	c.Context = ctx
	var data []byte
	var lastErr error
	non429Attempts := 0
	rate429Attempts := 0
	const max429Attempts = bilibili.MaxConsecutive429Waves + 2

	for non429Attempts < 3 && rate429Attempts < max429Attempts {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		originLim, reqEpoch, release, perr := AcquireOriginPermits(ctx, tr.URL, threads, taskSem, func(until time.Time, effCap int, reason string) {
			if t != nil {
				t.SetOriginThrottle(threads, effCap, reason, until)
			}
		})
		if perr != nil {
			return "", "", perr
		}
		resp, err := c.StreamGET(ctx, tr.URL)
		if err != nil {
			var status *bilibili.HTTPStatusError
			if errors.As(err, &status) && status.Code == 429 {
				rate429Attempts++
				// Commit cooldown and step-down BEFORE releasing permits so woken waiters cannot fire early.
				_, effCap, until, _, rerr := originLim.Record429WithOverflow(reqEpoch, threads, status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow)
				release()
				if t != nil {
					_, reason, _ := originLim.Status(threads)
					t.SetOriginThrottle(threads, effCap, reason, until)
				}
				if rerr != nil {
					return "", "", rerr
				}
				lastErr = err
				// Stay on exact same tr.URL on 429; never switch mirrors/identities.
				continue
			}
			if errors.As(err, &status) && status.Code == 503 && (status.RetryAfter > 0 || status.RetryAfterOverflow) {
				_, until, cerr := originLim.RecordCooldownWithOverflow(status.RetryAfter, status.RetryAfterValid, status.RetryAfterOverflow, status.Code)
				release()
				if t != nil {
					effCap, reason, _ := originLim.Status(threads)
					t.SetOriginThrottle(threads, effCap, reason, until)
				}
				if cerr != nil {
					return "", "", cerr
				}
				lastErr = err
				non429Attempts++
				if non429Attempts >= 3 {
					break
				}
				continue
			}
			release()
			if errors.As(err, &status) && status.Code >= 400 && status.Code < 500 {
				return "", "", err
			}
			lastErr = err
			non429Attempts++
			if non429Attempts >= 3 {
				break
			}
			timer := time.NewTimer(time.Duration(non429Attempts) * 200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", "", ctx.Err()
			case <-timer.C:
			}
			continue
		}
		originLim.RecordSuccess(reqEpoch)
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxSubtitleBytes+1))
		_ = resp.Body.Close()
		release()
		if rerr != nil {
			lastErr = rerr
			non429Attempts++
			continue
		}
		data = body
		lastErr = nil
		break
	}
	if lastErr != nil {
		return "", "", lastErr
	}
	if len(data) == 0 {
		return "", "", errors.New("字幕文件为空")
	}
	if len(data) > maxSubtitleBytes {
		return "", "", errors.New("字幕文件超过大小上限（4 MiB）")
	}
	ext := strings.ToLower(strings.TrimSpace(tr.SubFormat))
	if ext == "" {
		lowURL := strings.ToLower(tr.URL)
		trimmed := strings.TrimSpace(string(data))
		switch {
		case strings.Contains(lowURL, ".ass") || strings.HasPrefix(trimmed, "[Script Info]"):
			ext = "ass"
		case strings.Contains(lowURL, ".vtt") || strings.HasPrefix(trimmed, "WEBVTT"):
			ext = "vtt"
		case strings.HasPrefix(trimmed, "{"):
			ext = "bcc"
		default:
			ext = "srt"
		}
	}
	codec := "srt"
	outExt := ".srt"
	outBytes := data
	switch ext {
	case "ass":
		codec = "ass"
		outExt = ".ass"
	case "vtt":
		codec = "webvtt"
		outExt = ".vtt"
	case "bcc":
		converted, cerr := convertBCCToSRT(data)
		if cerr != nil {
			return "", "", fmt.Errorf("解析 BCC 字幕失败：%w", cerr)
		}
		outBytes = converted
		codec = "srt"
		outExt = ".srt"
	default:
		codec = "srt"
		outExt = ".srt"
	}
	dst := basePath + outExt
	tmpFile, terr := os.CreateTemp(filepath.Dir(dst), filepath.Base(dst)+".part-*")
	if terr != nil {
		return "", "", terr
	}
	tmpPath := tmpFile.Name()
	if _, werr := tmpFile.Write(outBytes); werr != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return "", "", werr
	}
	if cerr := tmpFile.Close(); cerr != nil {
		_ = os.Remove(tmpPath)
		return "", "", cerr
	}
	if codec == "ass" {
		if _, err := danmaku.ValidateASSFile(tmpPath); err != nil {
			_ = os.Remove(tmpPath)
			return "", "", err
		}
	}
	if err := atomicMoveNoOverwrite(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", err
	}
	return dst, codec, nil
}

func (t *Task) executeMultiTrack(db *sql.DB, client *bilibili.BiliClient) error {
	if strings.ToLower(t.EffectiveOutputExt()) != ".mkv" {
		return errors.New("多轨封装仅支持 MKV 容器")
	}
	var videos, audios, subtitles []TrackSpec
	seen := map[string]bool{}
	for _, tr := range t.MultiTrack.Tracks {
		tr.Kind = strings.ToLower(strings.TrimSpace(tr.Kind))
		tr.URL = strings.TrimSpace(tr.URL)
		if tr.URL == "" {
			continue
		}
		key := tr.Kind + "|" + tr.URL
		if seen[key] {
			continue
		}
		seen[key] = true
		switch tr.Kind {
		case "video":
			videos = append(videos, tr)
		case "audio":
			audios = append(audios, tr)
		case "subtitle":
			subtitles = append(subtitles, tr)
		}
	}
	if len(videos) == 0 && len(audios) == 0 {
		return errors.New("多轨 MKV 至少需要 1 条视频或音频轨")
	}

	if err := t.checkOutputAvailable(); err != nil {
		return err
	}
	// Isolate all intermediate tracks inside a unique owned work directory.
	workDir, err := os.MkdirTemp(t.Folder, fmt.Sprintf(".kamiyadown-work-%d-*", t.ID))
	if err != nil {
		return err
	}
	workToken, regErr := service.RegisterWorkDir(t.ID, workDir)
	if regErr != nil {
		log.Printf("temp artifact ledger register workDir warning (multitrack task=%d): %v", t.ID, regErr)
		workToken = ""
	}
	cleanup := func() {
		if workDir != "" {
			if remErr := os.RemoveAll(workDir); remErr != nil && !os.IsNotExist(remErr) {
				log.Printf("multitrack workdir cleanup: %v", remErr)
			} else {
				service.UnregisterTempArtifact(workToken)
			}
			workDir = ""
			workToken = ""
		}
	}
	defer cleanup()

	var dlVideos, dlAudios, dlSubs []downloadedTrack
	var danmakuASSPath string

	err = func() error {
		t.mu.RLock()
		initPrio := t.QueuePriority
		t.mu.RUnlock()
		if err := GlobalDownloadSem.AcquireContextWithID(t.context(), t.ID, initPrio); err != nil {
			return err
		}
		defer GlobalDownloadSem.Release()
		if err := t.UpdateStatus(db, "running"); err != nil {
			return err
		}
		threads := GetDownloadThreads()
		if threads < 1 {
			threads = 1
		} else if threads > 16 {
			threads = 16
		}
		taskConnSem := util.NewSemaphore(threads)
		t.setConfiguredConnections(threads)
		dlVideos = make([]downloadedTrack, len(videos))
		dlAudios = make([]downloadedTrack, len(audios))
		dlSubs = make([]downloadedTrack, len(subtitles))

		downloadAll := func() error {
			for i, v := range videos {
				if err := t.context().Err(); err != nil {
					return err
				}
				dst := filepath.Join(workDir, fmt.Sprintf("v%d", i))
				urls := append([]string{v.URL}, v.BackupURLs...)
				if err := DownloadMediaWithOptions(client, urls, t, "video", DownloadOptions{
					Threads:     threads,
					TaskConnSem: taskConnSem,
					TargetPath:  dst,
					NoOverwrite: true,
				}); err != nil {
					return fmt.Errorf("下载视频轨 %d 失败：%w", i+1, err)
				}
				dlVideos[i] = downloadedTrack{spec: v, path: dst}
			}
			for i, a := range audios {
				if err := t.context().Err(); err != nil {
					return err
				}
				dst := filepath.Join(workDir, fmt.Sprintf("a%d", i))
				urls := append([]string{a.URL}, a.BackupURLs...)
				if err := DownloadMediaWithOptions(client, urls, t, "audio", DownloadOptions{
					Threads:     threads,
					TaskConnSem: taskConnSem,
					TargetPath:  dst,
					NoOverwrite: true,
				}); err != nil {
					return fmt.Errorf("下载音频轨 %d 失败：%w", i+1, err)
				}
				dlAudios[i] = downloadedTrack{spec: a, path: dst}
			}
			for i, s := range subtitles {
				if err := t.context().Err(); err != nil {
					return err
				}
				base := filepath.Join(workDir, fmt.Sprintf("s%d", i))
				subPath, subCodec, err := downloadSubtitleTrack(t.context(), client, s, base, t, threads, taskConnSem)
				if err != nil {
					return fmt.Errorf("下载字幕轨 %d 失败：%w", i+1, err)
				}
				s.SubFormat = subCodec
				dlSubs[i] = downloadedTrack{spec: s, path: subPath}
			}
			if t.IncludeDanmaku && len(videos) > 0 {
				assPath, dmErr := t.prepareDanmakuInDir(client, threads, taskConnSem, workDir)
				if dmErr != nil {
					return dmErr
				}
				danmakuASSPath = assPath
			}
			return nil
		}
		return downloadAll()
	}()
	if err != nil {
		return err
	}

	t.setPhase("waiting_merge")
	if err := GlobalMergeSem.AcquireContext(t.context()); err != nil {
		return err
	}
	defer GlobalMergeSem.Release()
	t.setPhase("merging")

	if err := t.MergeMultiTrackMKV(t.FilePath(), dlVideos, dlAudios, dlSubs, danmakuASSPath); err != nil {
		return err
	}
	// MergeMultiTrackMKV returning nil is the commit point: the output has been atomically
	// published. Do not delete a committed output on a late concurrent cancel.
	cleanup()
	if t.EffectiveDeliveryMode() == "staged" {
		var stagedSize int64
		if info, serr := os.Stat(t.FilePath()); serr == nil {
			stagedSize = info.Size()
		}
		if spErr := t.persistStageSpaceStatus(db, "sufficient", "known"); spErr != nil {
			log.Printf("cannot persist staged space state for multitrack task %d: %s", t.ID, sanitizePersistenceMessage(spErr.Error()))
		}
		if uerr := t.persistStageState(db, "ready", stagedSize, "", ""); uerr != nil {
			log.Printf("cannot persist staged ready state for multitrack task %d: %s", t.ID, sanitizePersistenceMessage(uerr.Error()))
		}
	}
	if uerr := t.UpdateStatus(db, "done"); uerr != nil {
		return &postCommitStatusError{cause: uerr}
	}
	return nil
}

// MergeMultiTrackMKV losslessly muxes multiple independent video, audio, subtitle,
// and optional ASS danmaku tracks into a single Matroska (.mkv) file.
func (t *Task) MergeMultiTrackMKV(output string, videos, audios, subtitles []downloadedTrack, danmakuASS string) error {
	if strings.ToLower(filepath.Ext(output)) != ".mkv" {
		return errors.New("多轨封装仅支持 MKV 容器")
	}
	if len(videos) == 0 && len(audios) == 0 {
		return errors.New("缺少待封装的音视频轨道")
	}
	if danmakuASS != "" {
		if _, err := danmaku.ValidateASSFile(danmakuASS); err != nil {
			return err
		}
	}
	if _, err := os.Stat(output); err == nil {
		return errors.New("目标文件已经存在，未覆盖已有文件")
	} else if !os.IsNotExist(err) {
		return err
	}
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(output), ".kamiyadown-merge-*.mkv")
	if err != nil {
		return err
	}
	tempPath := temporary.Name()
	temporary.Close()
	tempToken, _ := service.RegisterTempFile(t.ID, "merge_temp", tempPath)
	defer func() {
		if err := os.Remove(tempPath); err == nil || os.IsNotExist(err) {
			service.UnregisterTempArtifact(tempToken)
		}
	}()

	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats", "-y"}
	inIdx := 0
	videoInputStart := inIdx
	for _, v := range videos {
		args = append(args, "-i", v.path)
		inIdx++
	}
	audioInputStart := inIdx
	for _, a := range audios {
		args = append(args, "-i", a.path)
		inIdx++
	}
	subInputStart := inIdx
	for _, s := range subtitles {
		args = append(args, "-i", s.path)
		inIdx++
	}
	danmakuInputIdx := -1
	if danmakuASS != "" {
		args = append(args, "-i", danmakuASS)
		danmakuInputIdx = inIdx
		inIdx++
	}

	// Map every track as an independent switchable stream.
	for i := range videos {
		args = append(args, "-map", fmt.Sprintf("%d:v:0", videoInputStart+i))
	}
	for i := range audios {
		args = append(args, "-map", fmt.Sprintf("%d:a:0", audioInputStart+i))
	}
	for i := range subtitles {
		args = append(args, "-map", fmt.Sprintf("%d:0", subInputStart+i))
	}
	if danmakuInputIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:0", danmakuInputIdx))
	}

	// Strictly lossless stream copy for video and audio.
	args = append(args, "-map_metadata", "-1", "-c:v", "copy", "-c:a", "copy")

	// Video metadata + default disposition (at most one default video).
	defVideo := -1
	for i, v := range videos {
		if v.spec.Default && defVideo < 0 {
			defVideo = i
		}
	}
	if defVideo < 0 && len(videos) > 0 {
		defVideo = 0
	}
	for i, v := range videos {
		title := strings.TrimSpace(v.spec.Title)
		if title == "" {
			title = strings.TrimSpace(v.spec.Label)
		}
		if title == "" && v.spec.Width > 0 && v.spec.Height > 0 {
			title = fmt.Sprintf("%dx%d", v.spec.Width, v.spec.Height)
		}
		if title != "" {
			args = append(args, fmt.Sprintf("-metadata:s:v:%d", i), "title="+title)
		}
		if i == defVideo {
			args = append(args, fmt.Sprintf("-disposition:v:%d", i), "default")
		} else {
			args = append(args, fmt.Sprintf("-disposition:v:%d", i), "0")
		}
	}

	// Audio language + title + default disposition.
	defAudio := -1
	for i, a := range audios {
		if a.spec.Default && defAudio < 0 {
			defAudio = i
		}
	}
	if defAudio < 0 && len(audios) > 0 {
		defAudio = 0
	}
	for i, a := range audios {
		lang := normalizeMKVLang(a.spec.Language)
		args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "language="+lang)
		title := strings.TrimSpace(a.spec.Title)
		if title == "" {
			title = strings.TrimSpace(a.spec.Label)
		}
		if title != "" {
			args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "title="+title)
		}
		if i == defAudio {
			args = append(args, fmt.Sprintf("-disposition:a:%d", i), "default")
		} else {
			args = append(args, fmt.Sprintf("-disposition:a:%d", i), "0")
		}
	}

	// Subtitle codec, language, title, and explicit default switch (can be all off).
	hasDefaultSub := false
	for i, s := range subtitles {
		subCodec := strings.ToLower(strings.TrimSpace(s.spec.SubFormat))
		if subCodec == "webvtt" || subCodec == "vtt" {
			subCodec = "srt"
		} else if subCodec != "ass" {
			subCodec = "srt"
		}
		args = append(args, fmt.Sprintf("-c:s:%d", i), subCodec)
		args = append(args, fmt.Sprintf("-metadata:s:s:%d", i), "language="+normalizeMKVLang(s.spec.Language))
		title := strings.TrimSpace(s.spec.Title)
		if title == "" {
			title = strings.TrimSpace(s.spec.Label)
		}
		if title != "" {
			args = append(args, fmt.Sprintf("-metadata:s:s:%d", i), "title="+title)
		}
		if s.spec.Default && !hasDefaultSub {
			hasDefaultSub = true
			args = append(args, fmt.Sprintf("-disposition:s:%d", i), "default")
		} else {
			args = append(args, fmt.Sprintf("-disposition:s:%d", i), "0")
		}
	}
	if danmakuInputIdx >= 0 {
		dmIdx := len(subtitles)
		args = append(args, fmt.Sprintf("-c:s:%d", dmIdx), "ass")
		args = append(args, fmt.Sprintf("-metadata:s:s:%d", dmIdx), "language=chi")
		args = append(args, fmt.Sprintf("-metadata:s:s:%d", dmIdx), "title=danmaku")
		if !hasDefaultSub {
			args = append(args, fmt.Sprintf("-disposition:s:%d", dmIdx), "default")
		} else {
			args = append(args, fmt.Sprintf("-disposition:s:%d", dmIdx), "0")
		}
	}

	args = append(args, "-avoid_negative_ts", "make_zero",
		"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
		"-progress", "pipe:1", "-f", "matroska", tempPath)

	command := util.CommandContext(t.context(), ffmpeg, args...)
	var stderr tailBuffer
	command.Stderr = &stderr
	stdout, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err = command.Start(); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	var lastSpeed, lastOutTime string
	var lastReport time.Time
	for scanner.Scan() {
		line := scanner.Text()
		if v, ok := strings.CutPrefix(line, "speed="); ok {
			lastSpeed = strings.TrimSpace(v)
			continue
		}
		if v, ok := strings.CutPrefix(line, "out_time="); ok {
			lastOutTime = strings.TrimSpace(v)
			continue
		}
		if value, found := strings.CutPrefix(line, "out_time_us="); found {
			if microseconds, parseErr := strconv.ParseInt(value, 10, 64); parseErr == nil {
				now := time.Now()
				if lastReport.IsZero() || now.Sub(lastReport) >= 100*time.Millisecond {
					t.reportMerge(finitePercent(microseconds, int64(t.Duration)*1000000), lastSpeed, lastOutTime)
					lastReport = now
				}
			}
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		command.Process.Kill()
	}
	waitErr := command.Wait()
	if scanErr != nil {
		return scanErr
	}
	if waitErr != nil {
		return fmt.Errorf("多轨 MKV 封装失败：%w，%s", waitErr, strings.TrimSpace(string(stderr.data)))
	}
	runBeforeMergePromoteHook(output)
	if ctxErr := t.context().Err(); ctxErr != nil {
		return ctxErr
	}
	if t.wasCanceledByUser() {
		return context.Canceled
	}
	if err = atomicMoveNoOverwrite(tempPath, output); err != nil {
		return err
	}
	t.mu.Lock()
	t.MergeProgress = 1
	t.mu.Unlock()
	return nil
}
