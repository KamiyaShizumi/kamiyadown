package task

import (
	"kamiyadown/danmaku"
	"kamiyadown/service"
	"kamiyadown/util"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	minMoovFaststartInputBytes int64 = 2 * 1024 * 1024
	minMoovReservationBytes    int64 = 32 * 1024
	maxMoovReservationBytes    int64 = 4 * 1024 * 1024
)

var (
	forceMP4FaststartForTest   atomic.Bool
	testMP4MoovReserveOverride atomic.Int64 // >0 overrides reservation in tests (e.g. tiny value to exercise fallback)
)

// estimateMP4MoovReservation returns a bounded single-pass MP4 -moov_size reservation
// capped at both 1.0% of total input size and 4 MiB, or 0 to use +faststart.
func estimateMP4MoovReservation(inputBytes int64, durationSec int) int64 {
	if inputBytes < minMoovFaststartInputBytes {
		return 0
	}
	est := int64(64 * 1024)
	if durationSec > 0 {
		byDur := int64(durationSec)*2048 + 32*1024
		if byDur > est {
			est = byDur
		}
	}
	relCap := inputBytes / 100 // strictly <= 1.0% relative overhead
	if est > relCap {
		est = relCap
	}
	if est > maxMoovReservationBytes {
		est = maxMoovReservationBytes
	}
	if est < minMoovReservationBytes {
		return 0
	}
	return est
}

func sumInputFileBytes(inputs []string) int64 {
	var total int64
	for _, p := range inputs {
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() <= 0 {
			return 0
		}
		total += info.Size()
	}
	return total
}

type tailBuffer struct{ data []byte }

func (b *tailBuffer) Write(data []byte) (int, error) {
	n := len(data)
	const limit = 16 * 1024
	if len(data) >= limit {
		b.data = append(b.data[:0], data[len(data)-limit:]...)
		return n, nil
	}
	if len(b.data)+len(data) > limit {
		b.data = b.data[len(b.data)+len(data)-limit:]
	}
	b.data = append(b.data, data...)
	return n, nil
}

// MergeMedia also remuxes a single stream. Metadata is written in this same
// FFmpeg pass, avoiding a second full read/write of every completed download.
func (t *Task) MergeMedia(output string, inputs ...string) error {
	return t.MergeMediaWithDanmaku(output, "", inputs...)
}

