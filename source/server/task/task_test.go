package task

import (
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestTask(t *testing.T) *Task {
	t.Helper()
	return &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Bvid: "BV1KX4y1V7sA", Cid: 123, Title: "测试 视频", Owner: "测试发布者", Folder: t.TempDir(), Status: "running", Duration: 1, DownloadType: "merge"}}}
}

func resolveTestFFmpeg(t *testing.T) string {
	t.Helper()
	if envPath := strings.TrimSpace(os.Getenv("KAMIYADOWN_FFMPEG")); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return envPath
		}
	}
	if relPath, err := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe"); err == nil {
		if _, err := os.Stat(relPath); err == nil {
			return relPath
		}
	}
	if lookPath, err := exec.LookPath("ffmpeg"); err == nil {
		return lookPath
	}
	t.Skip("ffmpeg binary not found in kamiyadown/bin or PATH")
	return ""
}
func TestDownloadTracksSpeedAndWritesExactContent(t *testing.T) {
	payload := bytes.Repeat([]byte("download"), 32768)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("session sent to media fixture")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		for start := 0; start < len(payload); start += 16384 {
			end := min(start+16384, len(payload))
			w.Write(payload[start:end])
			w.(http.Flusher).Flush()
			time.Sleep(25 * time.Millisecond)
		}
	}))
	defer server.Close()
	task := newTestTask(t)
	done := make(chan error, 1)
	go func() { done <- DownloadMedia(&bilibili.BiliClient{SESSDATA: "fixture"}, server.URL, task, "audio") }()
	observed := false
