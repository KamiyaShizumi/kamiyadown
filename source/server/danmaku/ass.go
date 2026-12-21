package danmaku

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
)

type scrollTrack struct {
	endMs      int64
	leaveMs    int64
	lastSpeed  float64
	lastStartX float64
}

type fixedTrack struct {
	endMs int64
}

func resolvePlayRes(videoWidth, videoHeight int) (int, int) {
	if videoWidth <= 0 || videoHeight <= 0 {
		return 1920, 1080
	}
	// Keep aspect ratio and ensure at least 1080p coordinate precision for crisp ASS positioning.
	if videoWidth >= videoHeight {
		if videoHeight < 1080 {
			scaledW := int(math.Round(float64(videoWidth) * 1080.0 / float64(videoHeight)))
			return max(2, scaledW), 1080
		}
		return videoWidth, videoHeight
	}
	if videoWidth < 1080 {
		scaledH := int(math.Round(float64(videoHeight) * 1080.0 / float64(videoWidth)))
		return 1080, max(2, scaledH)
	}
	return videoWidth, videoHeight
}

func appendASSTime(dst []byte, ms int64) []byte {
	if ms < 0 {
		ms = 0
	}
	cs := (ms + 5) / 10
	h := cs / 360000
	cs %= 360000
	m := cs / 6000
	cs %= 6000
	s := cs / 100
	c := cs % 100
	dst = strconv.AppendInt(dst, h, 10)
	dst = append(dst, ':', byte('0'+m/10), byte('0'+m%10), ':', byte('0'+s/10), byte('0'+s%10), '.', byte('0'+c/10), byte('0'+c%10))
	return dst
}

const upperHex = "0123456789ABCDEF"

func appendHexBGR(dst []byte, rgb uint32) []byte {
	r := (rgb >> 16) & 0xFF
	g := (rgb >> 8) & 0xFF
	b := rgb & 0xFF
	return append(dst,
		upperHex[b>>4], upperHex[b&0xF],
		upperHex[g>>4], upperHex[g&0xF],
		upperHex[r>>4], upperHex[r&0xF],
	)
}

func appendEscapedASSText(dst []byte, s string) []byte {
	if strings.IndexAny(s, "\r\n\\{}") < 0 {
		return append(dst, s...)
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r':
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			dst = append(dst, '\\', 'N')
		case '\n':
			dst = append(dst, '\\', 'N')
		case '\\':
			dst = append(dst, '\\', '\\')
		case '{':
			dst = append(dst, '\\', '{')
		case '}':
			dst = append(dst, '\\', '}')
		default:
			dst = append(dst, s[i])
		}
	}
	return dst
}

func appendFloat(dst []byte, v float64) []byte {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return strconv.AppendFloat(dst, math.Round(v), 'f', 0, 64)
	}
	return strconv.AppendFloat(dst, v, 'f', 1, 64)
}

func isBlankASCIIOrUnicode(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b >= 0x80 {
			return strings.TrimSpace(s) == ""
		}
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' && b != '\v' && b != '\f' {
			return false
		}
	}
	return true
}

func measureText(s string, fontSize float64) (float64, int) {
	var maxLine, cur float64
	rows := 1
	for _, r := range s {
		if r == '\n' {
			if cur > maxLine {
				maxLine = cur
			}
			cur = 0
			rows++
			continue
		}
		if r <= 0x7F {
			cur += fontSize * 0.56
		} else {
			cur += fontSize * 1.02
		}
	}
	if cur > maxLine {
		maxLine = cur
	}
	if maxLine < fontSize {
		maxLine = fontSize
	}
	return maxLine, rows
}

func formatASSTime(ms int64) string {
	return string(appendASSTime(make([]byte, 0, 12), ms))
}

func rgbToASSBGR(rgb uint32) string {
	return string(appendHexBGR(make([]byte, 0, 6), rgb))
}

func opacityToASSAlpha(opacity float64) string {
	if opacity < 0 {
		opacity = 0
	} else if opacity > 1 {
		opacity = 1
	}
	// ASS alpha: 00 = opaque, FF = transparent.
	a := int(math.Round((1.0 - opacity) * 255.0))
	if a < 0 {
		a = 0
	} else if a > 255 {
		a = 255
	}
	return fmt.Sprintf("%02X", a)
}

