package danmaku

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type point2D struct {
	x, y float64
}

func jsonToFloat(v any, def float64) float64 {
	switch t := v.(type) {
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) {
			return def
		}
		return t
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case string:
		t = strings.TrimSpace(t)
		if t == "" {
			return def
		}
		if f, err := strconv.ParseFloat(t, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f
		}
	case bool:
		if t {
			return 1
		}
		return 0
	}
	return def
}

func jsonToBool(v any, def bool) bool {
	switch t := v.(type) {
	case bool:
		return t
	case float64:
		return t != 0
	case int:
		return t != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(t))
		if s == "true" || s == "1" {
			return true
		}
		if s == "false" || s == "0" {
			return false
		}
	}
	return def
}

func jsonToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	}
	return ""
}

func scaleMode7Coord(val float64, targetDim int, legacyBase float64) float64 {
	if math.Abs(val) <= 1.5 {
		return val * float64(targetDim)
	}
	return val * float64(targetDim) / legacyBase
}

func parseAlphaPair(raw string) (float64, float64) {
	parts := strings.Split(strings.TrimSpace(raw), "-")
	if len(parts) == 2 {
		a0, err0 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		a1, err1 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if err0 == nil && err1 == nil {
			return clamp01(a0), clamp01(a1)
		}
	}
	if a, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
		a = clamp01(a)
		return a, a
	}
	return 1.0, 1.0
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// convertMode7 converts Bilibili Mode 7 advanced JSON array danmaku to ASS Dialogue lines.
func convertMode7(e Elem, playResX, playResY int, defaultFont string) []string {
	var arr []any
	if err := json.Unmarshal([]byte(strings.TrimSpace(e.Content)), &arr); err != nil || len(arr) < 5 {
		return nil
	}

	x0 := scaleMode7Coord(jsonToFloat(arr[0], 0), playResX, 672.0)
	y0 := scaleMode7Coord(jsonToFloat(arr[1], 0), playResY, 438.0)
	a0, a1 := parseAlphaPair(jsonToString(arr[2]))
	lifetimeSec := jsonToFloat(arr[3], 4.5)
	if lifetimeSec <= 0 {
		lifetimeSec = 4.5
	}
	if lifetimeSec > 120 {
		lifetimeSec = 120
	}
	text := jsonToString(arr[4])
	if strings.TrimSpace(text) == "" {
		return nil
	}
	// Replace literal "/n" or "\n" escapes inside Mode 7 JSON text.
	text = strings.ReplaceAll(text, "/n", "\n")

	var zRot, yRot float64
	x1, y1 := x0, y0
	moveDurMs := 0.0
	moveDelayMs := 0.0
	outline := true
	fontName := defaultFont
	linear := false
	svgPath := ""

	if len(arr) > 5 {
		zRot = jsonToFloat(arr[5], 0)
	}
	if len(arr) > 6 {
		yRot = jsonToFloat(arr[6], 0)
	}
	if len(arr) > 7 {
		x1 = scaleMode7Coord(jsonToFloat(arr[7], jsonToFloat(arr[0], 0)), playResX, 672.0)
	}
	if len(arr) > 8 {
		y1 = scaleMode7Coord(jsonToFloat(arr[8], jsonToFloat(arr[1], 0)), playResY, 438.0)
	}
	if len(arr) > 9 {
		moveDurMs = math.Max(0, jsonToFloat(arr[9], 0))
	}
	if len(arr) > 10 {
		moveDelayMs = math.Max(0, jsonToFloat(arr[10], 0))
	}
	if len(arr) > 11 {
		outline = jsonToBool(arr[11], true)
	}
	if len(arr) > 12 {
		if fn := strings.TrimSpace(jsonToString(arr[12])); fn != "" {
			fontName = fn
		}
	}
	if len(arr) > 13 {
		linear = jsonToBool(arr[13], false)
	}
	if len(arr) > 14 {
		svgPath = strings.TrimSpace(jsonToString(arr[14]))
	}

	startMs := int64(e.Progress)
	if startMs < 0 {
		startMs = 0
	}
	totalMs := int64(math.Round(lifetimeSec * 1000.0))
	endMs := startMs + totalMs

	fs := float64(e.FontSize)
	if fs <= 0 {
		fs = 25
	}
	scaledFS := fs * float64(playResY) / 540.0
	if scaledFS < 12 {
		scaledFS = 12
	}

	var commonTags strings.Builder
	commonTags.WriteString("\\an7")
	if fontName != "" && fontName != defaultFont {
		fmt.Fprintf(&commonTags, "\\fn%s", fontName)
	}
	fmt.Fprintf(&commonTags, "\\fs%s", formatFloat(scaledFS))
	if e.Color != 0 && e.Color != 0xFFFFFF {
		fmt.Fprintf(&commonTags, "\\c&H%s&", rgbToASSBGR(e.Color))
	}
	if !outline {
		commonTags.WriteString("\\bord0")
	} else {
		commonTags.WriteString("\\bord1.5")
	}
	if math.Abs(zRot) > 0.01 {
		fmt.Fprintf(&commonTags, "\\frz%s", formatFloat(-zRot))
	}
	if math.Abs(yRot) > 0.01 {
		fmt.Fprintf(&commonTags, "\\fry%s", formatFloat(-yRot))
	}

	alphaStart := opacityToASSAlpha(a0)
	alphaEnd := opacityToASSAlpha(a1)
	if alphaStart != "00" {
		fmt.Fprintf(&commonTags, "\\alpha&H%s&", alphaStart)
	}
	if alphaEnd != alphaStart {
		fmt.Fprintf(&commonTags, "\\t(0,%d,\\alpha&H%s&)", totalMs, alphaEnd)
	}

	escaped := escapeASSText(text)

	// SVG path motion if present.
	if svgPath != "" {
		pts := sampleSVGPath(svgPath, playResX, playResY)
		if len(pts) >= 2 {
			segs := len(pts) - 1
			var out []string
			for i := 0; i < segs; i++ {
				segStart := startMs + int64(float64(totalMs)*float64(i)/float64(segs))
				segEnd := startMs + int64(float64(totalMs)*float64(i+1)/float64(segs))
				if segEnd <= segStart {
					segEnd = segStart + 10
				}
				line := fmt.Sprintf("Dialogue: 10,%s,%s,Mode7,,0,0,0,,{\\move(%s,%s,%s,%s)%s}%s",
					formatASSTime(segStart), formatASSTime(segEnd),
					formatFloat(pts[i].x), formatFloat(pts[i].y),
					formatFloat(pts[i+1].x), formatFloat(pts[i+1].y),
					commonTags.String(), escaped)
				out = append(out, line)
			}
			return out
		}
	}

	moved := math.Abs(x1-x0) > 0.5 || math.Abs(y1-y0) > 0.5
	if !moved {
		return []string{fmt.Sprintf("Dialogue: 10,%s,%s,Mode7,,0,0,0,,{\\pos(%s,%s)%s}%s",
			formatASSTime(startMs), formatASSTime(endMs),
			formatFloat(x0), formatFloat(y0),
			commonTags.String(), escaped)}
	}

	t1 := int64(math.Round(moveDelayMs))
	dur := int64(math.Round(moveDurMs))
	if dur <= 0 {
		dur = totalMs - t1
	}
	if dur < 0 {
		dur = 0
	}
	t2 := t1 + dur
	if t2 > totalMs {
		t2 = totalMs
	}
	_ = linear // ASS \move supports optional t1,t2
	return []string{fmt.Sprintf("Dialogue: 10,%s,%s,Mode7,,0,0,0,,{\\move(%s,%s,%s,%s,%d,%d)%s}%s",
		formatASSTime(startMs), formatASSTime(endMs),
		formatFloat(x0), formatFloat(y0), formatFloat(x1), formatFloat(y1),
		t1, t2, commonTags.String(), escaped)}
}