loop:
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			break loop
		case <-time.After(10 * time.Millisecond):
			snapshot := task.Snapshot()
			if snapshot.DownloadSpeed > 0 {
				observed = true
			}
			if _, err := json.Marshal(snapshot); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !observed {
		t.Fatal("no live download speed observed")
	}
	result, err := os.ReadFile(filepath.Join(task.Folder, "1.audio"))
	if err != nil || !bytes.Equal(result, payload) {
		t.Fatal("downloaded bytes differ")
	}
	snapshot := task.Snapshot()
	if snapshot.AudioProgress != 1 || snapshot.DownloadSpeed != 0 || snapshot.DownloadedBytes != int64(len(payload)) {
		t.Fatalf("invalid final stats: %+v", snapshot)
	}
}
func TestUnknownLengthAndEmptyResponse(t *testing.T) {
	for _, empty := range []bool{false, true} {
		t.Run(fmt.Sprint(empty), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.(http.Flusher).Flush()
				if !empty {
					w.Write([]byte("chunked media"))
				}
			}))
			defer server.Close()
			task := newTestTask(t)
			err := DownloadMedia(&bilibili.BiliClient{}, server.URL, task, "video")
			if empty {
				if err == nil {
					t.Fatal("empty body accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			snapshot := task.Snapshot()
			if snapshot.ProgressKnown || snapshot.VideoProgress != 1 {
				t.Fatal("unknown content length reported as a known percentage")
			}
			if _, err := json.Marshal(snapshot); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestHTTPFailuresAndTruncationDoNotPublishPartialFiles(t *testing.T) {
	for _, mode := range []string{"403", "503", "truncated", "partial"} {
		t.Run(mode, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				switch mode {
				case "403":
					w.WriteHeader(403)
				case "503":
					w.WriteHeader(503)
				case "partial":
					w.WriteHeader(206)
					w.Write([]byte("segment"))
				case "truncated":
					w.Header().Set("Content-Length", "100")
					w.Write([]byte("short"))
				}
			}))
			defer server.Close()
			task := newTestTask(t)
			if err := DownloadMedia(&bilibili.BiliClient{}, server.URL, task, "audio"); err == nil {
				t.Fatal("invalid media accepted")
			}
			files, _ := os.ReadDir(task.Folder)
			if len(files) != 0 {
				t.Fatalf("partial files leaked: %v", files)
			}
			if mode == "403" && attempts.Load() != 1 {
				t.Fatal("permanent HTTP error retried")
			}
			if mode == "503" && attempts.Load() != 3 {
				t.Fatal("transient retries not bounded at three")
			}
		})
	}
}
func TestCancellationInterruptsStalledDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.(http.Flusher).Flush(); <-r.Context().Done() }))
	defer server.Close()
	task := newTestTask(t)
	task.ctx, task.cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer task.cancel()
	if err := DownloadMedia(&bilibili.BiliClient{}, server.URL, task, "audio"); err == nil {
		t.Fatal("stalled download ignored cancellation")
	}
	files, _ := os.ReadDir(task.Folder)
	if len(files) != 0 {
		t.Fatal("cancelled download left temporary files")
	}
}
func TestConcurrentSnapshotsAndStaleRates(t *testing.T) {
	task := newTestTask(t)
	var group sync.WaitGroup
	for writer := 0; writer < 4; writer++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 0; i < 1500; i++ {
				task.reportDownload("video", int64(i), 2000, 1024, time.Now())
			}
		}()
	}
	for reader := 0; reader < 4; reader++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := 0; i < 1500; i++ {
				if _, err := json.Marshal(task.Snapshot()); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	group.Wait()
	task.reportDownload("video", 123, 200, 1024, time.Now().Add(-4*time.Second))
	if task.Snapshot().DownloadSpeed != 0 {
		t.Fatal("stale rate still displayed")
	}
	task.setPhase("merging")
	if task.Snapshot().DownloadSpeed != 0 {
		t.Fatal("merge reported as network transfer")
	}
}
func taskDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := util.OpenDatabase(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := `CREATE TABLE task(id INTEGER PRIMARY KEY AUTOINCREMENT,bvid TEXT,cid INTEGER,format INTEGER,title TEXT CHECK(title!='reject'),owner TEXT,cover TEXT,status TEXT,folder TEXT,duration INTEGER,download_type TEXT,create_at TEXT DEFAULT CURRENT_TIMESTAMP);CREATE TABLE log(id INTEGER PRIMARY KEY,content TEXT);`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}
func TestBatchRollbackAndQueryResources(t *testing.T) {
	db := taskDB(t)
	first, second := newTestTask(t), newTestTask(t)
	second.Title = "reject"
	if err := CreateBatch(db, []*Task{first, second}); err == nil {
		t.Fatal("invalid batch committed")
	}
	var count int
	db.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&count)
	if count != 0 {
		t.Fatal("partial batch was persisted")
	}
	if err := first.Create(db); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		list, err := GetTaskList(db, 0, 60)
		if err != nil || len(list) != 1 {
			t.Fatal("list query failed")
		}
	}
	if db.Stats().InUse != 0 {
		t.Fatal("query left rows open")
	}
	db.Close()
	if err := first.UpdateStatus(db, "done"); err == nil {
		t.Fatal("database write error discarded")
	}
}
func TestHistoryBounded(t *testing.T) {
	GlobalTaskMux.Lock()
	before := GlobalTaskList
	GlobalTaskList = nil
	for i := 0; i < 600; i++ {
		GlobalTaskList = append(GlobalTaskList, &Task{TaskInDB: TaskInDB{ID: int64(i), TaskInitOption: TaskInitOption{Status: "done"}}})
	}
	GlobalTaskList = append(GlobalTaskList, &Task{TaskInDB: TaskInDB{ID: 1000, TaskInitOption: TaskInitOption{Status: "running"}}})
	GlobalTaskMux.Unlock()
	defer func() { GlobalTaskMux.Lock(); GlobalTaskList = before; GlobalTaskMux.Unlock() }()
	pruneHistory()
	snapshots := Snapshots()
	if len(snapshots) != 257 || snapshots[len(snapshots)-1].ID != 1000 {
		t.Fatal("active task lost or completed history unbounded")
	}
}
func fixtureCommand(t *testing.T, args ...string) []byte {
	t.Helper()
	path, err := util.GetFFmpegPath()
	if err != nil {
		t.Fatal(err)
	}
	output, err := util.CommandContext(context.Background(), path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, output)
	}
	return output
}
func TestRealFFmpegModesAndMetadata(t *testing.T) {
	path, _ := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe")
	t.Setenv("KAMIYADOWN_FFMPEG", path)
	root := t.TempDir()
	video, audio, flac := "testdata/video.mp4", "testdata/audio.m4a", "testdata/audio.flac"
	for _, mode := range []string{"merge", "video", "audio", "flac"} {
		t.Run(mode, func(t *testing.T) {
			task := newTestTask(t)
			inputs := []string{video, audio}
			extension := ".mp4"
			switch mode {
			case "video":
				inputs = []string{video}
			case "audio":
				inputs = []string{audio}
				extension = ".m4a"
			case "flac":
				inputs = []string{flac}
				extension = ".m4a"
			}
			output := filepath.Join(root, "中文 空格-"+mode+extension)
			if err := task.MergeMedia(output, inputs...); err != nil {
				t.Fatal(err)
			}
			media, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(media, []byte(task.Bvid)) || !bytes.Contains(media, []byte(task.Owner)) || !bytes.Contains(media, []byte("mdat")) {
				t.Fatal("MP4 media or metadata missing")
			}
			// The independent decoder is optional for users building from source.
			decoder, _ := filepath.Abs("../../../.tools/test-ffmpeg.exe")
			if _, err := os.Stat(decoder); err == nil {
				result, err := util.CommandContext(context.Background(), decoder, "-nostdin", "-v", "error", "-i", output, "-f", "null", "-").CombinedOutput()
				if err != nil {
					t.Fatalf("independent decoder rejected product output: %v %s", err, result)
				}
			}
			if task.Snapshot().MergeProgress != 1 {
				t.Fatal("merge never completed")
			}
			if err := task.MergeMedia(output, inputs...); err == nil {
				t.Fatal("existing media overwritten")
			}
		})
	}
}
func TestInvalidFFmpegInputKeepsSource(t *testing.T) {
	path, _ := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe")
	t.Setenv("KAMIYADOWN_FFMPEG", path)
	task := newTestTask(t)
	source := filepath.Join(task.Folder, "bad.input")
	os.WriteFile(source, []byte("invalid media"), 0600)
	output := filepath.Join(task.Folder, "output.mp4")
	if err := task.MergeMedia(output, source); err == nil {
		t.Fatal("invalid input accepted")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("original media removed on failure")
	}
	files, _ := os.ReadDir(task.Folder)
	if len(files) != 1 {
		t.Fatal("temporary merge file leaked")
	}
}
func TestCopyStreamPropagatesWriterFailure(t *testing.T) {
	expected := errors.New("disk full")
	_, err := copyStream(failingWriter{expected}, strings.NewReader("media"), nil)
	if !errors.Is(err, expected) {
		t.Fatal("write failure lost")
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestRangeMultiThreadDownloadAndMirrorFailover(t *testing.T) {
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), 256*1024) // 4 MiB
	var rangeCalls atomic.Int32
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer broken.Close()

	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rangeHeader := r.Header.Get("Range")
		if !strings.HasPrefix(rangeHeader, "bytes=") {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.Write(payload)
			return
		}
		rangeCalls.Add(1)
		parts := strings.Split(strings.TrimPrefix(rangeHeader, "bytes="), "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payload)) {
			end = int64(len(payload)) - 1
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"fixture-mirror-v1"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(payload[start : end+1])
	}))
	defer healthy.Close()

	task := newTestTask(t)
	task.VideoCodec = "dvh1.08.08"
	task.VideoLabel = "杜比视界"
	task.VideoBitrate = 8500000
	err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{broken.URL, healthy.URL}, task, "video", 4)
	if err != nil {
		t.Fatal(err)
	}
	if rangeCalls.Load() < 2 {
		t.Fatalf("expected multi-range requests, got %d", rangeCalls.Load())
	}
	got, err := os.ReadFile(filepath.Join(task.Folder, "1.video"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("range downloaded bytes differ from payload")
	}
	snap := task.Snapshot()
	if snap.VideoTrack == nil || snap.VideoTrack.ChunksTotal < 2 || snap.VideoTrack.ChunksDone != snap.VideoTrack.ChunksTotal {
		t.Fatalf("expected chunk telemetry, got %+v", snap.VideoTrack)
	}
	if snap.VideoProgress != 1 {
		t.Fatalf("expected VideoProgress=1, got %v", snap.VideoProgress)
	}
}