func escapeASSText(s string) string {
	if strings.IndexAny(s, "\r\n\\{}") < 0 {
		return s
	}
	return string(appendEscapedASSText(make([]byte, 0, len(s)+16), s))
}

func formatFloat(v float64) string {
	return string(appendFloat(make([]byte, 0, 16), v))
}

// ConvertToASS converts a sorted slice of Bilibili danmaku elements into a complete ASS subtitle document.
func ConvertToASS(elems []Elem, videoWidth, videoHeight int, cfg StyleConfig) (string, ConvertStats) {
	var sb strings.Builder
	sb.Grow(max(4096, len(elems)*96))
	stats, _ := WriteASS(&sb, elems, videoWidth, videoHeight, cfg)
	return sb.String(), stats
}

// WriteASSFile streams a complete ASS subtitle document directly to path using a buffered writer.
func WriteASSFile(path string, elems []Elem, videoWidth, videoHeight int, cfg StyleConfig) (ConvertStats, error) {
	f, err := os.Create(path)
	if err != nil {
		return ConvertStats{}, err
	}
	bw := bufio.NewWriterSize(f, 256*1024)
	stats, werr := WriteASS(bw, elems, videoWidth, videoHeight, cfg)
	ferr := bw.Flush()
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(path)
		return stats, werr
	}
	if ferr != nil {
		_ = os.Remove(path)
		return stats, ferr
	}
	if cerr != nil {
		_ = os.Remove(path)
		return stats, cerr
	}
	return stats, nil
}

