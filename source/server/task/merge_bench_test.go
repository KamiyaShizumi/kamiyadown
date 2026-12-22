package task

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func readMP4TopLevelAtoms(t *testing.T, path string) map[string]int64 {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	atoms := map[string]int64{}
	var pos int64
	hdr := make([]byte, 16)
	for pos < info.Size() {
		if _, err := f.ReadAt(hdr[:8], pos); err != nil {
			break
		}
		sz := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		if sz == 1 {
			if _, err := f.ReadAt(hdr[8:16], pos+8); err != nil {
				break
			}
			sz = int64(binary.BigEndian.Uint64(hdr[8:16]))
		} else if sz == 0 {
			sz = info.Size() - pos
		}
		if sz < 8 {
			break
		}
		if _, exists := atoms[typ]; !exists {
			atoms[typ] = pos
		}
		pos += sz
	}
	return atoms
}

func streamPacketHashes(t *testing.T, ffmpeg, path string) string {
	t.Helper()
	cmd := exec.Command(ffmpeg, "-v", "error", "-i", path, "-map", "0", "-c", "copy", "-f", "streamhash", "-hash", "sha256", "-")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("streamhash failed for %s: %v", path, err)
	}
	return strings.TrimSpace(string(out))
}

func TestMP4MoovReservationBudgetBounds(t *testing.T) {
	if got := estimateMP4MoovReservation(0, 60); got != 0 {
		t.Fatalf("unknown size must return 0, got %d", got)
	}
	if got := estimateMP4MoovReservation(1024*1024, 20); got != 0 {
		t.Fatalf("small file < 2 MiB must return 0, got %d", got)
	}
	if got := estimateMP4MoovReservation(10*1024*1024, 20); got <= 0 || got > (10*1024*1024)/100 {
		t.Fatalf("10 MiB file reservation out of bounds: %d", got)
	}
	if got := estimateMP4MoovReservation(1024*1024*1024, 7200); got > maxMoovReservationBytes {
		t.Fatalf("large file exceeded 4 MiB absolute cap: %d", got)
	}
}

