package danmaku

import (
	"strconv"
	"strings"
	"sync"
)

// Elem represents a single Bilibili danmaku item from seg.so or specialDms.
type Elem struct {
	ID       int64
	Progress int32 // milliseconds from video start
	Mode     int32 // 1-3 scroll, 4 bottom, 5 top, 6 reverse, 7 advanced, 8 code, 9 BAS
	FontSize int32
	Color    uint32
	MidHash  string
	Content  string
	CTime    int64
	Weight   int32
	Action   string
	Pool     int32
	IDStr    string
}

// ViewMeta holds metadata from x/v2/dm/web/view.
type ViewMeta struct {
	State      int32
	PageSizeMs int64
	TotalSegs  int64
	SpecialDMs []string
	Count      int64
}

// StyleConfig controls ASS rendering preferences.
type StyleConfig struct {
	Opacity     float64 // 0.1..1.0 (default 0.8)
	AreaRatio   float64 // 0.25..1.0 (default 0.5) for Mode 1-6
	FontScale   float64 // 0.5..2.0 (default 1.0)
	OverlapMode string  // "smart" (default) or "overlap"
	FontName    string  // default "Microsoft YaHei"
}

// FetchStats summarizes danmaku retrieval across segments and specialDms.
type FetchStats struct {
	TotalSegs   int
	DoneSegs    int
	SpecialURLs int
	RawCount    int
	UniqueCount int
	NormalCount int
	Mode7Count  int
	Mode9Count  int
	SkippedCode int
	Closed      bool
	Warning     string
}

// ConvertStats summarizes ASS generation results.
type ConvertStats struct {
	PlayResX      int
	PlayResY      int
	TotalInput    int
	RenderedCount int
	NormalCount   int
	Mode7Count    int
	Mode9Count    int
	DroppedCount  int
	SkippedCount  int
}

func DefaultStyleConfig() StyleConfig {
	return StyleConfig{
		Opacity:     0.8,
		AreaRatio:   0.5,
		FontScale:   1.0,
		OverlapMode: "smart",
		FontName:    "Microsoft YaHei",
	}
}

func (c StyleConfig) Normalized() StyleConfig {
	def := DefaultStyleConfig()
	if c.Opacity < 0.1 || c.Opacity > 1.0 {
		c.Opacity = def.Opacity
	}
	if c.AreaRatio < 0.2 || c.AreaRatio > 1.0 {
		c.AreaRatio = def.AreaRatio
	}
	if c.FontScale < 0.5 || c.FontScale > 2.5 {
		c.FontScale = def.FontScale
	}
	switch strings.ToLower(strings.TrimSpace(c.OverlapMode)) {
	case "overlap":
		c.OverlapMode = "overlap"
	default:
		c.OverlapMode = "smart"
	}
	if strings.TrimSpace(c.FontName) == "" {
		c.FontName = def.FontName
	}
	return c
}

var (
	styleMu     sync.RWMutex
	globalStyle = DefaultStyleConfig()
)

func GetStyleConfig() StyleConfig {
	styleMu.RLock()
	defer styleMu.RUnlock()
	return globalStyle
}

func SetStyleConfig(cfg StyleConfig) {
	styleMu.Lock()
	globalStyle = cfg.Normalized()
	styleMu.Unlock()
}

// ParseStyleFields builds a StyleConfig from persisted database fields.
func ParseStyleFields(fields map[string]string) StyleConfig {
	cfg := DefaultStyleConfig()
	if v, err := strconv.ParseFloat(strings.TrimSpace(fields["danmaku_opacity"]), 64); err == nil {
		cfg.Opacity = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(fields["danmaku_area"]), 64); err == nil {
		cfg.AreaRatio = v
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(fields["danmaku_font_scale"]), 64); err == nil {
		cfg.FontScale = v
	}
	if v := strings.TrimSpace(fields["danmaku_overlap"]); v != "" {
		cfg.OverlapMode = v
	}
	return cfg.Normalized()
}