// WriteASS streams a complete ASS subtitle document to w with minimal per-event allocations.
func WriteASS(w io.Writer, elems []Elem, videoWidth, videoHeight int, cfg StyleConfig) (ConvertStats, error) {
	cfg = cfg.Normalized()
	playResX, playResY := resolvePlayRes(videoWidth, videoHeight)
	stats := ConvertStats{
		PlayResX:   playResX,
		PlayResY:   playResY,
		TotalInput: len(elems),
	}

	baseFontSize := float64(playResY) / 1080.0 * 44.0 * cfg.FontScale
	if baseFontSize < 18 {
		baseFontSize = 18
	}
	normalAlphaHex := opacityToASSAlpha(cfg.Opacity)
	outlinePx := math.Max(1.2, baseFontSize/22.0)

	var hdr strings.Builder
	hdr.Grow(1024)
	hdr.WriteString("[Script Info]\n")
	hdr.WriteString("Title: kamiyadown danmaku\n")
	hdr.WriteString("ScriptType: v4.00+\n")
	hdr.WriteString("WrapStyle: 2\n")
	hdr.WriteString("ScaledBorderAndShadow: yes\n")
	fmt.Fprintf(&hdr, "PlayResX: %d\n", playResX)
	fmt.Fprintf(&hdr, "PlayResY: %d\n", playResY)
	hdr.WriteString("Collisions: Normal\n\n")
	hdr.WriteString("[V4+ Styles]\n")
	hdr.WriteString("Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\n")
	fmt.Fprintf(&hdr, "Style: Normal,%s,%.0f,&H%sFFFFFF,&H%sFFFFFF,&H%s000000,&H%s000000,-1,0,0,0,100,100,0,0,1,%.1f,0.8,8,0,0,0,1\n",
		cfg.FontName, baseFontSize, normalAlphaHex, normalAlphaHex, normalAlphaHex, normalAlphaHex, outlinePx)
	fmt.Fprintf(&hdr, "Style: Mode7,%s,%.0f,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,-1,0,0,0,100,100,0,0,1,%.1f,0,7,0,0,0,1\n",
		cfg.FontName, baseFontSize, math.Max(1.0, outlinePx*0.9))
	fmt.Fprintf(&hdr, "Style: BAS,%s,%.0f,&H00FFFFFF,&H00FFFFFF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,7,0,0,0,1\n\n",
		cfg.FontName, baseFontSize)
	hdr.WriteString("[Events]\n")
	hdr.WriteString("Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\n")
	if _, err := io.WriteString(w, hdr.String()); err != nil {
		return stats, err
	}

	lineHeight := baseFontSize * 1.18
	maxAreaY := float64(playResY) * cfg.AreaRatio
	trackCount := int(math.Floor(maxAreaY / lineHeight))
	if trackCount < 1 {
		trackCount = 1
	}

	r2lTracks := make([]scrollTrack, trackCount)
	l2rTracks := make([]scrollTrack, trackCount)
	topTracks := make([]fixedTrack, trackCount)
	botTracks := make([]fixedTrack, trackCount)

	scrollDurationMs := int64(math.Round(8500.0 * (float64(playResX) / 1920.0)))
	if scrollDurationMs < 6000 {
		scrollDurationMs = 6000
	} else if scrollDurationMs > 12000 {
		scrollDurationMs = 12000
	}
	const fixedDurationMs int64 = 4500

	allowOverlap := cfg.OverlapMode == "overlap"
	halfPlayResX := float64(playResX) / 2.0
	lineBuf := make([]byte, 0, 512)

	for _, e := range elems {
		startMs := int64(e.Progress)
		if startMs < 0 {
			startMs = 0
		}
		if isBlankASCIIOrUnicode(e.Content) {
			stats.SkippedCount++
			continue
		}

		switch e.Mode {
		case 7:
			lines := convertMode7(e, playResX, playResY, cfg.FontName)
			if len(lines) > 0 {
				for _, l := range lines {
					lineBuf = append(lineBuf[:0], l...)
					lineBuf = append(lineBuf, '\n')
					if _, err := w.Write(lineBuf); err != nil {
						return stats, err
					}
				}
				stats.Mode7Count++
				stats.RenderedCount++
			} else {
				stats.SkippedCount++
			}
			continue
		case 9:
			lines := convertBAS(e, playResX, playResY, cfg.FontName)
			if len(lines) > 0 {
				for _, l := range lines {
					lineBuf = append(lineBuf[:0], l...)
					lineBuf = append(lineBuf, '\n')
					if _, err := w.Write(lineBuf); err != nil {
						return stats, err
					}
				}
				stats.Mode9Count++
				stats.RenderedCount++
			} else {
				stats.SkippedCount++
			}
			continue
		case 8:
			stats.SkippedCount++
			continue
		}

		// Normal danmaku (Mode 1..6)
		fsScale := 1.0
		if e.FontSize > 0 && e.FontSize != 25 {
			fsScale = math.Max(0.65, math.Min(1.8, float64(e.FontSize)/25.0))
		}
		itemFontSize := baseFontSize * fsScale
		textW, rowsNeeded := measureText(e.Content, itemFontSize)

		var layer byte
		var endMs int64
		var isScroll bool
		var x0, y0, x1, y1 float64

		switch e.Mode {
		case 4: // Bottom fixed
			idx := allocFixedTrack(botTracks, startMs, fixedDurationMs, rowsNeeded, allowOverlap)
			if idx < 0 {
				stats.DroppedCount++
				continue
			}
			layer = '1'
			endMs = startMs + fixedDurationMs
			x0 = halfPlayResX
			y0 = float64(playResY) - float64(idx+rowsNeeded)*lineHeight + lineHeight*0.1
			if y0 < 0 {
				y0 = 0
			}
		case 5: // Top fixed
			idx := allocFixedTrack(topTracks, startMs, fixedDurationMs, rowsNeeded, allowOverlap)
			if idx < 0 {
				stats.DroppedCount++
				continue
			}
			layer = '1'
			endMs = startMs + fixedDurationMs
			x0 = halfPlayResX
			y0 = float64(idx)*lineHeight + lineHeight*0.1
		case 6: // Reverse scroll (L2R)
			speed := (float64(playResX) + textW) / (float64(scrollDurationMs) / 1000.0)
			leaveMs := startMs + int64(math.Ceil((textW+30.0)/speed*1000.0))
			endMs = startMs + scrollDurationMs
			idx := allocScrollTrack(l2rTracks, startMs, leaveMs, endMs, speed, rowsNeeded, allowOverlap)
			if idx < 0 {
				stats.DroppedCount++
				continue
			}
			layer = '0'
			isScroll = true
			x0 = -textW / 2.0
			x1 = float64(playResX) + textW/2.0
			y0 = float64(idx)*lineHeight + lineHeight*0.1
			y1 = y0
		default: // Mode 1, 2, 3: R2L scroll
			speed := (float64(playResX) + textW) / (float64(scrollDurationMs) / 1000.0)
			leaveMs := startMs + int64(math.Ceil((textW+30.0)/speed*1000.0))
			endMs = startMs + scrollDurationMs
			idx := allocScrollTrack(r2lTracks, startMs, leaveMs, endMs, speed, rowsNeeded, allowOverlap)
			if idx < 0 {
				stats.DroppedCount++
				continue
			}
			layer = '0'
			isScroll = true
			x0 = float64(playResX) + textW/2.0
			x1 = -textW / 2.0
			y0 = float64(idx)*lineHeight + lineHeight*0.1
			y1 = y0
		}

		lineBuf = append(lineBuf[:0], "Dialogue: "...)
		lineBuf = append(lineBuf, layer, ',')
		lineBuf = appendASSTime(lineBuf, startMs)
		lineBuf = append(lineBuf, ',')
		lineBuf = appendASSTime(lineBuf, endMs)
		lineBuf = append(lineBuf, ",Normal,,0,0,0,,{\\an8"...)
		if isScroll {
			lineBuf = append(lineBuf, "\\move("...)
			lineBuf = appendFloat(lineBuf, x0)
			lineBuf = append(lineBuf, ',')
			lineBuf = appendFloat(lineBuf, y0)
			lineBuf = append(lineBuf, ',')
			lineBuf = appendFloat(lineBuf, x1)
			lineBuf = append(lineBuf, ',')
			lineBuf = appendFloat(lineBuf, y1)
			lineBuf = append(lineBuf, ')')
		} else {
			lineBuf = append(lineBuf, "\\pos("...)
			lineBuf = appendFloat(lineBuf, x0)
			lineBuf = append(lineBuf, ',')
			lineBuf = appendFloat(lineBuf, y0)
			lineBuf = append(lineBuf, ')')
		}
		if e.Color != 0 && e.Color != 0xFFFFFF {
			lineBuf = append(lineBuf, "\\c&H"...)
			lineBuf = appendHexBGR(lineBuf, e.Color)
			lineBuf = append(lineBuf, '&')
		}
		if math.Abs(fsScale-1.0) > 0.04 {
			lineBuf = append(lineBuf, "\\fs"...)
			lineBuf = strconv.AppendFloat(lineBuf, itemFontSize, 'f', 0, 64)
		}
		lineBuf = append(lineBuf, '}')
		lineBuf = appendEscapedASSText(lineBuf, e.Content)
		lineBuf = append(lineBuf, '\n')
		if _, err := w.Write(lineBuf); err != nil {
			return stats, err
		}
		stats.NormalCount++
		stats.RenderedCount++
	}

	return stats, nil
}