func TestMP4MergeMoovSizeInterleavedBenchmarkAndFFprobeEquivalence(t *testing.T) {
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not available")
	}

	tmp := t.TempDir()
	vIn := filepath.Join(tmp, "in.video")
	aIn := filepath.Join(tmp, "in.audio")
	if out, err := exec.Command(ffmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30:duration=20",
		"-c:v", "libx264", "-preset", "ultrafast", "-b:v", "4000k", "-maxrate", "4000k", "-bufsize", "8000k",
		"-f", "mp4", vIn).CombinedOutput(); err != nil {
		t.Fatalf("generate video fixture failed: %v %s", err, string(out))
	}
	if out, err := exec.Command(ffmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=20",
		"-c:a", "aac", "-b:a", "192k", "-f", "mp4", aIn).CombinedOutput(); err != nil {
		t.Fatalf("generate audio fixture failed: %v %s", err, string(out))
	}

	inputSum := sumInputFileBytes([]string{vIn, aIn})
	reserve := estimateMP4MoovReservation(inputSum, 20)
	tk := newTestTask(t)
	tk.Duration = 20
	tk.Bvid = "BV1BENCH0001"
	tk.Owner = "fixture-up"

	// Warm-up run for both modes
	forceMP4FaststartForTest.Store(true)
	_ = tk.MergeMediaWithDanmaku(filepath.Join(tmp, "warm_fs.mp4"), "", vIn, aIn)
	forceMP4FaststartForTest.Store(false)
	_ = tk.MergeMediaWithDanmaku(filepath.Join(tmp, "warm_mv.mp4"), "", vIn, aIn)
	defer forceMP4FaststartForTest.Store(false)

	const rounds = 7
	fsDurs := make([]float64, 0, rounds)
	mvDurs := make([]float64, 0, rounds)
	var lastFS, lastMV string
	for i := 0; i < rounds; i++ {
		lastFS = filepath.Join(tmp, "fs_"+string(rune('0'+i))+".mp4")
		forceMP4FaststartForTest.Store(true)
		s := time.Now()
		if err := tk.MergeMediaWithDanmaku(lastFS, "", vIn, aIn); err != nil {
			t.Fatalf("baseline faststart merge failed: %v", err)
		}
		fsDurs = append(fsDurs, float64(time.Since(s).Microseconds())/1000.0)

		lastMV = filepath.Join(tmp, "mv_"+string(rune('0'+i))+".mp4")
		forceMP4FaststartForTest.Store(false)
		s = time.Now()
		if err := tk.MergeMediaWithDanmaku(lastMV, "", vIn, aIn); err != nil {
			t.Fatalf("candidate moov_size merge failed: %v", err)
		}
		mvDurs = append(mvDurs, float64(time.Since(s).Microseconds())/1000.0)
	}

	sort.Float64s(fsDurs)
	sort.Float64s(mvDurs)
	fsMed := fsDurs[rounds/2]
	mvMed := mvDurs[rounds/2]
	fsInfo, _ := os.Stat(lastFS)
	mvInfo, _ := os.Stat(lastMV)
	padBytes := mvInfo.Size() - fsInfo.Size()
	padPct := float64(padBytes) / float64(fsInfo.Size()) * 100

	t.Logf("MERGE_BENCH input=%d B reserve=%d B | faststart_med=%.1f ms (min=%.1f max=%.1f) size=%d B | moov_size_med=%.1f ms (min=%.1f max=%.1f) size=%d B | pad=%+d B (%.3f%%)",
		inputSum, reserve, fsMed, fsDurs[0], fsDurs[rounds-1], fsInfo.Size(),
		mvMed, mvDurs[0], mvDurs[rounds-1], mvInfo.Size(), padBytes, padPct)

	// Verify progressive playback layout: moov atom strictly before mdat in both!
	fsAtoms := readMP4TopLevelAtoms(t, lastFS)
	mvAtoms := readMP4TopLevelAtoms(t, lastMV)
	if !(fsAtoms["moov"] > 0 && fsAtoms["mdat"] > fsAtoms["moov"]) {
		t.Fatalf("baseline moov not before mdat: %+v", fsAtoms)
	}
	if !(mvAtoms["moov"] > 0 && mvAtoms["mdat"] > mvAtoms["moov"]) {
		t.Fatalf("candidate moov not before mdat: %+v", mvAtoms)
	}
	t.Logf("ATOMS baseline moov@%d mdat@%d | candidate moov@%d mdat@%d", fsAtoms["moov"], fsAtoms["mdat"], mvAtoms["moov"], mvAtoms["mdat"])

	// Verify identical per-stream packet payload SHA-256
	hFS := streamPacketHashes(t, ffmpeg, lastFS)
	hMV := streamPacketHashes(t, ffmpeg, lastMV)
	if hFS != hMV {
		t.Fatalf("packet payload SHA-256 mismatch:\nbaseline:\n%s\ncandidate:\n%s", hFS, hMV)
	}

	// Verify metadata & stream timing equivalence via ffprobe
	probeJSON := func(p string) map[string]any {
		out, err := exec.Command(ffprobe, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", p).Output()
		if err != nil {
			t.Fatalf("ffprobe failed: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	pFS := probeJSON(lastFS)
	pMV := probeJSON(lastMV)
	fsStreams := pFS["streams"].([]any)
	mvStreams := pMV["streams"].([]any)
	if len(fsStreams) != 2 || len(mvStreams) != 2 {
		t.Fatalf("expected 2 streams in both outputs, got fs=%d mv=%d", len(fsStreams), len(mvStreams))
	}
	for i := 0; i < 2; i++ {
		s1 := fsStreams[i].(map[string]any)
		s2 := mvStreams[i].(map[string]any)
		for _, k := range []string{"codec_type", "codec_name", "width", "height", "sample_rate", "channels", "start_time"} {
			if s1[k] != s2[k] {
				t.Fatalf("stream %d mismatch field %s: fs=%v mv=%v", i, k, s1[k], s2[k])
			}
		}
	}
	mvTags := pMV["format"].(map[string]any)["tags"].(map[string]any)
	if mvTags["description"] != "BV1BENCH0001" || mvTags["artist"] != "fixture-up" {
		t.Fatalf("metadata tags mismatch: %+v", mvTags)
	}
}

func TestMP4MoovSizeFallbackAndSafety(t *testing.T) {
	if _, err := util.GetFFmpegPath(); err != nil {
		t.Skip("ffmpeg not available")
	}
	videoBytes, err := os.ReadFile(filepath.Join("testdata", "video.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	inPath := filepath.Join(tmp, "in.video")
	if err := os.WriteFile(inPath, videoBytes, 0644); err != nil {
		t.Fatal(err)
	}

	// Force tiny moov_size=128 to trigger real FFmpeg failure + automatic +faststart fallback
	testMP4MoovReserveOverride.Store(128)
	defer testMP4MoovReserveOverride.Store(0)

	tk := newTestTask(t)
	tk.Duration = 1
	outPath := filepath.Join(tmp, "fallback.mp4")
	if err := tk.MergeMediaWithDanmaku(outPath, "", inPath); err != nil {
		t.Fatalf("expected automatic +faststart fallback to succeed, got: %v", err)
	}
	atoms := readMP4TopLevelAtoms(t, outPath)
	if !(atoms["moov"] > 0 && atoms["mdat"] > atoms["moov"]) {
		t.Fatalf("fallback output missing moov-before-mdat: %+v", atoms)
	}

	// Existing target must NOT be overwritten
	sentinel := []byte("keep-existing")
	existPath := filepath.Join(tmp, "exist.mp4")
	_ = os.WriteFile(existPath, sentinel, 0644)
	if err := tk.MergeMediaWithDanmaku(existPath, "", inPath); err == nil {
		t.Fatal("expected error refusing to overwrite existing target")
	}
	got, _ := os.ReadFile(existPath)
	if !bytes.Equal(got, sentinel) {
		t.Fatal("existing target file was modified")
	}
}

func TestPublicW3CSintelRangeValidation(t *testing.T) {
	if os.Getenv("KAMIYADOWN_RUN_PUBLIC_W3C_TEST") != "1" {
		t.Skip("public W3C validation skipped (set KAMIYADOWN_RUN_PUBLIC_W3C_TEST=1)")
	}
	const targetURL = "https://media.w3.org/2010/05/sintel/trailer.mp4"
	const maxBytes int64 = 10 * 1024 * 1024

	run := func(threads int) (hash string, size int64, chunksTotal int, elapsed time.Duration) {
		t.Helper()
		tk := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{targetURL}, tk, "video", DownloadOptions{
			Threads:      threads,
			MaxFileBytes: maxBytes,
		})
		elapsed = time.Since(start)
		if err != nil {
			t.Fatalf("W3C threads=%d failed: %v", threads, err)
		}
		p := filepath.Join(tk.Folder, "1.video")
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		snap := tk.Snapshot()
		ct := 0
		if snap.VideoTrack != nil {
			ct = snap.VideoTrack.ChunksTotal
		}
		return sha256Hex(data), int64(len(data)), ct, elapsed
	}

	h1, sz1, ct1, d1 := run(1)
	h4, sz4, ct4, d4 := run(4)
	t.Logf("W3C_PUBLIC threads=1 size=%d B chunks=%d elapsed=%dms throughput=%.2f MiB/s sha256=%s",
		sz1, ct1, d1.Milliseconds(), (float64(sz1)/(1024*1024))/d1.Seconds(), h1)
	t.Logf("W3C_PUBLIC threads=4 size=%d B chunks=%d elapsed=%dms throughput=%.2f MiB/s sha256=%s",
		sz4, ct4, d4.Milliseconds(), (float64(sz4)/(1024*1024))/d4.Seconds(), h4)
	if h1 != h4 || sz1 != sz4 {
		t.Fatalf("W3C hash/size mismatch between 普通(1) and 快(4): %s/%d vs %s/%d", h1, sz1, h4, sz4)
	}
	_ = io.Discard
}
