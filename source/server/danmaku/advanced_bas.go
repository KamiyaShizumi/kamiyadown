package danmaku

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type basPropVal struct {
	raw     string
	num     float64
	isPct   bool
	hasNum  bool
	isColor bool
	color   uint32
}

type basObject struct {
	kind  string // "text" or "path"
	id    string
	props map[string]basPropVal
}

type basStep struct {
	target string
	props  map[string]basPropVal
	durMs  int64
}

func stripBASComments(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inStr := false
	var quote byte
	n := len(src)
	for i := 0; i < n; i++ {
		c := src[i]
		if inStr {
			out.WriteByte(c)
			if c == '\\' && i+1 < n {
				i++
				out.WriteByte(src[i])
			} else if c == quote {
				inStr = false
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = true
			quote = c
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				i++
			}
			out.WriteByte('\n')
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func parseBASPropValue(raw string) basPropVal {
	raw = strings.TrimSpace(raw)
	v := basPropVal{raw: raw}
	if len(raw) >= 2 && ((raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '\'' && raw[len(raw)-1] == '\'')) {
		if unq, err := strconv.Unquote(raw); err == nil {
			v.raw = unq
		} else {
			v.raw = raw[1 : len(raw)-1]
		}
		return v
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "0x") {
		if c, err := strconv.ParseUint(lower[2:], 16, 32); err == nil {
			v.isColor = true
			v.color = uint32(c) & 0xFFFFFF
			v.hasNum = true
			v.num = float64(v.color)
			return v
		}
	}
	if strings.HasPrefix(lower, "#") {
		if c, err := strconv.ParseUint(lower[1:], 16, 32); err == nil {
			v.isColor = true
			v.color = uint32(c) & 0xFFFFFF
			v.hasNum = true
			v.num = float64(v.color)
			return v
		}
	}
	if strings.HasSuffix(raw, "%") {
		if f, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil {
			v.hasNum = true
			v.isPct = true
			v.num = f
			return v
		}
	}
	if f, err := strconv.ParseFloat(raw, 64); err == nil {
		v.hasNum = true
		v.num = f
		return v
	}
	return v
}

func parseBASBlockProps(block string) map[string]basPropVal {
	props := make(map[string]basPropVal)
	var entries []string
	var cur strings.Builder
	inStr := false
	var quote byte
	for i := 0; i < len(block); i++ {
		c := block[i]
		if inStr {
			cur.WriteByte(c)
			if c == '\\' && i+1 < len(block) {
				i++
				cur.WriteByte(block[i])
			} else if c == quote {
				inStr = false
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = true
			quote = c
			cur.WriteByte(c)
			continue
		}
		if c == '\n' || c == '\r' || c == ';' || c == ',' {
			if s := strings.TrimSpace(cur.String()); s != "" {
				entries = append(entries, s)
			}
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		entries = append(entries, s)
	}
	for _, entry := range entries {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(entry[:eq])
		val := strings.TrimSpace(entry[eq+1:])
		props[k] = parseBASPropValue(val)
	}
	return props
}

func parseBASDurationMs(tok string) (int64, bool) {
	s := strings.ToLower(strings.TrimSpace(tok))
	if strings.HasSuffix(s, "ms") {
		if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "ms"), 64); err == nil {
			return int64(math.Round(f)), true
		}
	} else if strings.HasSuffix(s, "s") {
		if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64); err == nil {
			return int64(math.Round(f * 1000.0)), true
		}
	} else if strings.HasSuffix(s, "m") {
		if f, err := strconv.ParseFloat(strings.TrimSuffix(s, "m"), 64); err == nil {
			return int64(math.Round(f * 60000.0)), true
		}
	}
	return 0, false
}

func parseBASScript(src string) (map[string]*basObject, [][]basStep) {
	clean := stripBASComments(src)
	objs := make(map[string]*basObject)
	var chains [][]basStep
	n := len(clean)
	i := 0
	skipWS := func() {
		for i < n && (clean[i] == ' ' || clean[i] == '\t' || clean[i] == '\n' || clean[i] == '\r' || clean[i] == ';') {
			i++
		}
	}
	readWord := func() string {
		skipWS()
		start := i
		for i < n && clean[i] != ' ' && clean[i] != '\t' && clean[i] != '\n' && clean[i] != '\r' && clean[i] != '{' && clean[i] != '}' && clean[i] != ';' {
			i++
		}
		return clean[start:i]
	}
	readBrace := func() string {
		skipWS()
		if i >= n || clean[i] != '{' {
			return ""
		}
		i++
		depth := 1
		start := i
		inStr := false
		var quote byte
		for i < n && depth > 0 {
			c := clean[i]
			if inStr {
				if c == '\\' && i+1 < n {
					i += 2
					continue
				}
				if c == quote {
					inStr = false
				}
				i++
				continue
			}
			if c == '"' || c == '\'' {
				inStr = true
				quote = c
			} else if c == '{' {
				depth++
			} else if c == '}' {
				depth--
				if depth == 0 {
					body := clean[start:i]
					i++
					return body
				}
			}
			i++
		}
		return clean[start:i]
	}

	var curChain []basStep
	flushChain := func() {
		if len(curChain) > 0 {
			chains = append(chains, curChain)
			curChain = nil
		}
	}

	for i < n {
		w := readWord()
		if w == "" {
			break
		}
		switch w {
		case "def":
			flushChain()
			kind := readWord()
			id := readWord()
			body := readBrace()
			if (kind == "text" || kind == "path") && id != "" {
				objs[id] = &basObject{
					kind:  kind,
					id:    id,
					props: parseBASBlockProps(body),
				}
			}
		case "set":
			flushChain()
			target := readWord()
			body := readBrace()
			save := i
			durTok := readWord()
			durMs, ok := parseBASDurationMs(durTok)
			if !ok {
				i = save
				durMs = 0
			}
			curChain = append(curChain, basStep{
				target: target,
				props:  parseBASBlockProps(body),
				durMs:  durMs,
			})
		case "then":
			next := readWord()
			if next == "set" {
				target := readWord()
				body := readBrace()
				save := i
				durTok := readWord()
				durMs, ok := parseBASDurationMs(durTok)
				if !ok {
					i = save
					durMs = 0
				}
				curChain = append(curChain, basStep{
					target: target,
					props:  parseBASBlockProps(body),
					durMs:  durMs,
				})
			}
		default:
			flushChain()
			if strings.Contains(w, "{") {
				_ = readBrace()
			}
		}
	}
	flushChain()
	return objs, chains
}

func basCoord(v basPropVal, has bool, dim int, def float64) float64 {
	if !has || !v.hasNum {
		return def
	}
	if v.isPct {
		return v.num / 100.0 * float64(dim)
	}
	if math.Abs(v.num) <= 100.0 {
		// BAS numeric coordinates without '%' are typically 0..100 viewport units or small offsets.
		return v.num / 100.0 * float64(dim)
	}
	return v.num * float64(dim) / 1080.0
}

func basAnchorToASS(ax, ay float64) int {
	col := 1 // left
	if ax >= 0.75 {
		col = 3 // right
	} else if ax >= 0.25 {
		col = 2 // center
	}
	row := 2 // top (ASS 7,8,9)
	if ay >= 0.75 {
		row = 0 // bottom (ASS 1,2,3)
	} else if ay >= 0.25 {
		row = 1 // middle (ASS 4,5,6)
	}
	return row*3 + col
}

// convertBAS converts Bilibili Mode 9 BAS script danmaku into ASS Dialogue lines.
func convertBAS(e Elem, playResX, playResY int, defaultFont string) []string {
	objs, chains := parseBASScript(e.Content)
	if len(objs) == 0 {
		return nil
	}

	// Group chains by target object ID.
	targetChains := make(map[string][][]basStep)
	for _, ch := range chains {
		if len(ch) == 0 {
			continue
		}
		targetChains[ch[0].target] = append(targetChains[ch[0].target], ch)
	}

	baseStartMs := int64(e.Progress)
	if baseStartMs < 0 {
		baseStartMs = 0
	}

	var out []string
	for id, obj := range objs {
		objChains := targetChains[id]
		if len(objChains) == 0 {
			// Static BAS object without set animations: default 4s visibility if alpha > 0.
			alpha := 1.0
			if v, ok := obj.props["alpha"]; ok && v.hasNum {
				alpha = clamp01(v.num)
			}
			if alpha <= 0.001 {
				continue
			}
			out = append(out, emitBASSegment(obj, obj.props, obj.props, baseStartMs, baseStartMs+4000, playResX, playResY, defaultFont)...)
			continue
		}

		// Use the primary sequential chain (most BAS scripts animate each object via one `set ... then set ...` chain).
		chain := objChains[0]
		curProps := make(map[string]basPropVal, len(obj.props))
		for k, v := range obj.props {
			curProps[k] = v
		}
		curTime := baseStartMs
		for _, step := range chain {
			dur := step.durMs
			if dur <= 0 {
				dur = 500
			}
			nextProps := make(map[string]basPropVal, len(curProps))
			for k, v := range curProps {
				nextProps[k] = v
			}
			for k, v := range step.props {
				nextProps[k] = v
			}

			a0 := 1.0
			if v, ok := curProps["alpha"]; ok && v.hasNum {
				a0 = clamp01(v.num)
			}
			a1 := a0
			if v, ok := nextProps["alpha"]; ok && v.hasNum {
				a1 = clamp01(v.num)
			}
			if a0 > 0.001 || a1 > 0.001 {
				out = append(out, emitBASSegment(obj, curProps, nextProps, curTime, curTime+dur, playResX, playResY, defaultFont)...)
			}
			curProps = nextProps
			curTime += dur
		}
	}
	return out
}

func emitBASSegment(
	obj *basObject,
	fromProps, toProps map[string]basPropVal,
	startMs, endMs int64,
	playResX, playResY int,
	defaultFont string,
) []string {
	if endMs <= startMs {
		endMs = startMs + 10
	}
	durMs := endMs - startMs

	ax := 0.0
	ay := 0.0
	if v, ok := fromProps["anchorX"]; ok && v.hasNum {
		ax = v.num
	}
	if v, ok := fromProps["anchorY"]; ok && v.hasNum {
		ay = v.num
	}
	an := basAnchorToASS(ax, ay)

	x0 := basCoord(fromProps["x"], fromProps["x"].hasNum, playResX, 0)
	y0 := basCoord(fromProps["y"], fromProps["y"].hasNum, playResY, 0)
	x1 := basCoord(toProps["x"], toProps["x"].hasNum, playResX, x0)
	y1 := basCoord(toProps["y"], toProps["y"].hasNum, playResY, y0)

	var tags strings.Builder
	fmt.Fprintf(&tags, "\\an%d", an)
	if math.Abs(x1-x0) > 0.5 || math.Abs(y1-y0) > 0.5 {
		fmt.Fprintf(&tags, "\\move(%s,%s,%s,%s)", formatFloat(x0), formatFloat(y0), formatFloat(x1), formatFloat(y1))
	} else {
		fmt.Fprintf(&tags, "\\pos(%s,%s)", formatFloat(x0), formatFloat(y0))
	}

	a0 := 1.0
	if v, ok := fromProps["alpha"]; ok && v.hasNum {
		a0 = clamp01(v.num)
	}
	a1 := a0
	if v, ok := toProps["alpha"]; ok && v.hasNum {
		a1 = clamp01(v.num)
	}
	ah0 := opacityToASSAlpha(a0)
	ah1 := opacityToASSAlpha(a1)
	if ah0 != "00" {
		fmt.Fprintf(&tags, "\\alpha&H%s&", ah0)
	}
	if ah1 != ah0 {
		fmt.Fprintf(&tags, "\\t(0,%d,\\alpha&H%s&)", durMs, ah1)
	}

	if v, ok := fromProps["rotateZ"]; ok && v.hasNum && math.Abs(v.num) > 0.01 {
		fmt.Fprintf(&tags, "\\frz%s", formatFloat(-v.num))
	}
	if v, ok := fromProps["rotateY"]; ok && v.hasNum && math.Abs(v.num) > 0.01 {
		fmt.Fprintf(&tags, "\\fry%s", formatFloat(-v.num))
	}
	if v, ok := fromProps["rotateX"]; ok && v.hasNum && math.Abs(v.num) > 0.01 {
		fmt.Fprintf(&tags, "\\frx%s", formatFloat(v.num))
	}

	if obj.kind == "text" {
		content := fromProps["content"].raw
		if content == "" {
			return nil
		}
		if fn := strings.TrimSpace(fromProps["fontFamily"].raw); fn != "" && fn != defaultFont {
			fmt.Fprintf(&tags, "\\fn%s", fn)
		}
		fs := 25.0
		if v, ok := fromProps["fontSize"]; ok && v.hasNum {
			if v.isPct {
				fs = v.num / 100.0 * float64(playResY)
			} else {
				fs = v.num * float64(playResY) / 540.0
			}
		} else {
			fs = fs * float64(playResY) / 540.0
		}
		if v, ok := fromProps["scale"]; ok && v.hasNum && v.num > 0 {
			fs *= v.num
		}
		fmt.Fprintf(&tags, "\\fs%s", formatFloat(math.Max(10, fs)))
		if v, ok := fromProps["bold"]; ok && v.hasNum && v.num != 0 {
			tags.WriteString("\\b1")
		}
		if v, ok := fromProps["color"]; ok && v.isColor {
			fmt.Fprintf(&tags, "\\c&H%s&", rgbToASSBGR(v.color))
		}
		if v, ok := fromProps["strokeWidth"]; ok && v.hasNum && v.num > 0 {
			fmt.Fprintf(&tags, "\\bord%s", formatFloat(v.num*float64(playResY)/540.0))
			if sc, ok := fromProps["strokeColor"]; ok && sc.isColor {
				fmt.Fprintf(&tags, "\\3c&H%s&", rgbToASSBGR(sc.color))
			}
		} else {
			tags.WriteString("\\bord0")
		}
		if v, ok := fromProps["textShadow"]; ok && v.hasNum && v.num > 0 {
			tags.WriteString("\\shad1")
		}
		return []string{fmt.Sprintf("Dialogue: 20,%s,%s,BAS,,0,0,0,,{%s}%s",
			formatASSTime(startMs), formatASSTime(endMs), tags.String(), escapeASSText(content))}
	}

	if obj.kind == "path" {
		d := fromProps["d"].raw
		if d == "" {
			return nil
		}
		scale := 1.0
		if v, ok := fromProps["scale"]; ok && v.hasNum && v.num > 0 {
			scale = v.num
		}
		scale *= float64(playResY) / 540.0
		assDraw := svgPathToASSDraw(d, scale)
		if assDraw == "" {
			return nil
		}
		if v, ok := fromProps["fillColor"]; ok && v.isColor {
			fmt.Fprintf(&tags, "\\c&H%s&", rgbToASSBGR(v.color))
		}
		if v, ok := fromProps["borderWidth"]; ok && v.hasNum && v.num > 0 {
			fmt.Fprintf(&tags, "\\bord%s", formatFloat(v.num*float64(playResY)/540.0))
			if bc, ok := fromProps["borderColor"]; ok && bc.isColor {
				fmt.Fprintf(&tags, "\\3c&H%s&", rgbToASSBGR(bc.color))
			}
		} else {
			tags.WriteString("\\bord0")
		}
		return []string{fmt.Sprintf("Dialogue: 20,%s,%s,BAS,,0,0,0,,{%s\\p1}%s{\\p0}",
			formatASSTime(startMs), formatASSTime(endMs), tags.String(), assDraw)}
	}
	return nil
}

func svgPathToASSDraw(d string, scale float64) string {
	tokens := tokenizeSVGNumbersAndCmds(d)
	if len(tokens) == 0 {
		return ""
	}
	var sb strings.Builder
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
	emitXY := func(op string, x, y float64) {
		fmt.Fprintf(&sb, "%s %.0f %.0f ", op, math.Round(x*scale), math.Round(y*scale))
	}
	for i < len(tokens) {
		tok := tokens[i]
		if len(tok) == 1 && ((tok[0] >= 'A' && tok[0] <= 'Z') || (tok[0] >= 'a' && tok[0] <= 'z')) {
			cmd = tok[0]
			i++
			if cmd == 'Z' || cmd == 'z' {
				curX, curY = startX, startY
				emitXY("l", curX, curY)
			}
			continue
		}
		switch cmd {
		case 'M', 'm':
			x, ok1 := nextFloat()
			y, ok2 := nextFloat()
			if !ok1 || !ok2 {
				return strings.TrimSpace(sb.String())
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
			emitXY("m", curX, curY)
		case 'L', 'l':
			x, ok1 := nextFloat()
			y, ok2 := nextFloat()
			if !ok1 || !ok2 {
				return strings.TrimSpace(sb.String())
			}
			if cmd == 'l' {
				curX += x
				curY += y
			} else {
				curX, curY = x, y
			}
			emitXY("l", curX, curY)
		case 'H', 'h':
			x, ok := nextFloat()
			if !ok {
				return strings.TrimSpace(sb.String())
			}
			if cmd == 'h' {
				curX += x
			} else {
				curX = x
			}
			emitXY("l", curX, curY)
		case 'V', 'v':
			y, ok := nextFloat()
			if !ok {
				return strings.TrimSpace(sb.String())
			}
			if cmd == 'v' {
				curY += y
			} else {
				curY = y
			}
			emitXY("l", curX, curY)
		case 'C', 'c':
			c1x, ok1 := nextFloat()
			c1y, ok2 := nextFloat()
			c2x, ok3 := nextFloat()
			c2y, ok4 := nextFloat()
			x, ok5 := nextFloat()
			y, ok6 := nextFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
				return strings.TrimSpace(sb.String())
			}
			if cmd == 'c' {
				c1x += curX
				c1y += curY
				c2x += curX
				c2y += curY
				x += curX
				y += curY
			}
			fmt.Fprintf(&sb, "b %.0f %.0f %.0f %.0f %.0f %.0f ",
				math.Round(c1x*scale), math.Round(c1y*scale),
				math.Round(c2x*scale), math.Round(c2y*scale),
				math.Round(x*scale), math.Round(y*scale))
			curX, curY = x, y
		case 'Q', 'q':
			cx, ok1 := nextFloat()
			cy, ok2 := nextFloat()
			x, ok3 := nextFloat()
			y, ok4 := nextFloat()
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return strings.TrimSpace(sb.String())
			}
			if cmd == 'q' {
				cx += curX
				cy += curY
				x += curX
				y += curY
			}
			// Elevate quadratic Bezier to cubic Bezier for ASS `b` command.
			c1x := curX + 2.0/3.0*(cx-curX)
			c1y := curY + 2.0/3.0*(cy-curY)
			c2x := x + 2.0/3.0*(cx-x)
			c2y := y + 2.0/3.0*(cy-y)
			fmt.Fprintf(&sb, "b %.0f %.0f %.0f %.0f %.0f %.0f ",
				math.Round(c1x*scale), math.Round(c1y*scale),
				math.Round(c2x*scale), math.Round(c2y*scale),
				math.Round(x*scale), math.Round(y*scale))
			curX, curY = x, y
		default:
			i++
		}
	}
	return strings.TrimSpace(sb.String())
}