func allocFixedTrack(tracks []fixedTrack, startMs, durMs int64, rows int, allowOverlap bool) int {
	if rows < 1 {
		rows = 1
	}
	if rows > len(tracks) {
		if !allowOverlap {
			return -1
		}
		rows = len(tracks)
	}
	for i := 0; i <= len(tracks)-rows; i++ {
		free := true
		for j := 0; j < rows; j++ {
			if tracks[i+j].endMs > startMs {
				free = false
				break
			}
		}
		if free {
			for j := 0; j < rows; j++ {
				tracks[i+j].endMs = startMs + durMs
			}
			return i
		}
	}
	if !allowOverlap {
		return -1
	}
	bestIdx := 0
	bestEnd := tracks[0].endMs
	for i := 1; i <= len(tracks)-rows; i++ {
		if tracks[i].endMs < bestEnd {
			bestEnd = tracks[i].endMs
			bestIdx = i
		}
	}
	for j := 0; j < rows; j++ {
		tracks[bestIdx+j].endMs = startMs + durMs
	}
	return bestIdx
}

func allocScrollTrack(tracks []scrollTrack, startMs, leaveMs, endMs int64, speed float64, rows int, allowOverlap bool) int {
	if rows < 1 {
		rows = 1
	}
	if rows > len(tracks) {
		if !allowOverlap {
			return -1
		}
		rows = len(tracks)
	}
	for i := 0; i <= len(tracks)-rows; i++ {
		free := true
		for j := 0; j < rows; j++ {
			tr := tracks[i+j]
			if tr.leaveMs > startMs {
				free = false
				break
			}
			// Prevent faster trailing danmaku from catching up to slower leading danmaku.
			if tr.endMs > startMs && speed > tr.lastSpeed {
				// Remaining distance for previous item vs new item's catch-up time.
				remMs := tr.endMs - startMs
				if remMs > (endMs-startMs)/2 {
					free = false
					break
				}
			}
		}
		if free {
			for j := 0; j < rows; j++ {
				tracks[i+j] = scrollTrack{endMs: endMs, leaveMs: leaveMs, lastSpeed: speed}
			}
			return i
		}
	}
	if !allowOverlap {
		return -1
	}
	bestIdx := 0
	bestLeave := tracks[0].leaveMs
	for i := 1; i <= len(tracks)-rows; i++ {
		if tracks[i].leaveMs < bestLeave {
			bestLeave = tracks[i].leaveMs
			bestIdx = i
		}
	}
	for j := 0; j < rows; j++ {
		tracks[bestIdx+j] = scrollTrack{endMs: endMs, leaveMs: leaveMs, lastSpeed: speed}
	}
	return bestIdx
}

