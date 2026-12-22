package task

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMultiTrackMKVEndToEndFFprobeAndStreamHash(t *testing.T) {
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not available")
	}

	tmp := t.TempDir()
	v720 := filepath.Join(tmp, "v720.mp4")
	v360 := filepath.Join(tmp, "v360.mp4")
	aChi := filepath.Join(tmp, "achi.m4a")
	aEng := filepath.Join(tmp, "aeng.m4a")

	runFF := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v failed: %v %s", args, err, string(out))
		}
	}
	runFF("-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=24:duration=2", "-c:v", "libx264", "-preset", "ultrafast", "-f", "mp4", v720)
	runFF("-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24:duration=2", "-c:v", "libx264", "-preset", "ultrafast", "-f", "mp4", v360)
	runFF("-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2", "-c:a", "aac", "-b:a", "128k", "-f", "mp4", aChi)
	runFF("-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000:duration=2", "-c:a", "aac", "-b:a", "128k", "-f", "mp4", aEng)

	v720Bytes, _ := os.ReadFile(v720)
	v360Bytes, _ := os.ReadFile(v360)
	aChiBytes, _ := os.ReadFile(aChi)
	aEngBytes, _ := os.ReadFile(aEng)
	subChiSRT := []byte("1\n00:00:00,200 --> 00:00:01,500\n你好，多轨 MKV 中文字幕\n\n")
	subEngBCC := []byte(`{"body":[{"from":0.3,"to":1.6,"content":"Hello multi-track MKV English subtitle"}]}`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data []byte
		switch r.URL.Path {
		case "/v720.mp4":
			data = v720Bytes
		case "/v360.mp4":
			data = v360Bytes
		case "/achi.m4a":
			data = aChiBytes
		case "/aeng.m4a":
			data = aEngBytes
		case "/sub_chi.srt":
			data = subChiSRT
		case "/sub_eng.bcc":
			data = subEngBCC
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	dbPath := filepath.Join(tmp, "mt.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT, status TEXT, folder TEXT,
		duration INTEGER, download_type TEXT, output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '',
		error_message TEXT DEFAULT '', include_danmaku INTEGER DEFAULT 0, danmaku_status TEXT DEFAULT '',
		danmaku_count INTEGER DEFAULT 0, video_width INTEGER DEFAULT 0, video_height INTEGER DEFAULT 0,
		epid INTEGER DEFAULT 0, video_codec TEXT DEFAULT '', audio_codec TEXT DEFAULT '', retry_of INTEGER DEFAULT 0,
		delivery_mode TEXT DEFAULT '', stage_status TEXT DEFAULT '', stage_expires_at TEXT DEFAULT '', stage_bytes INTEGER DEFAULT 0,
		owner_session TEXT DEFAULT '', stage_space_status TEXT DEFAULT '', stage_size_basis TEXT DEFAULT '',
		stage_required_bytes INTEGER DEFAULT 0, queue_priority INTEGER DEFAULT 0, multi_track_json TEXT DEFAULT '',
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(tmp, "out")
	_ = os.MkdirAll(outDir, 0755)
	tk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 9601, Format: 80, Title: "multitrack-fixture", Owner: "fixture-up",
		Cover: "https://example.com/cover.jpg", Status: "waiting", Folder: outDir, Duration: 2,
		DownloadType: "merge", OutputExt: ".mkv", DeliveryMode: "staged",
		MultiTrack: &MultiTrackSpec{Tracks: []TrackSpec{
			{Key: "v720", Kind: "video", URL: srv.URL + "/v720.mp4", Width: 1280, Height: 720, Title: "720P H264", Default: true},
			{Key: "v360", Kind: "video", URL: srv.URL + "/v360.mp4", Width: 640, Height: 360, Title: "360P H264", Default: false},
			{Key: "achi", Kind: "audio", URL: srv.URL + "/achi.m4a", Language: "zh-CN", Title: "中文音轨", Default: true},
			{Key: "aeng", Kind: "audio", URL: srv.URL + "/aeng.m4a", Language: "en-US", Title: "English Audio", Default: false},
			{Key: "schi", Kind: "subtitle", URL: srv.URL + "/sub_chi.srt", Language: "zh-CN", Title: "简体中文", SubFormat: "srt", Default: true},
			{Key: "seng", Kind: "subtitle", URL: srv.URL + "/sub_eng.bcc", Language: "en", Title: "English", SubFormat: "bcc", Default: false},
		}},
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := tk.execute(db, &bilibili.BiliClient{}); err != nil {
		t.Fatalf("executeMultiTrack failed: %v", err)
	}
	gotDB, err := GetTask(db, int(tk.ID))
	if err != nil || gotDB.Status != "done" || gotDB.StageStatus != "ready" || gotDB.MultiTrack == nil || len(gotDB.MultiTrack.Tracks) != 6 {
		t.Fatalf("unexpected persisted task: err=%v task=%+v", err, gotDB)
	}

	outMKV := tk.FilePath()
	probeRaw, err := exec.Command(ffprobe, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", outMKV).Output()
	if err != nil {
		t.Fatalf("ffprobe failed: %v", err)
	}
	var probe struct {
		Streams []struct {
			CodecType   string            `json:"codec_type"`
			CodecName   string            `json:"codec_name"`
			Width       int               `json:"width"`
			Height      int               `json:"height"`
			Disposition map[string]int    `json:"disposition"`
			Tags        map[string]string `json:"tags"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(probeRaw, &probe); err != nil {
		t.Fatal(err)
	}
	if len(probe.Streams) != 6 {
		t.Fatalf("expected 6 independent streams (2V+2A+2S), got %d: %s", len(probe.Streams), string(probeRaw))
	}
	var vCount, aCount, sCount int
	var got720Def, got360NonDef, gotChiADef, gotEngANonDef, gotChiSDef, gotEngSNonDef bool
	for _, st := range probe.Streams {
		def := st.Disposition["default"] == 1
		switch st.CodecType {
		case "video":
			vCount++
			if st.Width == 1280 && st.Height == 720 && def {
				got720Def = true
			}
			if st.Width == 640 && st.Height == 360 && !def {
				got360NonDef = true
			}
		case "audio":
			aCount++
			if st.Tags["language"] == "chi" && def {
				gotChiADef = true
			}
			if st.Tags["language"] == "eng" && !def {
				gotEngANonDef = true
			}
		case "subtitle":
			sCount++
			if st.Tags["language"] == "chi" && def {
				gotChiSDef = true
			}
			if st.Tags["language"] == "eng" && !def {
				gotEngSNonDef = true
			}
		}
	}
	if vCount != 2 || aCount != 2 || sCount != 2 || !got720Def || !got360NonDef || !gotChiADef || !gotEngANonDef || !gotChiSDef || !gotEngSNonDef {
		t.Fatalf("stream layout/flags mismatch: v=%d a=%d s=%d flags=%v/%v/%v/%v/%v/%v json=%s",
			vCount, aCount, sCount, got720Def, got360NonDef, gotChiADef, gotEngANonDef, gotChiSDef, gotEngSNonDef, string(probeRaw))
	}

	// Verify lossless stream-copy packet payload SHA-256 matches original sources!
	hashStream := func(file, spec string) string {
		t.Helper()
		out, err := exec.Command(ffmpeg, "-v", "error", "-i", file, "-map", spec, "-c", "copy", "-f", "streamhash", "-hash", "sha256", "-").Output()
		if err != nil {
			t.Fatalf("streamhash %s %s failed: %v", file, spec, err)
		}
		parts := strings.SplitN(strings.TrimSpace(string(out)), "=", 2)
		if len(parts) != 2 {
			t.Fatalf("unexpected streamhash output: %s", string(out))
		}
		return parts[1]
	}
	if hashStream(v720, "0:v:0") != hashStream(outMKV, "0:v:0") {
		t.Fatal("video 720p stream-copy hash mismatch")
	}
	if hashStream(v360, "0:v:0") != hashStream(outMKV, "0:v:1") {
		t.Fatal("video 360p stream-copy hash mismatch")
	}
	if hashStream(aChi, "0:a:0") != hashStream(outMKV, "0:a:0") {
		t.Fatal("audio chi stream-copy hash mismatch")
	}
	if hashStream(aEng, "0:a:0") != hashStream(outMKV, "0:a:1") {
		t.Fatal("audio eng stream-copy hash mismatch")
	}

	// Verify non-MKV container rejected cleanly and existing file not overwritten
	if err := tk.MergeMultiTrackMKV(filepath.Join(tmp, "bad.mp4"), []downloadedTrack{{path: v720}}, nil, nil, ""); err == nil {
		t.Fatal("expected MP4 container rejection")
	}
	sentinel := []byte("keep-original-mkv")
	existing := filepath.Join(tmp, "exist.mkv")
	_ = os.WriteFile(existing, sentinel, 0644)
	if err := tk.MergeMultiTrackMKV(existing, []downloadedTrack{{path: v720}}, nil, nil, ""); err == nil {
		t.Fatal("expected no-overwrite error")
	}
	if after, _ := os.ReadFile(existing); !bytes.Equal(after, sentinel) {
		t.Fatal("existing MKV was overwritten")
	}
}