func TestGetAudioURLPrefersFlacThenDolbyThenMaxAAC(t *testing.T) {
	dash := &bilibili.Dash{
		Audio: []bilibili.Media{{ID: 30280, BaseURL: "aac"}, {ID: 30232, BaseURL: "aac-low"}},
		Dolby: &struct {
			Type  int              `json:"type"`
			Audio []bilibili.Media `json:"audio"`
		}{Type: 2, Audio: []bilibili.Media{{ID: 30250, BaseURL: "dolby"}}},
		Flac: &struct {
			Display bool            `json:"display"`
			Audio   *bilibili.Media `json:"audio"`
		}{Display: true, Audio: &bilibili.Media{ID: 30251, BaseURL: "flac"}},
	}
	if got := GetAudioURL(dash); got != "flac" {
		t.Fatalf("expected flac, got %s", got)
	}
	dash.Flac.Audio = nil
	if got := GetAudioURL(dash); got != "dolby" {
		t.Fatalf("expected dolby when flac audio is nil, got %s", got)
	}
	dash.Dolby = nil
	if got := GetAudioURL(dash); got != "aac" {
		t.Fatalf("expected aac fallback, got %s", got)
	}
}

func TestMergeMediaWithDanmakuMKVAndMP4Sidecar(t *testing.T) {
	path := resolveTestFFmpeg(t)
	t.Setenv("KAMIYADOWN_FFMPEG", path)
	root := t.TempDir()
	assSrc := filepath.Join(root, "test.ass")
	assBody := "[Script Info]\nScriptType: v4.00+\nPlayResX: 1920\nPlayResY: 1080\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\nStyle: Normal,Microsoft YaHei,44,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,2,0,8,0,0,0,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:02.00,Normal,,0,0,0,,{\\an8\\pos(960,100)}测试弹幕\n"
	if err := os.WriteFile(assSrc, []byte(assBody), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. MKV soft-mux with danmaku track
	tk := newTestTask(t)
	mkvOut := filepath.Join(root, "out.mkv")
	if err := tk.MergeMediaWithDanmaku(mkvOut, assSrc, "testdata/video.mp4", "testdata/audio.m4a"); err != nil {
		t.Fatal(err)
	}
	probe, _ := util.CommandContext(context.Background(), path, "-hide_banner", "-i", mkvOut).CombinedOutput()
	probeStr := string(probe)
	if !strings.Contains(probeStr, "Subtitle: ass") || !strings.Contains(probeStr, "danmaku") {
		t.Fatalf("expected embedded ASS danmaku track in MKV, got:\n%s", probeStr)
	}
	extracted, err := util.CommandContext(context.Background(), path, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", mkvOut, "-map", "0:s:0", "-f", "ass", "pipe:1").Output()
	if err != nil || !strings.Contains(string(extracted), "测试弹幕") {
		t.Fatalf("failed to extract danmaku from MKV: %v %s", err, string(extracted))
	}

	// 2. MP4 sidecar .ass
	tk2 := newTestTask(t)
	mp4Out := filepath.Join(root, "out.mp4")
	if err := tk2.MergeMediaWithDanmaku(mp4Out, assSrc, "testdata/video.mp4", "testdata/audio.m4a"); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(root, "out.ass")
	data, err := os.ReadFile(sidecar)
	if err != nil || !strings.Contains(string(data), "测试弹幕") {
		t.Fatalf("expected MP4 sidecar .ass file, err=%v", err)
	}
}

func TestDanmakuValidationRejectsInvalidASSWithoutPartialsAndAllowsNoSubtitle(t *testing.T) {
	path := resolveTestFFmpeg(t)
	t.Setenv("KAMIYADOWN_FFMPEG", path)

	root := t.TempDir()
	missingASS := filepath.Join(root, "missing.ass")
	zeroASS := filepath.Join(root, "zero.ass")
	corruptASS := filepath.Join(root, "corrupt.ass")
	zeroEventsASS := filepath.Join(root, "zero_events.ass")

	_ = os.WriteFile(zeroASS, []byte{}, 0644)
	_ = os.WriteFile(corruptASS, []byte("NOT AN ASS FILE"), 0644)
	_ = os.WriteFile(zeroEventsASS, []byte("[Script Info]\nScriptType: v4.00+\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n"), 0644)

	cases := []struct {
		name string
		ass  string
	}{
		{"missing", missingASS},
		{"zero_bytes", zeroASS},
		{"corrupt", corruptASS},
		{"zero_events", zeroEventsASS},
	}

	for _, tc := range cases {
		for _, ext := range []string{".mp4", ".mkv"} {
			subDir := filepath.Join(root, tc.name+"_"+strings.TrimPrefix(ext, "."))
			_ = os.MkdirAll(subDir, 0755)
			out := filepath.Join(subDir, "out"+ext)
			tk := newTestTask(t)
			err := tk.MergeMediaWithDanmaku(out, tc.ass, "testdata/video.mp4", "testdata/audio.m4a")
			if err == nil {
				t.Fatalf("case %s (%s): expected error for invalid ASS, got nil", tc.name, ext)
			}
			entries, _ := os.ReadDir(subDir)
			if len(entries) != 0 {
				t.Fatalf("case %s (%s): expected zero partial/output files, found %d", tc.name, ext, len(entries))
			}
		}
	}

	// Explicit no-subtitle export must still succeed cleanly for both MP4 and MKV.
	for _, ext := range []string{".mp4", ".mkv"} {
		out := filepath.Join(root, "nosub"+ext)
		tk := newTestTask(t)
		if err := tk.MergeMediaWithDanmaku(out, "", "testdata/video.mp4", "testdata/audio.m4a"); err != nil {
			t.Fatalf("no-subtitle %s failed: %v", ext, err)
		}
		if _, err := os.Stat(out); err != nil {
			t.Fatalf("no-subtitle %s missing output: %v", ext, err)
		}
		if _, err := os.Stat(strings.TrimSuffix(out, ext) + ".ass"); !os.IsNotExist(err) {
			t.Fatalf("no-subtitle %s unexpectedly created .ass sidecar", ext)
		}
	}
}

func TestMergeDanmakuTrailingCorruptionNoFalseSuccess(t *testing.T) {
	path, _ := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe")
	t.Setenv("KAMIYADOWN_FFMPEG", path)

	root := t.TempDir()
	hdr := "[Script Info]\nScriptType: v4.00+\nPlayResX: 1920\nPlayResY: 1080\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\nStyle: Normal,Microsoft YaHei,44,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,2,0,8,0,0,0,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:02.00,Normal,,0,0,0,,合法首行\n"
	badCases := []struct {
		name string
		tail string
	}{
		{"truncated", "Dialogue: 0,0:00:02.00,0:00:0"},
		{"bad_ts", "Dialogue: 0,0:00:02.00,BADTS,Normal,,0,0,0,,坏时间戳\n"},
		{"inverted_ts", "Dialogue: 0,0:00:08.00,0:00:02.00,Normal,,0,0,0,,倒置\n"},
		{"garbage_line", "Dialogu broken\n"},
	}

	for _, tc := range badCases {
		assPath := filepath.Join(root, tc.name+".ass")
		if err := os.WriteFile(assPath, []byte(hdr+tc.tail), 0644); err != nil {
			t.Fatal(err)
		}
		for _, ext := range []string{".mp4", ".mkv"} {
			subDir := filepath.Join(root, tc.name+"_"+strings.TrimPrefix(ext, "."))
			_ = os.MkdirAll(subDir, 0755)
			tk := newTestTask(t)
			if err := tk.MergeMediaWithDanmaku(filepath.Join(subDir, "out"+ext), assPath, "testdata/video.mp4", "testdata/audio.m4a"); err == nil {
				t.Fatalf("%s (%s): expected error for trailing-corrupted ASS, got nil", tc.name, ext)
			}
			entries, _ := os.ReadDir(subDir)
			if len(entries) != 0 {
				t.Fatalf("%s (%s): expected 0 files in output dir, found %d", tc.name, ext, len(entries))
			}
		}
	}
}

func TestMergeCancelFailureNoPartialsAndNoOverwrite(t *testing.T) {
	path, _ := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe")
	t.Setenv("KAMIYADOWN_FFMPEG", path)

	root := t.TempDir()
	validASS := filepath.Join(root, "valid.ass")
	assBody := "[Script Info]\nScriptType: v4.00+\nPlayResX: 1920\nPlayResY: 1080\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\nStyle: Normal,Microsoft YaHei,44,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,2,0,8,0,0,0,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:02.00,Normal,,0,0,0,,测试弹幕\n"
	if err := os.WriteFile(validASS, []byte(assBody), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Pre-existing output & sidecar sentinel protection (zero overwrite, zero temp files).
	owDir := filepath.Join(root, "overwrite")
	_ = os.MkdirAll(owDir, 0755)
	sentMP4 := filepath.Join(owDir, "existing.mp4")
	sentMKV := filepath.Join(owDir, "existing.mkv")
	sentSidecar := filepath.Join(owDir, "sidecar_only.ass")
	_ = os.WriteFile(sentMP4, []byte("SENTINEL_MP4"), 0644)
	_ = os.WriteFile(sentMKV, []byte("SENTINEL_MKV"), 0644)
	_ = os.WriteFile(sentSidecar, []byte("SENTINEL_ASS"), 0644)

	if err := newTestTask(t).MergeMediaWithDanmaku(sentMP4, validASS, "testdata/video.mp4", "testdata/audio.m4a"); err == nil {
		t.Fatal("expected error when target MP4 exists")
	}
	if err := newTestTask(t).MergeMediaWithDanmaku(sentMKV, validASS, "testdata/video.mp4", "testdata/audio.m4a"); err == nil {
		t.Fatal("expected error when target MKV exists")
	}
	if err := newTestTask(t).MergeMediaWithDanmaku(filepath.Join(owDir, "sidecar_only.mp4"), validASS, "testdata/video.mp4", "testdata/audio.m4a"); err == nil {
		t.Fatal("expected error when target MP4 sidecar .ass exists")
	}
	if b, _ := os.ReadFile(sentMP4); string(b) != "SENTINEL_MP4" {
		t.Fatalf("existing.mp4 was overwritten: %q", string(b))
	}
	if b, _ := os.ReadFile(sentMKV); string(b) != "SENTINEL_MKV" {
		t.Fatalf("existing.mkv was overwritten: %q", string(b))
	}
	if b, _ := os.ReadFile(sentSidecar); string(b) != "SENTINEL_ASS" {
		t.Fatalf("sidecar_only.ass was overwritten: %q", string(b))
	}
	if _, err := os.Stat(filepath.Join(owDir, "sidecar_only.mp4")); !os.IsNotExist(err) {
		t.Fatal("sidecar_only.mp4 should not be created when sidecar .ass already exists")
	}

	// 2. Canceled context before/during merge leaves 0 files.
	for _, ext := range []string{".mp4", ".mkv"} {
		cDir := filepath.Join(root, "cancel_"+strings.TrimPrefix(ext, "."))
		_ = os.MkdirAll(cDir, 0755)
		tk := newTestTask(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		tk.ctx = ctx
		if err := tk.MergeMediaWithDanmaku(filepath.Join(cDir, "canceled"+ext), validASS, "testdata/video.mp4", "testdata/audio.m4a"); err == nil {
			t.Fatalf("expected error on canceled %s merge", ext)
		}
		entries, _ := os.ReadDir(cDir)
		if len(entries) != 0 {
			t.Fatalf("canceled %s left %d files behind", ext, len(entries))
		}
	}

	// 3. FFmpeg failure on corrupt media input leaves 0 files.
	corruptMedia := filepath.Join(root, "corrupt.mp4")
	_ = os.WriteFile(corruptMedia, []byte("not-a-media-file"), 0644)
	for _, ext := range []string{".mp4", ".mkv"} {
		fDir := filepath.Join(root, "fail_"+strings.TrimPrefix(ext, "."))
		_ = os.MkdirAll(fDir, 0755)
		if err := newTestTask(t).MergeMediaWithDanmaku(filepath.Join(fDir, "failed"+ext), validASS, corruptMedia); err == nil {
			t.Fatalf("expected FFmpeg error on corrupt %s input", ext)
		}
		entries, _ := os.ReadDir(fDir)
		if len(entries) != 0 {
			t.Fatalf("failed %s left %d files behind", ext, len(entries))
		}
	}
}

func appendProtoVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}
func appendProtoTagVarint(dst []byte, fn, val uint64) []byte {
	dst = appendProtoVarint(dst, fn<<3)
	return appendProtoVarint(dst, val)
}
func appendProtoTagBytes(dst []byte, fn uint64, val []byte) []byte {
	dst = appendProtoVarint(dst, (fn<<3)|2)
	dst = appendProtoVarint(dst, uint64(len(val)))
	return append(dst, val...)
}
func encodeBatchSegReply(id int64, text string) []byte {
	var elem []byte
	elem = appendProtoTagVarint(elem, 1, uint64(id))
	elem = appendProtoTagVarint(elem, 2, 500)
	elem = appendProtoTagVarint(elem, 3, 1)
	elem = appendProtoTagVarint(elem, 4, 25)
	elem = appendProtoTagVarint(elem, 5, 0xFFFFFF)
	elem = appendProtoTagBytes(elem, 7, []byte(text))
	return appendProtoTagBytes(nil, 1, elem)
}

func TestConsecutiveBatchTasksNoSubtitleCrossTalk(t *testing.T) {
	path, _ := filepath.Abs("../../../kamiyadown/bin/ffmpeg.exe")
	t.Setenv("KAMIYADOWN_FFMPEG", path)

	videoBytes, err := os.ReadFile("testdata/video.mp4")
	if err != nil {
		t.Fatal(err)
	}
	audioBytes, err := os.ReadFile("testdata/audio.m4a")
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/media/video.mp4", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "video.mp4", time.Time{}, bytes.NewReader(videoBytes))
	})
	mux.HandleFunc("/media/audio.m4a", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "audio.m4a", time.Time{}, bytes.NewReader(audioBytes))
	})
	mux.HandleFunc("/x/v2/dm/web/view", func(w http.ResponseWriter, r *http.Request) {
		oid := r.URL.Query().Get("oid")
		var cfg []byte
		cfg = appendProtoTagVarint(cfg, 1, 360000)
		cfg = appendProtoTagVarint(cfg, 2, 1)
		var view []byte
		if oid == "1004" {
			view = appendProtoTagVarint(view, 1, 1) // closed danmaku
		} else {
			view = appendProtoTagVarint(view, 1, 0)
		}
		view = appendProtoTagBytes(view, 4, cfg)
		w.Write(view)
	})
	mux.HandleFunc("/x/v2/dm/web/seg.so", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("oid") {
		case "1001":
			w.Write(encodeBatchSegReply(100101, "BATCH_MARKER_ONE"))
		case "1002":
			w.Write(encodeBatchSegReply(100201, "BATCH_MARKER_TWO"))
		default:
			w.WriteHeader(http.StatusNotModified)
		}
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Route all client HTTP calls strictly to our local httptest server (zero external network).
	baseTransport := srv.Client().Transport
	localClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			clone.URL.Scheme = "http"
			clone.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			return baseTransport.RoundTrip(clone)
		}),
	}

	util.CloseDatabase()
	oldWD, _ := os.Getwd()
	dbRoot := t.TempDir()
	_ = os.Chdir(dbRoot)
	t.Cleanup(func() { util.CloseDatabase(); _ = os.Chdir(oldWD) })
	db := util.MustGetDB()
	_, err = db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY,value TEXT);CREATE TABLE log(id INTEGER PRIMARY KEY,content TEXT);CREATE TABLE task(id INTEGER PRIMARY KEY AUTOINCREMENT,bvid TEXT,cid INTEGER,format INTEGER,title TEXT,owner TEXT,cover TEXT,status TEXT,folder TEXT,duration INTEGER,download_type TEXT,create_at TEXT DEFAULT CURRENT_TIMESTAMP,output_ext TEXT DEFAULT '',stream_info TEXT DEFAULT '',error_message TEXT DEFAULT '',include_danmaku INTEGER NOT NULL DEFAULT 0,danmaku_status TEXT NOT NULL DEFAULT '',danmaku_count INTEGER NOT NULL DEFAULT 0,video_width INTEGER NOT NULL DEFAULT 0,video_height INTEGER NOT NULL DEFAULT 0)`)
	if err != nil {
		t.Fatal(err)
	}

	outFolder := filepath.Join(dbRoot, "downloads")
	_ = os.MkdirAll(outFolder, 0755)

	makeTask := func(cid int, ext string, incDM bool) *Task {
		tk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
			Bvid: "BV1GJ411x7h7", Cid: cid, Format: 80, Title: "同标题连播测试", Owner: "Tester",
			Cover: srv.URL + "/cover.jpg", Status: "waiting", Folder: outFolder,
			Audio: srv.URL + "/media/audio.m4a", Video: srv.URL + "/media/video.mp4",
			OutputExt: ext, IncludeDanmaku: incDM, Duration: 1, DownloadType: "merge",
			VideoWidth: 1920, VideoHeight: 1080,
		}}}
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		return tk
	}

	client := &bilibili.BiliClient{HTTPClient: localClient}

	// 1. Task 1: cid=1001 MP4 sidecar -> BATCH_MARKER_ONE
	t1 := makeTask(1001, ".mp4", true)
	if err := t1.execute(db, client); err != nil {
		t.Fatalf("task 1 failed: %v", err)
	}
	b1, err := os.ReadFile(t1.SidecarDanmakuPath())
	if err != nil || !strings.Contains(string(b1), "BATCH_MARKER_ONE") || strings.Contains(string(b1), "BATCH_MARKER_TWO") {
		t.Fatalf("task 1 sidecar cross-talk or missing: err=%v body=%s", err, string(b1))
	}

	// 2. Task 2: cid=1002 MKV embedded -> BATCH_MARKER_TWO
	t2 := makeTask(1002, ".mkv", true)
	if err := t2.execute(db, client); err != nil {
		t.Fatalf("task 2 failed: %v", err)
	}
	ext2, err := util.CommandContext(context.Background(), path, "-nostdin", "-hide_banner", "-loglevel", "error", "-i", t2.FilePath(), "-map", "0:s:0", "-f", "ass", "pipe:1").Output()
	if err != nil || !strings.Contains(string(ext2), "BATCH_MARKER_TWO") || strings.Contains(string(ext2), "BATCH_MARKER_ONE") {
		t.Fatalf("task 2 MKV subtitle cross-talk or missing: err=%v body=%s", err, string(ext2))
	}

	// 3. Task 3: cid=1001 explicit no-danmaku MP4 -> no .ass
	t3 := makeTask(1001, ".mp4", false)
	if err := t3.execute(db, client); err != nil {
		t.Fatalf("task 3 failed: %v", err)
	}
	if _, err := os.Stat(t3.SidecarDanmakuPath()); !os.IsNotExist(err) {
		t.Fatalf("task 3 should not create sidecar .ass")
	}

	// 4. Task 4: cid=1004 closed/empty danmaku with IncludeDanmaku=true -> must fail & leave 0 files for t4
	t4 := makeTask(1004, ".mp4", true)
	if err := t4.execute(db, client); err == nil {
		t.Fatal("task 4 expected error on closed/empty danmaku when IncludeDanmaku=true")
	}
	if _, err := os.Stat(t4.FilePath()); !os.IsNotExist(err) {
		t.Fatal("task 4 failed merge must not leave .mp4")
	}
	if _, err := os.Stat(t4.SidecarDanmakuPath()); !os.IsNotExist(err) {
		t.Fatal("task 4 failed merge must not leave .ass")
	}

	// 5. Task 5: cid=1002 MP4 sidecar -> BATCH_MARKER_TWO only
	t5 := makeTask(1002, ".mp4", true)
	if err := t5.execute(db, client); err != nil {
		t.Fatalf("task 5 failed: %v", err)
	}
	b5, err := os.ReadFile(t5.SidecarDanmakuPath())
	if err != nil || !strings.Contains(string(b5), "BATCH_MARKER_TWO") || strings.Contains(string(b5), "BATCH_MARKER_ONE") {
		t.Fatalf("task 5 sidecar cross-talk: err=%v body=%s", err, string(b5))
	}

	// Verify 0 leftover temp files and Tasks 1-3 remain intact
	entries, _ := os.ReadDir(outFolder)
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".video") || strings.HasSuffix(name, ".audio") || strings.HasSuffix(name, ".danmaku.ass") || strings.HasPrefix(name, ".kamiyadown-") {
			t.Fatalf("leftover temporary file in batch folder: %s", name)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func taskDBExtended(t *testing.T) *sql.DB {
	t.Helper()
	db, err := util.OpenDatabase(filepath.Join(t.TempDir(), "tasks_ext.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := `CREATE TABLE task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT NOT NULL,
		cid INTEGER NOT NULL,
		format INTEGER NOT NULL,
		title TEXT NOT NULL,
		owner TEXT NOT NULL,
		cover TEXT NOT NULL,
		status TEXT NOT NULL,
		folder TEXT NOT NULL,
		duration INTEGER NOT NULL,
		download_type TEXT NOT NULL DEFAULT 'merge',
		output_ext TEXT NOT NULL DEFAULT '',
		stream_info TEXT NOT NULL DEFAULT '',
		error_message TEXT NOT NULL DEFAULT '',
		include_danmaku INTEGER NOT NULL DEFAULT 0,
		danmaku_status TEXT NOT NULL DEFAULT '',
		danmaku_count INTEGER NOT NULL DEFAULT 0,
		video_width INTEGER NOT NULL DEFAULT 0,
		video_height INTEGER NOT NULL DEFAULT 0,
		epid INTEGER NOT NULL DEFAULT 0,
		video_codec TEXT NOT NULL DEFAULT '',
		audio_codec TEXT NOT NULL DEFAULT '',
		retry_of INTEGER NOT NULL DEFAULT 0,
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE field(name TEXT PRIMARY KEY, value TEXT);
	CREATE TABLE log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);`
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestUserCancelPersistsCanceledStatusDistinctFromError(t *testing.T) {
	util.CloseDatabase()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		util.CloseDatabase()
		_ = os.Chdir(oldWd)
	})

	db := util.MustGetDB()
	if _, err := db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY, value TEXT);
		CREATE TABLE log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT, bvid TEXT NOT NULL, cid INTEGER NOT NULL, format INTEGER NOT NULL,
			title TEXT NOT NULL, owner TEXT NOT NULL, cover TEXT NOT NULL, status TEXT NOT NULL, folder TEXT NOT NULL,
			duration INTEGER NOT NULL, download_type TEXT NOT NULL DEFAULT 'merge', output_ext TEXT NOT NULL DEFAULT '',
			stream_info TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', include_danmaku INTEGER NOT NULL DEFAULT 0,
			danmaku_status TEXT NOT NULL DEFAULT '', danmaku_count INTEGER NOT NULL DEFAULT 0, video_width INTEGER NOT NULL DEFAULT 0,
			video_height INTEGER NOT NULL DEFAULT 0, epid INTEGER NOT NULL DEFAULT 0, video_codec TEXT NOT NULL DEFAULT '',
			audio_codec TEXT NOT NULL DEFAULT '', retry_of INTEGER NOT NULL DEFAULT 0, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO field(name, value) VALUES('sessdata', 'fixture')`); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{}, 1)
	stallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Length", "1024")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer stallSrv.Close()

	outDir := filepath.Join(root, "out")
	_ = os.MkdirAll(outDir, 0755)
	tkCancel := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 501, Format: 80, Title: "cancel-me", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: outDir, Duration: 1, DownloadType: "audio", Audio: stallSrv.URL,
	}}}
	if err := tkCancel.Create(db); err != nil {
		t.Fatal(err)
	}
	doneCancel := make(chan struct{})
	go func() {
		defer close(doneCancel)
		tkCancel.Start()
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("stalled server was never reached")
	}
	// Wait until running status is visible before canceling
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tkCancel.Snapshot().Status == "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !Cancel(tkCancel.ID) {
		t.Fatal("Cancel returned false for active task")
	}
	select {
	case <-doneCancel:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled task did not exit in time")
	}
	gotCancel, err := GetTask(db, int(tkCancel.ID))
	if err != nil {
		t.Fatal(err)
	}
	if gotCancel.Status != "canceled" {
		t.Fatalf("expected canceled status, got %q", gotCancel.Status)
	}

	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()
	tkErr := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 502, Format: 80, Title: "fail-me", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: outDir, Duration: 1, DownloadType: "audio", Audio: failSrv.URL,
	}}}
	if err := tkErr.Create(db); err != nil {
		t.Fatal(err)
	}
	tkErr.Start()
	gotErr, err := GetTask(db, int(tkErr.ID))
	if err != nil {
		t.Fatal(err)
	}
	if gotErr.Status != "error" {
		t.Fatalf("expected error status on 503 failure, got %q", gotErr.Status)
	}
}

