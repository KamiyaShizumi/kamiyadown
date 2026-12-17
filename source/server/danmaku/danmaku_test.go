package danmaku

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendTagBytes(dst []byte, fieldNum uint64, val []byte) []byte {
	dst = appendVarint(dst, (fieldNum<<3)|2)
	dst = appendVarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func appendTagVarint(dst []byte, fieldNum uint64, val uint64) []byte {
	dst = appendVarint(dst, fieldNum<<3)
	return appendVarint(dst, val)
}

func encodeTestElem(e Elem) []byte {
	var b []byte
	if e.ID != 0 {
		b = appendTagVarint(b, 1, uint64(e.ID))
	}
	b = appendTagVarint(b, 2, uint64(e.Progress))
	b = appendTagVarint(b, 3, uint64(e.Mode))
	if e.FontSize != 0 {
		b = appendTagVarint(b, 4, uint64(e.FontSize))
	}
	if e.Color != 0 {
		b = appendTagVarint(b, 5, uint64(e.Color))
	}
	if e.Content != "" {
		b = appendTagBytes(b, 7, []byte(e.Content))
	}
	if e.CTime != 0 {
		b = appendTagVarint(b, 8, uint64(e.CTime))
	}
	return b
}

func TestProtoDecodeWebViewAndSegGzip(t *testing.T) {
	var cfg []byte
	cfg = appendTagVarint(cfg, 1, 360000)
	cfg = appendTagVarint(cfg, 2, 3)
	var view []byte
	view = appendTagVarint(view, 1, 0)
	view = appendTagBytes(view, 4, cfg)
	view = appendTagBytes(view, 6, []byte("https://i0.hdslb.com/bfs/dm/test.bin"))
	view = appendTagVarint(view, 8, 42)

	meta, err := DecodeWebViewReply(view)
	if err != nil {
		t.Fatal(err)
	}
	if meta.TotalSegs != 3 || meta.PageSizeMs != 360000 || len(meta.SpecialDMs) != 1 || meta.Count != 42 {
		t.Fatalf("unexpected view meta: %+v", meta)
	}

	var seg []byte
	seg = appendTagBytes(seg, 1, encodeTestElem(Elem{ID: 1001, Progress: 1500, Mode: 1, FontSize: 25, Color: 0xFF0000, Content: "hello"}))
	seg = appendTagBytes(seg, 1, encodeTestElem(Elem{ID: 1002, Progress: 3000, Mode: 7, FontSize: 36, Color: 0xFFFFFF, Content: `[0.1,0.2,"1-1",3,"adv"]`}))

	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	zw.Write(seg)
	zw.Close()

	elems, state, err := DecodeSegReply(gzBuf.Bytes())
	if err != nil || state != 0 {
		t.Fatalf("DecodeSegReply failed: %v state=%d", err, state)
	}
	if len(elems) != 2 || elems[0].ID != 1001 || elems[0].Content != "hello" || elems[1].Mode != 7 {
		t.Fatalf("unexpected elems: %+v", elems)
	}
	_ = binary.LittleEndian
}

func TestConvertNormalCollisionAndArea(t *testing.T) {
	elems := make([]Elem, 0, 30)
	for i := 0; i < 30; i++ {
		elems = append(elems, Elem{
			ID:       int64(i + 1),
			Progress: 1000,
			Mode:     1,
			FontSize: 25,
			Color:    0xFFFFFF,
			Content:  "测试滚动弹幕",
		})
	}
	cfg := DefaultStyleConfig()
	cfg.AreaRatio = 0.25 // ~6 tracks at 1080p
	cfg.OverlapMode = "smart"
	ass, stats := ConvertToASS(elems, 1920, 1080, cfg)
	if stats.DroppedCount == 0 || stats.RenderedCount >= 30 {
		t.Fatalf("expected smart overlap dropping when area is 0.25, got %+v", stats)
	}
	if !strings.Contains(ass, "PlayResX: 1920") || !strings.Contains(ass, "PlayResY: 1080") {
		t.Fatalf("missing PlayRes in ASS header")
	}

	cfg.OverlapMode = "overlap"
	_, overlapStats := ConvertToASS(elems, 1920, 1080, cfg)
	if overlapStats.DroppedCount != 0 || overlapStats.RenderedCount != 30 {
		t.Fatalf("expected overlap mode to keep all 30 items, got %+v", overlapStats)
	}
}

func TestConvertMode7Advanced(t *testing.T) {
	elems := []Elem{
		{
			ID:       1,
			Progress: 18634,
			Mode:     7,
			FontSize: 28,
			Color:    9033215,
			Content:  `["0.05","0.1","1-0","4.07","我们从陌生到相爱",15,0,"0.5","0.2",2000,100,1,"宋体",true]`,
		},
		{
			ID:       2,
			Progress: 20000,
			Mode:     7,
			FontSize: 30,
			Color:    0xFFFFFF,
			Content:  `[0.1,0.1,"1-1",3,"曲线路径",0,0,0.8,0.8,0,0,0,"SimHei",false,"M0.1,0.1 C0.3,0.5 0.6,0.2 0.8,0.8"]`,
		},
		{
			ID:       3,
			Progress: 21000,
			Mode:     7,
			FontSize: 25,
			Color:    0xFFFFFF,
			Content:  `not-valid-json`,
		},
	}
	ass, stats := ConvertToASS(elems, 1920, 1080, DefaultStyleConfig())
	if stats.Mode7Count != 2 || stats.SkippedCount != 1 {
		t.Fatalf("unexpected mode7 stats: %+v", stats)
	}
	if !strings.Contains(ass, `\frz-15`) || !strings.Contains(ass, `\move(96,108,960,216,100,2100)`) {
		t.Fatalf("expected Mode7 rotation & move tags in ASS:\n%s", ass)
	}
	if strings.Count(ass, "曲线路径") < 5 {
		t.Fatalf("expected SVG path to emit multiple piecewise moves, got:\n%s", ass)
	}
}

func TestConvertMode9BASAndSkipMode8(t *testing.T) {
	basText := `
def text t1_1 {
    content = "察觉到的时候　时光已经过去"
    fontSize = 16
    fontFamily = "微软雅黑"
    x = 91%
    y = 85.5%
    alpha = 0
    color = 0x000000
    bold = 1
    strokeWidth = 1
    strokeColor = 0xffffff
    anchorX = 1
    anchorY = 0
}
set t1_1 {alpha = 1} 3700ms
then set t1_1 {alpha = 0} 3700ms
`
	basPath := `
def path p1 {
    d = "M 10 10 L 100 10 L 100 100 Z"
    x = 50%
    y = 50%
    scale = 2
    fillColor = 0x00a1d6
    borderWidth = 1
    borderColor = 0xffffff
}
`
	elems := []Elem{
		{ID: 1, Progress: 0, Mode: 9, Content: basText},
		{ID: 2, Progress: 5000, Mode: 9, Content: basPath},
		{ID: 3, Progress: 40922, Mode: 8, Content: `trace("bye bye");`},
	}
	ass, stats := ConvertToASS(elems, 1920, 1080, DefaultStyleConfig())
	if stats.Mode9Count != 2 || stats.SkippedCount != 1 {
		t.Fatalf("unexpected BAS stats: %+v", stats)
	}
	if !strings.Contains(ass, `\an9`) || !strings.Contains(ass, "察觉到的时候") || !strings.Contains(ass, `\p1`) {
		t.Fatalf("expected BAS text & path ASS output, got:\n%s", ass)
	}
}

type rewriteTransport struct {
	base   *url.URL
	target http.RoundTripper
}

func (r *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = r.base.Scheme
	clone.URL.Host = r.base.Host
	return r.target.RoundTrip(clone)
}

func TestFetchAllHandles304AndSpecialDMs(t *testing.T) {
	mux := http.NewServeMux()
	var gotPID string
	mux.HandleFunc("/x/v2/dm/web/view", func(w http.ResponseWriter, r *http.Request) {
		gotPID = r.URL.Query().Get("pid")
		var cfg []byte
		cfg = appendTagVarint(cfg, 1, 360000)
		cfg = appendTagVarint(cfg, 2, 2)
		var view []byte
		view = appendTagVarint(view, 1, 0)
		view = appendTagBytes(view, 4, cfg)
		view = appendTagBytes(view, 6, []byte("https://i0.hdslb.com/bfs/dm/special.bin"))
		w.Write(view)
	})
	mux.HandleFunc("/x/v2/dm/web/seg.so", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("segment_index") == "2" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		var seg []byte
		seg = appendTagBytes(seg, 1, encodeTestElem(Elem{ID: 1, Progress: 1000, Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "seg1"}))
		seg = appendTagBytes(seg, 1, encodeTestElem(Elem{ID: 1, Progress: 1000, Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "seg1"})) // duplicate
		w.Write(seg)
	})
	mux.HandleFunc("/bfs/dm/special.bin", func(w http.ResponseWriter, r *http.Request) {
		var sp []byte
		sp = appendTagBytes(sp, 1, encodeTestElem(Elem{ID: 2, Progress: 2000, Mode: 9, Content: `def text a { content="hi" x=50% y=50% }`}))
		w.Write(sp)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	parsed, _ := url.Parse(srv.URL)
	client := &bilibili.BiliClient{
		HTTPClient: &http.Client{Transport: &rewriteTransport{base: parsed, target: srv.Client().Transport}},
	}

	elems, stats, err := FetchAll(context.Background(), client, "BV1GJ411x7h7", 12345, 600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotPID != "80433022" {
		t.Fatalf("expected pid=80433022, got %q", gotPID)
	}
	if stats.TotalSegs != 2 || stats.DoneSegs != 2 {
		t.Fatalf("expected TotalSegs=2 DoneSegs=2, got %+v", stats)
	}
	if stats.UniqueCount != 2 || stats.NormalCount != 1 || stats.Mode9Count != 1 || len(elems) != 2 {
		t.Fatalf("unexpected fetch stats: %+v elems=%d", stats, len(elems))
	}
}

func TestBVToAidAndSegmentClamp(t *testing.T) {
	if got := BVToAid("BV1GJ411x7h7"); got != 80433022 {
		t.Fatalf("BVToAid(BV1GJ411x7h7)=%d, want 80433022", got)
	}
	if got := BVToAid("BV1xx411c7mD"); got != 2 {
		t.Fatalf("BVToAid(BV1xx411c7mD)=%d, want 2", got)
	}
	if got := BVToAid(""); got != 0 {
		t.Fatalf("BVToAid(\"\")=%d, want 0", got)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/x/v2/dm/web/view", func(w http.ResponseWriter, r *http.Request) {
		var cfg []byte
		cfg = appendTagVarint(cfg, 1, 360000)
		cfg = appendTagVarint(cfg, 2, 100) // inflate total to 100 like Bilibili without pid
		var view []byte
		view = appendTagBytes(view, 4, cfg)
		w.Write(view)
	})
	var segRequests []string
	mux.HandleFunc("/x/v2/dm/web/seg.so", func(w http.ResponseWriter, r *http.Request) {
		segRequests = append(segRequests, r.URL.Query().Get("segment_index"))
		var seg []byte
		seg = appendTagBytes(seg, 1, encodeTestElem(Elem{ID: 10, Progress: 500, Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "ok"}))
		w.Write(seg)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	parsed, _ := url.Parse(srv.URL)
	client := &bilibili.BiliClient{
		HTTPClient: &http.Client{Transport: &rewriteTransport{base: parsed, target: srv.Client().Transport}},
	}

	elems, stats, err := FetchAll(context.Background(), client, "BV1GJ411x7h7", 1176840, 212, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalSegs != 1 || stats.DoneSegs != 1 || len(elems) != 1 {
		t.Fatalf("expected 1 clamped segment, got stats=%+v elems=%d", stats, len(elems))
	}
	if len(segRequests) != 1 || segRequests[0] != "1" {
		t.Fatalf("expected only segment_index=1 requested, got %v", segRequests)
	}
}

func TestValidateASSFullVsQuickStructure(t *testing.T) {
	root := t.TempDir()
	hdr := "[Script Info]\nScriptType: v4.00+\nPlayResX: 1920\nPlayResY: 1080\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\nStyle: Normal,Microsoft YaHei,44,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,2,0,8,0,0,0,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:02.00,Normal,,0,0,0,,合法首行\n"

	validPath := filepath.Join(root, "valid.ass")
	validBody := hdr + "Comment: 0,0:00:01.00,0:00:02.00,Normal,,0,0,0,,注释行\nDialogue: 0,0:59:59.00,0:59:59.00,Normal,,0,0,0,,边界时间\n"
	if err := os.WriteFile(validPath, []byte(validBody), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateASSFileQuick(validPath); err != nil {
		t.Fatalf("ValidateASSFileQuick(valid) failed: %v", err)
	}
	if n, err := ValidateASSFile(validPath); err != nil || n != 2 {
		t.Fatalf("ValidateASSFile(valid) got n=%d err=%v, want n=2 nil", n, err)
	}

	trailingCases := []struct {
		name string
		tail string
	}{
		{"truncated_after_valid", "Dialogue: 0,0:00:02.00,0:00:0"},
		{"bad_timestamp_after_valid", "Dialogue: 0,0:00:02.00,INVALID,Normal,,0,0,0,,坏时间戳\n"},
		{"out_of_range_time_after_valid", "Dialogue: 0,0:59:60.00,1:00:00.00,Normal,,0,0,0,,越界秒\n"},
		{"inverted_time_after_valid", "Dialogue: 0,0:00:08.00,0:00:02.00,Normal,,0,0,0,,倒置时间\n"},
		{"mixed_invalid_garbage_after_valid", "Dialogu broken line\n"},
		{"nul_byte_after_valid", "Dialogue: 0,0:00:02.00,0:00:04.00,Normal,,0,0,0,,含空字节\x00\n"},
	}

	for _, tc := range trailingCases {
		p := filepath.Join(root, tc.name+".ass")
		if err := os.WriteFile(p, []byte(hdr+tc.tail), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := ValidateASSFile(p); err == nil {
			t.Fatalf("%s: ValidateASSFile must reject trailing corruption after valid line 1", tc.name)
		}
		// Document structural-only probe distinction: ValidateASSFileQuick returns early on line 1.
		if err := ValidateASSFileQuick(p); err != nil {
			t.Fatalf("%s: expected structural-only ValidateASSFileQuick to stop after valid line 1, got %v", tc.name, err)
		}
	}
}

func BenchmarkValidateASS(b *testing.B) {
	root := b.TempDir()
	elems200 := make([]Elem, 200)
	for i := range elems200 {
		elems200[i] = Elem{ID: int64(i + 1), Progress: int32(i * 50), Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "短片测试弹幕"}
	}
	ass200 := filepath.Join(root, "s200.ass")
	if _, err := WriteASSFile(ass200, elems200, 1920, 1080, DefaultStyleConfig()); err != nil {
		b.Fatal(err)
	}

	elems60k := make([]Elem, 60000)
	for i := range elems60k {
		elems60k[i] = Elem{ID: int64(i + 1), Progress: int32(i * 30), Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "密集长字幕性能基准测试弹幕内容"}
	}
	ass60k := filepath.Join(root, "s60k.ass")
	if _, err := WriteASSFile(ass60k, elems60k, 1920, 1080, DefaultStyleConfig()); err != nil {
		b.Fatal(err)
	}

	for _, tc := range []struct {
		name  string
		path  string
		quick bool
	}{
		{"200_Quick", ass200, true},
		{"200_Full", ass200, false},
		{"60k_Quick", ass60k, true},
		{"60k_Full", ass60k, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if tc.quick {
					if err := ValidateASSFileQuick(tc.path); err != nil {
						b.Fatal(err)
					}
				} else {
					if _, err := ValidateASSFile(tc.path); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