func parseASSTimecodeCS(b []byte) (int64, bool) {
	// Format: H:MM:SS.cc or HH:MM:SS.cc
	b = bytes.TrimSpace(b)
	n := len(b)
	if n != 10 && n != 11 {
		return 0, false
	}
	colon1 := n - 9
	colon2 := n - 6
	dot := n - 3
	if b[colon1] != ':' || b[colon2] != ':' || b[dot] != '.' {
		return 0, false
	}
	for i, ch := range b {
		if i == colon1 || i == colon2 || i == dot {
			continue
		}
		if ch < '0' || ch > '9' {
			return 0, false
		}
	}
	hours := int64(b[0] - '0')
	if n == 11 {
		hours = hours*10 + int64(b[1]-'0')
	}
	mins := int64(b[colon1+1]-'0')*10 + int64(b[colon1+2]-'0')
	secs := int64(b[colon2+1]-'0')*10 + int64(b[colon2+2]-'0')
	cs := int64(b[dot+1]-'0')*10 + int64(b[dot+2]-'0')
	if mins > 59 || secs > 59 {
		return 0, false
	}
	return ((hours*3600 + mins*60 + secs) * 100) + cs, true
}

func validateASSDialogueLine(line []byte) error {
	rest := bytes.TrimSpace(line[len("Dialogue:"):])
	// 10 comma-separated fields: Layer,Start,End,Style,Name,MarginL,MarginR,MarginV,Effect,Text
	var startField, endField []byte
	fieldIdx := 0
	pos := 0
	for fieldIdx < 9 {
		comma := bytes.IndexByte(rest[pos:], ',')
		if comma < 0 {
			return errors.New("字段数不足 10 个")
		}
		if fieldIdx == 1 {
			startField = rest[pos : pos+comma]
		} else if fieldIdx == 2 {
			endField = rest[pos : pos+comma]
		}
		pos += comma + 1
		fieldIdx++
	}
	startCS, ok1 := parseASSTimecodeCS(startField)
	endCS, ok2 := parseASSTimecodeCS(endField)
	if !ok1 || !ok2 {
		return errors.New("时间戳格式或范围无效")
	}
	if endCS < startCS {
		return errors.New("结束时间早于开始时间")
	}
	return nil
}

var validateBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

// ValidateASSFile performs strict full-file validation of path up to EOF:
// verifies non-empty regular file, no NUL bytes, [Script Info] and [Events] sections,
// valid Dialogue timestamps/fields on every event line, no truncated/garbage lines inside [Events],
// and at least one valid Dialogue event.
func ValidateASSFile(path string) (int, error) {
	return validateASSFile(path, false)
}