func TestRetryMetadataRoundTripAndLegacyFallback(t *testing.T) {
	extDB := taskDBExtended(t)
	tk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 601, Format: 120, Title: "ext-roundtrip", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "error", Folder: t.TempDir(), Duration: 60,
		DownloadType: "merge", OutputExt: ".mkv", IncludeDanmaku: true,
		Epid: 7788, VideoCodec: "avc1.640032", AudioCodec: "ec-3", RetryOf: 42,
	}}}
	if err := tk.Create(extDB); err != nil {
		t.Fatal(err)
	}
	got, err := GetTask(extDB, int(tk.ID))
	if err != nil {
		t.Fatal(err)
	}
	if got.Epid != 7788 || got.VideoCodec != "avc1.640032" || got.AudioCodec != "ec-3" || got.RetryOf != 42 {
		t.Fatalf("extended metadata mismatch: %+v", got)
	}
	list, err := GetTaskList(extDB, 0, 20)
	if err != nil || len(list) != 1 || list[0].RetryOf != 42 {
		t.Fatalf("GetTaskList extended mismatch: err=%v list=%+v", err, list)
	}

	legacyDB := taskDB(t)
	leg := newTestTask(t)
	leg.Epid = 99
	leg.RetryOf = 10
	if err := leg.Create(legacyDB); err != nil {
		t.Fatalf("legacy insert failed: %v", err)
	}
	gotLeg, err := GetTask(legacyDB, int(leg.ID))
	if err != nil || gotLeg.Bvid != leg.Bvid {
		t.Fatalf("legacy GetTask failed: err=%v got=%+v", err, gotLeg)
	}
}

