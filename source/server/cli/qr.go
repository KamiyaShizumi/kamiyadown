package cli

import (
	"errors"
	"strings"
)

type QROptions struct {
	ANSI   bool // Wrap rows with black-fg / white-bg ANSI codes for dark & light terminals.
	Invert bool // Invert polarity for terminals without background color support.
	Margin int  // Minimum light quiet zone modules around matrix (default 2).
}

const (
	qrFull  = '█'
	qrUpper = '▀'
	qrLower = '▄'
	qrSpace = ' '
)

func parseMatrix(matrix []string) ([][]bool, error) {
	if len(matrix) == 0 {
		return nil, errors.New("QR 矩阵为空")
	}
	width := len(matrix[0])
	if width == 0 {
		return nil, errors.New("QR 矩阵行宽为空")
	}
	grid := make([][]bool, len(matrix))
	for y, row := range matrix {
		if len(row) != width {
			return nil, errors.New("QR 矩阵行宽不一致")
		}
		g := make([]bool, width)
		for x := 0; x < width; x++ {
			switch row[x] {
			case '#', '1', 'X', 'x':
				g[x] = true
			case '.', '0', ' ':
				g[x] = false
			default:
				return nil, errors.New("QR 矩阵包含非法字符")
			}
		}
		grid[y] = g
	}
	return grid, nil
}

func padQuietZone(grid [][]bool, minMargin int) [][]bool {
	if minMargin <= 0 {
		return grid
	}
	h := len(grid)
	w := len(grid[0])
	top, bottom, left, right := h, h, w, w
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if grid[y][x] {
				if y < top {
					top = y
				}
				if h-1-y < bottom {
					bottom = h - 1 - y
				}
				if x < left {
					left = x
				}
				if w-1-x < right {
					right = w - 1 - x
				}
			}
		}
	}
	if top == h {
		return grid
	}
	addTop := max(0, minMargin-top)
	addBottom := max(0, minMargin-bottom)
	addLeft := max(0, minMargin-left)
	addRight := max(0, minMargin-right)
	if addTop == 0 && addBottom == 0 && addLeft == 0 && addRight == 0 {
		return grid
	}
	nw := w + addLeft + addRight
	nh := h + addTop + addBottom
	out := make([][]bool, nh)
	for y := 0; y < nh; y++ {
		out[y] = make([]bool, nw)
	}
	for y := 0; y < h; y++ {
		copy(out[y+addTop][addLeft:], grid[y])
	}
	return out
}

// RenderTerminalQR packs two vertical QR module rows into each Unicode half-block line.
// In default ANSI mode, foreground is black (30) and background is white (47) so dark
// modules render black and light modules render white regardless of terminal theme.
func RenderTerminalQR(matrix []string, opts QROptions) (string, error) {
	grid, err := parseMatrix(matrix)
	if err != nil {
		return "", err
	}
	margin := opts.Margin
	if margin <= 0 {
		margin = 2
	}
	grid = padQuietZone(grid, margin)
	h := len(grid)
	w := len(grid[0])
	var sb strings.Builder
	for y := 0; y < h; y += 2 {
		if opts.ANSI {
			sb.WriteString("\x1b[30;47m")
		}
		for x := 0; x < w; x++ {
			top := grid[y][x]
			bot := false
			if y+1 < h {
				bot = grid[y+1][x]
			}
			if opts.Invert {
				top = !top
				bot = !bot
			}
			switch {
			case top && bot:
				sb.WriteRune(qrFull)
			case top && !bot:
				sb.WriteRune(qrUpper)
			case !top && bot:
				sb.WriteRune(qrLower)
			default:
				sb.WriteRune(qrSpace)
			}
		}
		if opts.ANSI {
			sb.WriteString("\x1b[0m")
		}
		sb.WriteByte('\n')
	}
	return sb.String(), nil
}

// DecodeTerminalQR converts a half-block terminal QR back into a module matrix ('#'/'.')
// for deterministic round-trip tests and verification.
func DecodeTerminalQR(rendered string, inverted bool) ([]string, error) {
	clean := strings.ReplaceAll(rendered, "\x1b[30;47m", "")
	clean = strings.ReplaceAll(clean, "\x1b[0m", "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	lines := strings.Split(strings.TrimRight(clean, "\n"), "\n")
	if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
		return nil, errors.New("终端 QR 内容为空")
	}
	out := make([]string, 0, len(lines)*2)
	for _, line := range lines {
		runes := []rune(line)
		rowTop := make([]byte, len(runes))
		rowBot := make([]byte, len(runes))
		for i, r := range runes {
			var top, bot bool
			switch r {
			case qrFull:
				top, bot = true, true
			case qrUpper:
				top, bot = true, false
			case qrLower:
				top, bot = false, true
			case qrSpace:
				top, bot = false, false
			default:
				return nil, errors.New("终端 QR 包含非方块字符")
			}
			if inverted {
				top = !top
				bot = !bot
			}
			if top {
				rowTop[i] = '#'
			} else {
				rowTop[i] = '.'
			}
			if bot {
				rowBot[i] = '#'
			} else {
				rowBot[i] = '.'
			}
		}
		out = append(out, string(rowTop), string(rowBot))
	}
	return out, nil
}