// ValidateASSFileQuick performs a structural-only check (stopping as soon as [Script Info],
// [Events], and the first valid Dialogue line are seen). It does NOT detect trailing
// truncation or invalid events after the first valid line; use ValidateASSFile for full-file integrity.
func ValidateASSFileQuick(path string) error {
	_, err := validateASSFile(path, true)
	return err
}

// ValidateASSBytes performs strict in-memory validation of an ASS subtitle document.
func ValidateASSBytes(data []byte) (int, error) {
	if len(data) == 0 {
		return 0, errors.New("弹幕字幕文件为空（0 字节）；如需无字幕导出，请取消勾选「包含弹幕」")
	}
	return validateASSReader(bytes.NewReader(data), false)
}

func validateASSFile(path string, stopOnFirst bool) (int, error) {
	if strings.TrimSpace(path) == "" {
		return 0, errors.New("弹幕字幕路径为空；如需无字幕导出，请取消勾选「包含弹幕」")
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, fmt.Errorf("弹幕字幕文件缺失：%s（如需无字幕导出，请取消勾选「包含弹幕」）", path)
		}
		return 0, fmt.Errorf("无法读取弹幕字幕文件：%w", err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("弹幕字幕路径不是有效文件：%s", path)
	}
	if info.Size() == 0 {
		return 0, errors.New("弹幕字幕文件为空（0 字节）；如需无字幕导出，请取消勾选「包含弹幕」")
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("打开弹幕字幕文件失败：%w", err)
	}
	defer f.Close()

	return validateASSReader(f, stopOnFirst)
}

func validateASSReader(r io.Reader, stopOnFirst bool) (int, error) {
	bufPtr := validateBufPool.Get().(*[]byte)
	defer validateBufPool.Put(bufPtr)

	scanner := bufio.NewScanner(r)
	scanner.Buffer(*bufPtr, 4*1024*1024)
	hasScriptInfo := false
	hasEvents := false
	inEvents := false
	validEvents := 0
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		raw := scanner.Bytes()
		if bytes.IndexByte(raw, 0) >= 0 {
			return 0, fmt.Errorf("弹幕字幕第 %d 行包含非法空字节，文件已损坏；如需无字幕导出，请取消勾选「包含弹幕」", lineNum)
		}
		if lineNum == 1 {
			raw = bytes.TrimPrefix(raw, []byte("\xEF\xBB\xBF"))
		}
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			if bytes.Equal(line, []byte("[Script Info]")) {
				hasScriptInfo = true
				inEvents = false
			} else if bytes.Equal(line, []byte("[Events]")) {
				hasEvents = true
				inEvents = true
			} else {
				inEvents = false
			}
			continue
		}
		if !inEvents {
			continue
		}
		switch {
		case bytes.HasPrefix(line, []byte("Format:")), bytes.HasPrefix(line, []byte("Comment:")), line[0] == ';':
			continue
		case bytes.HasPrefix(line, []byte("Dialogue:")):
			if err := validateASSDialogueLine(line); err != nil {
				return 0, fmt.Errorf("弹幕字幕第 %d 行事件损坏或时间戳无效（%v）；如需无字幕导出，请取消勾选「包含弹幕」", lineNum, err)
			}
			validEvents++
			if stopOnFirst && hasScriptInfo && hasEvents {
				return validEvents, nil
			}
		default:
			return 0, fmt.Errorf("弹幕字幕第 %d 行存在截断或无效内容；如需无字幕导出，请取消勾选「包含弹幕」", lineNum)
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("解析弹幕字幕文件失败：%w", err)
	}
	if !hasScriptInfo || !hasEvents {
		return 0, errors.New("弹幕字幕文件已损坏（缺少 [Script Info] 或 [Events] 段）；如需无字幕导出，请取消勾选「包含弹幕」")
	}
	if validEvents == 0 {
		return 0, errors.New("弹幕字幕文件不包含任何有效弹幕事件；如需无字幕导出，请取消勾选「包含弹幕」")
	}
	return validEvents, nil
}