// MergeMediaWithDanmaku remuxes streams and optionally embeds ASS danmaku (MKV) or writes a sidecar .ass (MP4).
func (t *Task) MergeMediaWithDanmaku(output, danmakuASS string, inputs ...string) error {
	if len(inputs) == 0 {
		return errors.New("缺少待合并的媒体")
	}
	ext := strings.ToLower(filepath.Ext(output))
	if danmakuASS != "" && (ext == ".mkv" || ext == ".mp4") {
		if _, err := danmaku.ValidateASSFile(danmakuASS); err != nil {
			return err
		}
	}
	if _, err := os.Stat(output); err == nil {
		return errors.New("目标文件已经存在，未覆盖已有文件")
	} else if !os.IsNotExist(err) {
		return err
	}
	if danmakuASS != "" && ext == ".mp4" {
		sidecar := strings.TrimSuffix(output, filepath.Ext(output)) + ".ass"
		if _, serr := os.Stat(sidecar); serr == nil {
			return errors.New("目标弹幕文件已经存在，未覆盖已有文件")
		} else if !os.IsNotExist(serr) {
			return serr
		}
	}
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(output), ".kamiyadown-merge-*"+filepath.Ext(output))
	if err != nil {
		return err
	}
	tempPath := temporary.Name()
	temporary.Close()
	tempToken, regErr := service.RegisterTempFile(t.ID, "merge_temp", tempPath)
	if regErr != nil {
		tempToken = ""
	}
	defer func() {
		if tempPath != "" {
			if rerr := os.Remove(tempPath); rerr == nil || os.IsNotExist(rerr) {
				service.UnregisterTempArtifact(tempToken)
			}
		}
	}()
	isMP4 := ext != ".mkv" && ext != ".flac"
	var moovReserve int64
	if isMP4 && !forceMP4FaststartForTest.Load() {
		if ov := testMP4MoovReserveOverride.Load(); ov > 0 {
			moovReserve = ov
		} else {
			moovReserve = estimateMP4MoovReservation(sumInputFileBytes(inputs), t.Duration)
		}
	}

	hasEmbeddedASS := danmakuASS != "" && ext == ".mkv"
	runFFmpegMux := func(targetPath string, moovSize int64) error {
		args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats", "-y"}
		for _, path := range inputs {
			args = append(args, "-i", path)
		}
		if hasEmbeddedASS {
			args = append(args, "-i", danmakuASS)
		}
		switch ext {
		case ".mkv":
			for i := range inputs {
				args = append(args, "-map", strconv.Itoa(i))
			}
			if hasEmbeddedASS {
				args = append(args, "-map", strconv.Itoa(len(inputs))+":0")
			}
			args = append(args, "-map_metadata", "-1", "-c", "copy")
			if hasEmbeddedASS {
				args = append(args,
					"-c:s", "ass",
					"-metadata:s:s:0", "language=chi",
					"-metadata:s:s:0", "title=danmaku",
					"-disposition:s:0", "default",
				)
			}
			args = append(args, "-avoid_negative_ts", "make_zero",
				"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
				"-progress", "pipe:1", "-f", "matroska", targetPath)
		case ".flac":
			args = append(args, "-map", "0:a:0", "-map_metadata", "-1", "-c", "copy",
				"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
				"-progress", "pipe:1", "-f", "flac", targetPath)
		default:
			for i := range inputs {
				args = append(args, "-map", strconv.Itoa(i))
			}
			args = append(args, "-map_metadata", "-1", "-c", "copy", "-avoid_negative_ts", "make_zero")
			if moovSize > 0 {
				args = append(args, "-moov_size", strconv.FormatInt(moovSize, 10))
			} else {
				args = append(args, "-movflags", "+faststart")
			}
			args = append(args, "-strict", "unofficial",
				"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
				"-progress", "pipe:1", "-f", "mp4", targetPath)
		}
		command := util.CommandContext(t.context(), ffmpeg, args...)
		var stderr tailBuffer
		command.Stderr = &stderr
		stdout, pipeErr := command.StdoutPipe()
		if pipeErr != nil {
			return pipeErr
		}
		if startErr := command.Start(); startErr != nil {
			return startErr
		}
		qaOnMergeFFmpegStarted(t.ID, command.Process.Pid, tempPath, output)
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
			return fmt.Errorf("媒体处理失败：%w，%s", waitErr, strings.TrimSpace(string(stderr.data)))
		}
		return nil
	}

	if err = runFFmpegMux(tempPath, moovReserve); err != nil {
		// Safe automatic fallback: if single-pass -moov_size failed (e.g. reservation too small)
		// and caller did not cancel, retry once with standard -movflags +faststart.
		if isMP4 && moovReserve > 0 && t.context().Err() == nil {
			if rerr := os.Remove(tempPath); rerr == nil || os.IsNotExist(rerr) {
				service.UnregisterTempArtifact(tempToken)
			}
			fbTmp, ferr := os.CreateTemp(filepath.Dir(output), ".kamiyadown-merge-*"+filepath.Ext(output))
			if ferr != nil {
				return err
			}
			tempPath = fbTmp.Name()
			fbTmp.Close()
			tempToken, regErr = service.RegisterTempFile(t.ID, "merge_temp", tempPath)
			if regErr != nil {
				tempToken = ""
			}
			if err = runFFmpegMux(tempPath, 0); err != nil {
				return err
			}
		} else {
			return err
		}
	}
	runBeforeMergePromoteHook(output)
	qaOnMergeBeforePromote(t.ID, tempPath, output)
	if ctxErr := t.context().Err(); ctxErr != nil {
		return ctxErr
	}
	if t.wasCanceledByUser() {
		return context.Canceled
	}
	if danmakuASS != "" && ext == ".mp4" {
		sidecar := strings.TrimSuffix(output, filepath.Ext(output)) + ".ass"
		if _, serr := os.Stat(sidecar); serr == nil {
			return errors.New("目标弹幕文件已经存在，未覆盖已有文件")
		} else if !os.IsNotExist(serr) {
			return serr
		}
		sidecarInfo, err := copyFileAtomicWithRenameInfo(danmakuASS, sidecar)
		if err != nil {
			return fmt.Errorf("写入外挂 ASS 弹幕失败：%w", err)
		}
		if err = atomicMoveNoOverwrite(tempPath, output); err != nil {
			removeIfSameFile(sidecar, sidecarInfo)
			return err
		}
	} else if err = atomicMoveNoOverwrite(tempPath, output); err != nil {
		return err
	}
	t.mu.Lock()
	t.MergeProgress = 1
	t.mu.Unlock()
	return nil
}

func removeIfSameFile(path string, expected os.FileInfo) bool {
	if expected == nil {
		return false
	}
	cur, err := os.Lstat(path)
	if err != nil || !os.SameFile(expected, cur) {
		return false
	}
	if err := os.Remove(path); err != nil {
		return false
	}
	return true
}

func copyFileAtomicWithRename(srcPath, dstPath string) error {
	_, err := copyFileAtomicWithRenameInfo(srcPath, dstPath)
	return err
}

func copyFileAtomicWithRenameInfo(srcPath, dstPath string) (os.FileInfo, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".kamiyadown-ass-*.ass")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	sidecarToken, regErr := service.RegisterTempFile(0, "sidecar_temp", tmpPath)
	if regErr != nil {
		sidecarToken = ""
	}
	cleanup := true
	defer func() {
		tmp.Close()
		if cleanup {
			if rerr := os.Remove(tmpPath); rerr == nil || os.IsNotExist(rerr) {
				service.UnregisterTempArtifact(sidecarToken)
			}
		} else {
			service.UnregisterTempArtifact(sidecarToken)
		}
	}()

	buf := copyBuffers.Get().(*[]byte)
	_, err = io.CopyBuffer(tmp, src, *buf)
	copyBuffers.Put(buf)
	if err != nil {
		return nil, err
	}
	createdInfo, statErr := tmp.Stat()
	if err = tmp.Close(); err != nil {
		return nil, err
	}
	if err = atomicMoveNoOverwrite(tmpPath, dstPath); err != nil {
		return nil, err
	}
	cleanup = false
	if statErr != nil {
		return nil, nil
	}
	return createdInfo, nil
}
