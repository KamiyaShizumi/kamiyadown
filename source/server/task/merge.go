package task

import (
	"kamiyadown/danmaku"
	"kamiyadown/util"
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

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
	defer os.Remove(tempPath)
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-nostats", "-y"}
	for _, path := range inputs {
		args = append(args, "-i", path)
	}
	hasEmbeddedASS := danmakuASS != "" && ext == ".mkv"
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
			"-progress", "pipe:1", "-f", "matroska", tempPath)
	case ".flac":
		args = append(args, "-map", "0:a:0", "-map_metadata", "-1", "-c", "copy",
			"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
			"-progress", "pipe:1", "-f", "flac", tempPath)
	default:
		for i := range inputs {
			args = append(args, "-map", strconv.Itoa(i))
		}
		args = append(args, "-map_metadata", "-1", "-c", "copy", "-avoid_negative_ts", "make_zero",
			"-movflags", "+faststart", "-strict", "unofficial",
			"-metadata", "description="+t.Bvid, "-metadata", "artist="+t.Owner,
			"-progress", "pipe:1", "-f", "mp4", tempPath)
	}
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
		return fmt.Errorf("媒体处理失败：%w，%s", waitErr, strings.TrimSpace(string(stderr.data)))
	}
	if ctxErr := t.context().Err(); ctxErr != nil {
		return ctxErr
	}
	if danmakuASS != "" && ext == ".mp4" {
		sidecar := strings.TrimSuffix(output, filepath.Ext(output)) + ".ass"
		if _, serr := os.Stat(sidecar); serr == nil {
			return errors.New("目标弹幕文件已经存在，未覆盖已有文件")
		} else if !os.IsNotExist(serr) {
			return serr
		}
		if err := copyFileAtomicWithRename(danmakuASS, sidecar); err != nil {
			return fmt.Errorf("写入外挂 ASS 弹幕失败：%w", err)
		}
		if err = os.Rename(tempPath, output); err != nil {
			_ = os.Remove(sidecar)
			return err
		}
	} else if err = os.Rename(tempPath, output); err != nil {
		return err
	}
	t.mu.Lock()
	t.MergeProgress = 1
	t.mu.Unlock()
	return nil
}

func copyFileAtomicWithRename(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".kamiyadown-ass-*.ass")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	buf := copyBuffers.Get().(*[]byte)
	_, err = io.CopyBuffer(tmp, src, *buf)
	copyBuffers.Put(buf)
	if err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