// sampleSVGPath samples M/L/H/V/C/Q/Z SVG path commands into polyline points.
func sampleSVGPath(d string, playResX, playResY int) []point2D {
	tokens := tokenizeSVGNumbersAndCmds(d)
	if len(tokens) == 0 {
		return nil
	}
	var pts []point2D
	var curX, curY, startX, startY float64
	cmd := byte(0)
	i := 0
	nextFloat := func() (float64, bool) {
		if i >= len(tokens) {
			return 0, false
		}
		f, err := strconv.ParseFloat(tokens[i], 64)
		if err != nil {
			return 0, false
		}
		i++
		return f, true
	}
	scalePt := func(x, y float64) point2D {
		return point2D{
			x: scaleMode7Coord(x, playResX, 672.0),
			y: scaleMode7Coord(y, playResY, 438.0),
		}
	}
	for i < len(tokens) {
		tok := tokens[i]
		if len(tok) == 1 && ((tok[0] >= 'A' && tok[0] <= 'Z') || (tok[0] >= 'a' && tok[0] <= 'z')) {
			cmd = tok[0]
			i++
			if cmd == 'Z' || cmd == 'z' {
				curX, curY = startX, startY
				pts = append(pts, scalePt(curX, curY))
			}
			continue
		}
		switch cmd {
		case 'M', 'm':
			x, ok1 := nextFloat()
			y, ok2 := nextFloat()
			if !ok1 || !ok2 {
				return pts
			}
			if cmd == 'm' {
				curX += x
				curY += y
				cmd = 'l'
			} else {
				curX, curY = x, y
				cmd = 'L'
			}
			startX, startY = curX, curY
			pts = append(pts, scalePt(curX, curY))
		case 'L', 'l':
			x, ok1 := nextFloat()
			y, ok2 := nextFloat()
			if !ok1 || !ok2 {
				return pts
			}
			if cmd == 'l' {
				curX += x
				curY += y
			} else {
				curX, curY = x, y
			}
			pts = append(pts, scalePt(curX, curY))
		case 'H', 'h':
			x, ok := nextFloat()
			if !ok {
				return pts
			}
			if cmd == 'h' {
				curX += x
			} else {
				curX = x
			}
			pts = append(pts, scalePt(curX, curY))
		case 'V', 'v':
			y, ok := nextFloat()
			if !ok {
				return pts
			}
			if cmd == 'v' {
				curY += y
			} else {
				curY = y
			}
			pts = append(pts, scalePt(curX, curY))
		case 'Q', 'q':
			cx, ok1 := nextFloat()
			cy, ok2 := nextFloat()
			x, ok3 := nextFloat()
			y, ok4 := nextFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return pts
			}
			if cmd == 'q' {
				cx += curX
				cy += curY
				x += curX
				y += curY
			}
			const steps = 6
			for s := 1; s <= steps; s++ {
				t := float64(s) / float64(steps)
				mt := 1 - t
				px := mt*mt*curX + 2*mt*t*cx + t*t*x
				py := mt*mt*curY + 2*mt*t*cy + t*t*y
				pts = append(pts, scalePt(px, py))
			}
			curX, curY = x, y
		case 'C', 'c':
			c1x, ok1 := nextFloat()
			c1y, ok2 := nextFloat()
			c2x, ok3 := nextFloat()
			c2y, ok4 := nextFloat()
			x, ok5 := nextFloat()
			y, ok6 := nextFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
				return pts
			}
			if cmd == 'c' {
				c1x += curX
				c1y += curY
				c2x += curX
				c2y += curY
				x += curX
				y += curY
			}
			const steps = 8
			for s := 1; s <= steps; s++ {
				t := float64(s) / float64(steps)
				mt := 1 - t
				px := mt*mt*mt*curX + 3*mt*mt*t*c1x + 3*mt*t*t*c2x + t*t*t*x
				py := mt*mt*mt*curY + 3*mt*mt*t*c1y + 3*mt*t*t*c2y + t*t*t*y
				pts = append(pts, scalePt(px, py))
			}
			curX, curY = x, y
		default:
			i++
		}
	}
	return pts
}

func tokenizeSVGNumbersAndCmds(d string) []string {
	out := make([]string, 0, max(8, len(d)/4))
	i := 0
	n := len(d)
	for i < n {
		c := d[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' {
			i++
			continue
		}
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			out = append(out, d[i:i+1])
			i++
			continue
		}
		start := i
		if c == '-' || c == '+' {
			i++
		}
		dotSeen := false
		for i < n {
			ch := d[i]
			if ch >= '0' && ch <= '9' {
				i++
			} else if ch == '.' && !dotSeen {
				dotSeen = true
				i++
			} else if (ch == 'e' || ch == 'E') && i+1 < n {
				i++
				if d[i] == '+' || d[i] == '-' {
					i++
				}
			} else {
				break
			}
		}
		if i > start {
			out = append(out, d[start:i])
		} else {
			i++
		}
	}
	return out
}