func TestCheckRetryAllowedAndEndToEndSyntheticRetry(t *testing.T) {
	ffmpegPath := resolveTestFFmpeg(t)
	t.Setenv("KAMIYADOWN_FFMPEG", ffmpegPath)

	db := taskDBExtended(t)
	outDir := t.TempDir()
	videoBytes, err := os.ReadFile("testdata/video.mp4")
	if err != nil {
		t.Fatal(err)
	}
	audioBytes, err := os.ReadFile("testdata/audio.m4a")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate initial failure (503) followed by healthy synthetic media retry -> done
	var failFirst atomic.Bool
	failFirst.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failFirst.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/video":
			w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
			w.Write(videoBytes)
		case "/audio":
			w.Header().Set("Content-Length", strconv.Itoa(len(audioBytes)))
			w.Write(audioBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	orig := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 701, Format: 80, Title: "e2e-retry", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: outDir, Duration: 1,
		DownloadType: "merge", OutputExt: ".mp4", Video: srv.URL + "/video", Audio: srv.URL + "/audio",
	}}}
	if err := orig.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := orig.execute(db, &bilibili.BiliClient{}); err == nil {
		t.Fatal("expected initial 503 failure")
	}
	if err := orig.UpdateStatus(db, "error", errors.New("503")); err != nil {
		t.Fatal(err)
	}

	// Non-error statuses cannot be retried
	doneTk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 702, Format: 80, Title: "done", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: outDir, Duration: 1, DownloadType: "merge",
	}}}
	canceledTk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 703, Format: 80, Title: "canceled", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "canceled", Folder: outDir, Duration: 1, DownloadType: "merge",
	}}}
	_ = doneTk.Create(db)
	_ = canceledTk.Create(db)

	if res, err := CheckRetryAllowed(db, TaskInDB{TaskInitOption: TaskInitOption{Bvid: "BV1KX4y1V7sA", Cid: 702, Format: 80, DownloadType: "merge", RetryOf: doneTk.ID}}); err != nil || res != RetrySkipNonError {
		t.Fatalf("expected RetrySkipNonError for done task, got res=%v err=%v", res, err)
	}
	if res, err := CheckRetryAllowed(db, TaskInDB{TaskInitOption: TaskInitOption{Bvid: "BV1KX4y1V7sA", Cid: 703, Format: 80, DownloadType: "merge", RetryOf: canceledTk.ID}}); err != nil || res != RetrySkipNonError {
		t.Fatalf("expected RetrySkipNonError for canceled task, got res=%v err=%v", res, err)
	}

	retryOpt := orig.TaskInDB
	retryOpt.ID = 0
	retryOpt.Status = "waiting"
	retryOpt.RetryOf = orig.ID
	if res, err := CheckRetryAllowed(db, retryOpt); err != nil || res != RetryAllowed {
		t.Fatalf("expected RetryAllowed for failed task, got res=%v err=%v", res, err)
	}

	failFirst.Store(false)
	retryTask := &Task{TaskInDB: retryOpt}
	if err := retryTask.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := retryTask.execute(db, &bilibili.BiliClient{}); err != nil {
		t.Fatalf("retry execute failed: %v", err)
	}
	gotRetry, err := GetTask(db, int(retryTask.ID))
	if err != nil || gotRetry.Status != "done" || gotRetry.RetryOf != orig.ID {
		t.Fatalf("expected done retried task, got err=%v task=%+v", err, gotRetry)
	}
	if _, err := os.Stat(retryTask.FilePath()); err != nil {
		t.Fatalf("expected merged output file at %s: %v", retryTask.FilePath(), err)
	}
	// Duplicate retry of same orig.ID must now be rejected
	if res, err := CheckRetryAllowed(db, retryOpt); err != nil || res != RetrySkipDuplicate {
		t.Fatalf("expected RetrySkipDuplicate after retry created, got res=%v err=%v", res, err)
	}
	// Detailed retry check must point at exact child ID & status
	detail, err := CheckRetryDetail(db, retryOpt, "", false)
	if err != nil || detail.Result != RetrySkipDuplicate || detail.Reason != "existing_retry" || detail.TargetTaskID != retryTask.ID || detail.TargetStatus != "done" {
		t.Fatalf("unexpected existing_retry detail: err=%v detail=%+v", err, detail)
	}
	// Cross-session owner mismatch must not leak other session's task
	otherDetail, err := CheckRetryDetail(db, retryOpt, "sess-other", true)
	if err != nil || otherDetail.Result != RetrySkipNonError || otherDetail.Reason != "owner_mismatch" || otherDetail.TargetTaskID != 0 {
		t.Fatalf("expected owner_mismatch without targetTaskId, got err=%v detail=%+v", err, otherDetail)
	}
	// ApplyRetryFollowups annotates failed parent strictly for matching owner
	origCopy := orig.TaskInDB
	origCopy.Status = "error"
	list := []TaskInDB{origCopy}
	ApplyRetryFollowups(db, list, "sess-other", true)
	if list[0].RetryChildID != 0 {
		t.Fatalf("cross-session ApplyRetryFollowups leaked child ID %d", list[0].RetryChildID)
	}
	ApplyRetryFollowups(db, list, "", false)
	if list[0].RetryChildID != retryTask.ID || list[0].RetryChildStatus != "done" {
		t.Fatalf("expected RetryChildID=%d done, got %d %s", retryTask.ID, list[0].RetryChildID, list[0].RetryChildStatus)
	}
}
