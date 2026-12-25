package cli

import (
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/common"
	"kamiyadown/task"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type ParsedInput struct {
	Type  string `json:"type"`  // bv | ep | ss | fav
	Value string `json:"value"` // bvid or decimal string
}

var (
	reBvid   = regexp.MustCompile(`(?:https?://(?:www\.|m\.)?bilibili\.com/video/)?(BV1[a-zA-Z0-9]{9})`)
	reSeason = regexp.MustCompile(`(?:https?://(?:www\.|m\.)?bilibili\.com/bangumi/play/|\b)(ep|ss)(\d+)`)
	reURL    = regexp.MustCompile(`https?://[^\s]+`)
	reML     = regexp.MustCompile(`https?://www\.bilibili\.com/medialist/detail/ml(\d+)`)
	reB23    = regexp.MustCompile(`https?://b23\.tv/[a-zA-Z0-9]+`)
	reColMid = regexp.MustCompile(`^/(\d+)/channel/collectiondetail$`)
)

func ExtractB23URL(raw string) string {
	m := reB23.FindString(strings.TrimSpace(raw))
	if m == "" {
		return ""
	}
	return strings.Replace(m, "http://", "https://", 1)
}

func ParseCollectionURL(raw string) (mid, seasonID int, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() != "space.bilibili.com" {
		return 0, 0, false
	}
	m := reColMid.FindStringSubmatch(u.Path)
	if len(m) != 2 {
		return 0, 0, false
	}
	sid, err := strconv.Atoi(u.Query().Get("sid"))
	if err != nil || sid <= 0 {
		return 0, 0, false
	}
	midVal, err := strconv.Atoi(m[1])
	if err != nil || midVal <= 0 {
		return 0, 0, false
	}
	return midVal, sid, true
}

func ParseInputID(raw string) (ParsedInput, error) {
	s := strings.TrimSpace(raw)
	if m := reBvid.FindStringSubmatch(s); len(m) == 2 {
		return ParsedInput{Type: "bv", Value: m[1]}, nil
	}
	if m := reSeason.FindStringSubmatch(s); len(m) == 3 {
		return ParsedInput{Type: m[1], Value: m[2]}, nil
	}
	cand := s
	if u := reURL.FindString(s); u != "" {
		cand = u
	}
	if m := reML.FindStringSubmatch(cand); len(m) == 2 {
		return ParsedInput{Type: "fav", Value: m[1]}, nil
	}
	if parsed, err := url.Parse(cand); err == nil {
		if parsed.Hostname() == "space.bilibili.com" && strings.HasSuffix(parsed.Path, "/favlist") {
			if fid := parsed.Query().Get("fid"); fid != "" {
				if n, err := strconv.Atoi(fid); err == nil && n > 0 {
					return ParsedInput{Type: "fav", Value: fid}, nil
				}
			}
		}
	}
	return ParsedInput{}, errors.New("无法识别视频链接或编号（支持 BV / EP / SS / 收藏夹 / 合集 / b23.tv / 分享文本）")
}

// ParseEpisodeSelector parses "all", "1", "1,3-5" into 1-based indices.
// Empty string returns nil (meaning caller applies default selection).
func ParseEpisodeSelector(spec string, total int) ([]int, error) {
	spec = strings.TrimSpace(strings.ToLower(spec))
	if spec == "" {
		return nil, nil
	}
	if spec == "all" {
		out := make([]int, total)
		for i := 0; i < total; i++ {
			out[i] = i + 1
		}
		return out, nil
	}
	seen := make(map[int]bool)
	var out []int
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "-") {
			bounds := strings.SplitN(part, "-", 2)
			a, errA := strconv.Atoi(strings.TrimSpace(bounds[0]))
			b, errB := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if errA != nil || errB != nil || a < 1 || b < a {
				return nil, fmt.Errorf("无效的分集范围：%s", part)
			}
			for i := a; i <= b; i++ {
				if i > total {
					return nil, fmt.Errorf("分集编号 %d 超出范围（共 %d 集）", i, total)
				}
				if !seen[i] {
					seen[i] = true
					out = append(out, i)
				}
			}
		} else {
			n, err := strconv.Atoi(part)
			if err != nil || n < 1 || n > total {
				return nil, fmt.Errorf("分集编号 %q 无效（有效范围 1..%d）", part, total)
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("未选中任何分集")
	}
	return out, nil
}

var VideoFormatLabels = map[int]string{
	129: "HDR Vivid",
	127: "超高清 8K",
	126: "杜比视界",
	125: "真彩 HDR",
	120: "超清 4K",
	116: "高清 1080P60",
	112: "高清 1080P+",
	100: "智能修复",
	80:  "高清 1080P",
	74:  "高清 720P60",
	64:  "高清 720P",
	32:  "清晰 480P",
	16:  "流畅 360P",
	6:   "极速 240P",
}

var AudioTrackLabels = map[int]string{
	30251: "Hi-Res 无损",
	30250: "杜比全景声",
	30255: "杜比音效",
	30257: "高规格音频",
	30280: "192K 高音质",
	30232: "132K 标准",
	30216: "64K 流畅",
}

func FormatLabel(info *bilibili.PlayInfo, id common.MediaFormat) string {
	if lbl, ok := VideoFormatLabels[int(id)]; ok {
		return lbl
	}
	if info != nil {
		for _, f := range info.SupportFormats {
			if f.Quality == id {
				if f.NewDescription != "" {
					return f.NewDescription
				}
				if f.DisplayDesc != "" {
					return f.DisplayDesc
				}
			}
		}
	}
	return fmt.Sprintf("画质 %d", id)
}

func AudioLabel(m bilibili.Media) string {
	if lbl, ok := AudioTrackLabels[int(m.ID)]; ok {
		return lbl
	}
	c := strings.ToLower(m.Codecs)
	if strings.Contains(c, "flac") {
		return "Hi-Res 无损"
	}
	if strings.Contains(c, "ec-3") || strings.Contains(c, "ac-3") {
		return "杜比全景声"
	}
	return fmt.Sprintf("音质 %d", m.ID)
}

type VideoOptionSummary struct {
	Key       string `json:"key"`
	Quality   int    `json:"quality"`
	Label     string `json:"label"`
	CodecID   int    `json:"codec_id"`
	Codec     string `json:"codec"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	FrameRate string `json:"frame_rate"`
	Bandwidth int    `json:"bandwidth"`
	Mirrors   int    `json:"mirrors"`
}

type AudioOptionSummary struct {
	Key       string `json:"key"`
	ID        int    `json:"id"`
	Kind      string `json:"kind"` // flac | dolby | aac
	Label     string `json:"label"`
	Codec     string `json:"codec"`
	Bandwidth int    `json:"bandwidth"`
	Mirrors   int    `json:"mirrors"`
}

type SubtitleOptionSummary struct {
	Key      string `json:"key"`
	Language string `json:"language"`
	Label    string `json:"label"`
	Format   string `json:"format"`
	IsAI     bool   `json:"is_ai,omitempty"`
}

type StreamCatalog struct {
	Duration       int                     `json:"duration"`
	Badges         []string                `json:"badges"`
	Videos         []VideoOptionSummary    `json:"videos"`
	Audios         []AudioOptionSummary    `json:"audios"`
	Subtitles      []SubtitleOptionSummary `json:"subtitles"`
	SubtitleStatus string                  `json:"subtitle_status"`
}

func BuildStreamCatalog(info *bilibili.PlayInfo) StreamCatalog {
	cat := StreamCatalog{
		SubtitleStatus: "empty",
	}
	if info == nil || info.Dash == nil {
		cat.SubtitleStatus = "unavailable"
		return cat
	}
	cat.Duration = info.Dash.Duration
	var has8k, hasDV, hasHDR, has4k, has120, hasAV1 bool
	seenV := map[string]bool{}
	for _, v := range info.Dash.Video {
		if v.BaseURL == "" {
			continue
		}
		key := fmt.Sprintf("v:%d:%d:%dx%d:%s", v.ID, v.Codecid, v.Width, v.Height, v.Codecs)
		if seenV[key] {
			continue
		}
		seenV[key] = true
		if v.ID == 127 {
			has8k = true
		}
		if v.ID == 126 || strings.HasPrefix(strings.ToLower(v.Codecs), "dvh1") || strings.HasPrefix(strings.ToLower(v.Codecs), "dvhe") {
			hasDV = true
		}
		if v.ID == 125 || v.ID == 129 {
			hasHDR = true
		}
		if v.ID == 120 {
			has4k = true
		}
		if fps, err := strconv.ParseFloat(v.FrameRate, 64); err == nil && fps >= 100 {
			has120 = true
		}
		if v.Codecid == 13 {
			hasAV1 = true
		}
		cat.Videos = append(cat.Videos, VideoOptionSummary{
			Key:       key,
			Quality:   int(v.ID),
			Label:     FormatLabel(info, v.ID),
			CodecID:   v.Codecid,
			Codec:     v.Codecs,
			Width:     v.Width,
			Height:    v.Height,
			FrameRate: v.FrameRate,
			Bandwidth: v.Bandwidth,
			Mirrors:   len(v.BackupURL),
		})
	}
	sort.SliceStable(cat.Videos, func(i, j int) bool {
		if cat.Videos[i].Quality != cat.Videos[j].Quality {
			return cat.Videos[i].Quality > cat.Videos[j].Quality
		}
		return cat.Videos[i].Bandwidth > cat.Videos[j].Bandwidth
	})

	seenA := map[string]bool{}
	addAudio := func(m bilibili.Media, kind string) {
		if m.BaseURL == "" {
			return
		}
		key := fmt.Sprintf("a:%d:%s:%s", m.ID, m.Codecs, kind)
		if seenA[key] {
			return
		}
		seenA[key] = true
		cat.Audios = append(cat.Audios, AudioOptionSummary{
			Key:       key,
			ID:        int(m.ID),
			Kind:      kind,
			Label:     AudioLabel(m),
			Codec:     m.Codecs,
			Bandwidth: m.Bandwidth,
			Mirrors:   len(m.BackupURL),
		})
	}
	if info.Dash.Flac != nil && info.Dash.Flac.Audio != nil {
		addAudio(*info.Dash.Flac.Audio, "flac")
	}
	if info.Dash.Dolby != nil {
		for _, a := range info.Dash.Dolby.Audio {
			addAudio(a, "dolby")
		}
	}
	std := append([]bilibili.Media(nil), info.Dash.Audio...)
	sort.SliceStable(std, func(i, j int) bool { return std[i].ID > std[j].ID })
	for _, a := range std {
		addAudio(a, "aac")
	}

	seenS := map[string]bool{}
	for _, s := range info.Subtitles {
		if s.SubtitleURL == "" {
			continue
		}
		key := fmt.Sprintf("s:%s:%s", s.Lan, s.SubtitleURL)
		if seenS[key] {
			continue
		}
		seenS[key] = true
		low := strings.ToLower(s.SubtitleURL)
		sf := "bcc"
		if strings.Contains(low, ".ass") {
			sf = "ass"
		} else if strings.Contains(low, ".vtt") {
			sf = "vtt"
		} else if strings.Contains(low, ".srt") {
			sf = "srt"
		}
		lbl := strings.TrimSpace(s.LanDoc)
		if lbl == "" {
			lbl = s.Lan
		}
		cat.Subtitles = append(cat.Subtitles, SubtitleOptionSummary{
			Key:      key,
			Language: s.Lan,
			Label:    lbl,
			Format:   sf,
			IsAI:     s.IsAI,
		})
	}
	if len(cat.Subtitles) > 0 {
		cat.SubtitleStatus = "ok"
	} else if info.SubtitleStatus == "unavailable" {
		cat.SubtitleStatus = "unavailable"
	} else {
		cat.SubtitleStatus = "empty"
	}

	if has8k {
		cat.Badges = append(cat.Badges, "8K 超高清")
	}
	if hasDV {
		cat.Badges = append(cat.Badges, "杜比视界")
	}
	if hasHDR {
		cat.Badges = append(cat.Badges, "HDR")
	}
	if has4k {
		cat.Badges = append(cat.Badges, "4K")
	}
	if has120 {
		cat.Badges = append(cat.Badges, "120帧")
	}
	if hasAV1 {
		cat.Badges = append(cat.Badges, "AV1")
	}
	if info.Dash.Flac != nil && info.Dash.Flac.Audio != nil && info.Dash.Flac.Audio.BaseURL != "" {
		cat.Badges = append(cat.Badges, "Hi-Res 无损")
	}
	if info.Dash.Dolby != nil && len(info.Dash.Dolby.Audio) > 0 {
		cat.Badges = append(cat.Badges, "杜比全景声")
	}
	return cat
}

type SelectionOptions struct {
	DownloadType  string // merge | video | audio
	Quality       int    // 0 = highest available
	Codec         string // "" | hev1 | avc1 | av01
	AudioPref     string // "" | hires | dolby | aac
	Container     string // auto | mp4 | mkv
	IncludeDanmaku bool
	AllowFallback bool
}

type ResolvedSelection struct {
	Video         *bilibili.Media
	VideoLabel    string
	Audio         *bilibili.Media
	AudioLabel    string
	OutputExt     string
	EstimatedSize int64
	StreamInfo    string
	Warnings      []string
}

func codecStringToID(codec string) int {
	low := strings.ToLower(strings.TrimSpace(codec))
	switch {
	case strings.HasPrefix(low, "hev1") || strings.HasPrefix(low, "hvc1") || low == "hevc" || low == "h265" || low == "12":
		return 12
	case strings.HasPrefix(low, "avc1") || low == "avc" || low == "h264" || low == "7":
		return 7
	case strings.HasPrefix(low, "av01") || low == "av1" || low == "13":
		return 13
	default:
		return 0
	}
}

func ResolveOutputExt(downloadType, container, audioCodec string, includeDanmaku bool) string {
	switch downloadType {
	case "audio":
		if container == "mp4" {
			return ".m4a"
		}
		if container == "mkv" {
			return ".mkv"
		}
		if strings.Contains(strings.ToLower(audioCodec), "flac") {
			return ".flac"
		}
		return ".m4a"
	default:
		if container == "mkv" {
			return ".mkv"
		}
		if container == "auto" && includeDanmaku {
			return ".mkv"
		}
		return ".mp4"
	}
}

func EstimateSizeBytes(durationSec, videoBW, audioBW int, ext string) int64 {
	if durationSec <= 0 {
		return 0
	}
	factor := 1.006
	switch strings.ToLower(ext) {
	case ".mp4":
		factor = 1.008
	case ".mkv":
		factor = 1.004
	case ".flac":
		factor = 1.002
	}
	return int64(math.Round(float64(durationSec) * (float64(videoBW+audioBW) / 8.0) * factor))
}

func DestinationText(mode string, isLAN bool, folder string) string {
	switch mode {
	case "staged", "lan":
		return "先下载到主机暂存区 → 就绪后在任务队列点「保存到当前设备」（可续传，多设备可领取）"
	case "direct":
		return "确认后由主机直接传到当前设备，主机不保留副本（不支持断点续传）"
	default:
		if isLAN {
			return "仅保留在主机预设目录（当前设备不会收到文件）"
		}
		if strings.TrimSpace(folder) != "" {
			return "保存到本机下载目录：" + folder
		}
		return "保存到本机下载目录"
	}
}

// ResolveSelection enforces strict explicit choices (no silent downgrade unless AllowFallback=true).
func ResolveSelection(info *bilibili.PlayInfo, opt SelectionOptions) (*ResolvedSelection, error) {
	if info == nil || info.Dash == nil {
		return nil, errors.New("当前视频没有可用的 DASH 媒体流")
	}
	dt := opt.DownloadType
	if dt == "" {
		dt = "merge"
	}
	container := opt.Container
	if container == "" {
		container = "auto"
	}
	res := &ResolvedSelection{}

	if dt != "audio" {
		if len(info.Dash.Video) == 0 {
			return nil, errors.New("当前视频没有可用的视频流")
		}
		wantQ := opt.Quality
		wantCodec := codecStringToID(opt.Codec)
		if opt.Codec != "" && wantCodec == 0 {
			return nil, fmt.Errorf("不支持的视频编码选项：%s（可选 hev1 / avc1 / av01）", opt.Codec)
		}
		if wantQ == 0 {
			for _, v := range info.Dash.Video {
				if v.BaseURL != "" && int(v.ID) > wantQ {
					wantQ = int(v.ID)
				}
			}
		}
		var qCandidates []bilibili.Media
		for _, v := range info.Dash.Video {
			if v.BaseURL != "" && int(v.ID) == wantQ {
				qCandidates = append(qCandidates, v)
			}
		}
		if len(qCandidates) == 0 {
			if !opt.AllowFallback {
				return nil, fmt.Errorf("源站不提供画质 %d（可用画质：%v）；如需自动回退请显式传入 --allow-fallback", opt.Quality, availableQualityIDs(info))
			}
			best := bestVideo(info.Dash.Video, wantCodec)
			if best == nil {
				return nil, errors.New("未找到任何可用的视频流")
			}
			res.Video = best
			res.Warnings = append(res.Warnings, fmt.Sprintf("请求的画质 %d 不可用，已按 --allow-fallback 回退至 %s（%d）", opt.Quality, FormatLabel(info, best.ID), best.ID))
		} else {
			var chosen *bilibili.Media
			if wantCodec != 0 {
				for i := range qCandidates {
					if qCandidates[i].Codecid == wantCodec {
						chosen = &qCandidates[i]
						break
					}
				}
				if chosen == nil {
					if !opt.AllowFallback {
						return nil, fmt.Errorf("画质 %d 下不提供编码 %s；如需自动回退请显式传入 --allow-fallback", wantQ, opt.Codec)
					}
					chosen = &qCandidates[0]
					res.Warnings = append(res.Warnings, fmt.Sprintf("画质 %d 下编码 %s 不可用，已按 --allow-fallback 回退至 %s", wantQ, opt.Codec, chosen.Codecs))
				}
			} else {
				order := []int{12, 7, 13}
				bestPrio := 99
				for i := range qCandidates {
					p := 50
					for idx, cid := range order {
						if qCandidates[i].Codecid == cid {
							p = idx
							break
						}
					}
					if p < bestPrio {
						bestPrio = p
						chosen = &qCandidates[i]
					}
				}
			}
			res.Video = chosen
		}
		res.VideoLabel = FormatLabel(info, res.Video.ID)
	}

	if dt != "video" {
		type audioCandidate struct {
			key   string
			kind  string
			media bilibili.Media
		}
		var allAudios []audioCandidate
		seenA := map[string]bool{}
		addCand := func(m bilibili.Media, kind string) {
			if m.BaseURL == "" {
				return
			}
			key := fmt.Sprintf("a:%d:%s:%s", m.ID, m.Codecs, kind)
			if seenA[key] {
				return
			}
			seenA[key] = true
			allAudios = append(allAudios, audioCandidate{key: key, kind: kind, media: m})
		}
		var flac, dolby, aac *bilibili.Media
		if info.Dash.Flac != nil && info.Dash.Flac.Audio != nil && info.Dash.Flac.Audio.BaseURL != "" {
			c := *info.Dash.Flac.Audio
			flac = &c
			addCand(c, "flac")
		}
		if info.Dash.Dolby != nil {
			for i := range info.Dash.Dolby.Audio {
				if info.Dash.Dolby.Audio[i].BaseURL != "" {
					c := info.Dash.Dolby.Audio[i]
					if dolby == nil {
						dolby = &c
					}
					addCand(c, "dolby")
				}
			}
		}
		std := append([]bilibili.Media(nil), info.Dash.Audio...)
		sort.SliceStable(std, func(i, j int) bool { return std[i].ID > std[j].ID })
		for i := range std {
			if std[i].BaseURL != "" {
				c := std[i]
				if aac == nil {
					aac = &c
				}
				addCand(c, "aac")
			}
		}
		bestAnyAudio := func() *bilibili.Media {
			if flac != nil {
				return flac
			}
			if dolby != nil {
				return dolby
			}
			return aac
		}
		availAudioKeys := func() []string {
			keys := make([]string, 0, len(allAudios))
			for _, c := range allAudios {
				keys = append(keys, c.key)
			}
			return keys
		}

		rawPref := strings.TrimSpace(opt.AudioPref)
		pref := strings.ToLower(rawPref)
		switch {
		case pref == "":
			res.Audio = bestAnyAudio()
		case pref == "hires" || pref == "flac":
			if flac != nil {
				res.Audio = flac
			} else if opt.AllowFallback {
				if dolby != nil {
					res.Audio = dolby
				} else {
					res.Audio = aac
				}
				if res.Audio != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("源站不提供 Hi-Res 无损音轨，已按 --allow-fallback 回退至 %s", AudioLabel(*res.Audio)))
				}
			} else {
				return nil, errors.New("源站不提供 Hi-Res 无损音轨；如需自动回退请显式传入 --allow-fallback")
			}
		case pref == "dolby" || pref == "atmos":
			if dolby != nil {
				res.Audio = dolby
			} else if opt.AllowFallback {
				if flac != nil {
					res.Audio = flac
				} else {
					res.Audio = aac
				}
				if res.Audio != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("源站不提供杜比全景声音轨，已按 --allow-fallback 回退至 %s", AudioLabel(*res.Audio)))
				}
			} else {
				return nil, errors.New("源站不提供杜比全景声音轨；如需自动回退请显式传入 --allow-fallback")
			}
		case pref == "aac" || pref == "standard":
			if aac != nil {
				res.Audio = aac
			} else if opt.AllowFallback {
				if flac != nil {
					res.Audio = flac
				} else {
					res.Audio = dolby
				}
				if res.Audio != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("源站不提供标准 AAC 音轨，已按 --allow-fallback 回退至 %s", AudioLabel(*res.Audio)))
				}
			} else {
				return nil, errors.New("源站不提供标准 AAC 音轨；如需自动回退请显式传入 --allow-fallback")
			}
		case strings.HasPrefix(pref, "a:"):
			for i := range allAudios {
				if strings.EqualFold(allAudios[i].key, rawPref) {
					c := allAudios[i].media
					res.Audio = &c
					break
				}
			}
			if res.Audio == nil {
				if opt.AllowFallback {
					res.Audio = bestAnyAudio()
					if res.Audio != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("源站不提供音轨 %s，已按 --allow-fallback 回退至 %s", rawPref, AudioLabel(*res.Audio)))
					}
				} else {
					return nil, fmt.Errorf("源站不提供音轨 %s（可用音轨：%v）；如需自动回退请显式传入 --allow-fallback", rawPref, availAudioKeys())
				}
			}
		default:
			id, idErr := strconv.Atoi(rawPref)
			if idErr != nil || id <= 0 {
				return nil, fmt.Errorf("不支持的音轨偏好：%s（可选 hires / dolby / aac / 音轨 ID 如 30280,30232,30216 / inspect 输出的完整 key）", opt.AudioPref)
			}
			var matched *bilibili.Media
			for i := range allAudios {
				if int(allAudios[i].media.ID) == id {
					if matched == nil || allAudios[i].media.Bandwidth > matched.Bandwidth {
						c := allAudios[i].media
						matched = &c
					}
				}
			}
			if matched != nil {
				res.Audio = matched
			} else if opt.AllowFallback {
				res.Audio = bestAnyAudio()
				if res.Audio != nil {
					res.Warnings = append(res.Warnings, fmt.Sprintf("源站不提供音轨 ID %d，已按 --allow-fallback 回退至 %s", id, AudioLabel(*res.Audio)))
				}
			} else {
				return nil, fmt.Errorf("源站不提供音轨 ID %d（可用音轨：%v）；如需自动回退请显式传入 --allow-fallback", id, availAudioKeys())
			}
		}
		if res.Audio == nil {
			return nil, errors.New("当前视频没有可用的音频流")
		}
		res.AudioLabel = AudioLabel(*res.Audio)
	}

	audioCodec := ""
	audioBW := 0
	if res.Audio != nil {
		audioCodec = res.Audio.Codecs
		audioBW = res.Audio.Bandwidth
	}
	videoBW := 0
	if res.Video != nil {
		videoBW = res.Video.Bandwidth
	}
	wantDM := dt != "audio" && opt.IncludeDanmaku
	res.OutputExt = ResolveOutputExt(dt, container, audioCodec, wantDM)
	res.EstimatedSize = EstimateSizeBytes(info.Dash.Duration, videoBW, audioBW, res.OutputExt)
	var parts []string
	if res.VideoLabel != "" {
		parts = append(parts, res.VideoLabel)
	}
	if res.AudioLabel != "" {
		parts = append(parts, res.AudioLabel)
	}
	parts = append(parts, strings.ToUpper(strings.TrimPrefix(res.OutputExt, ".")))
	if wantDM {
		if res.OutputExt == ".mkv" {
			parts = append(parts, "含弹幕")
		} else {
			parts = append(parts, "外挂 ASS")
		}
	}
	res.StreamInfo = strings.Join(parts, " · ")
	return res, nil
}

func availableQualityIDs(info *bilibili.PlayInfo) []int {
	seen := map[int]bool{}
	var ids []int
	for _, v := range info.Dash.Video {
		if v.BaseURL != "" && !seen[int(v.ID)] {
			seen[int(v.ID)] = true
			ids = append(ids, int(v.ID))
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] > ids[j] })
	return ids
}

func bestVideo(videos []bilibili.Media, prefCodec int) *bilibili.Media {
	var best *bilibili.Media
	for i := range videos {
		v := &videos[i]
		if v.BaseURL == "" {
			continue
		}
		if best == nil || v.ID > best.ID || (v.ID == best.ID && v.Codecid == prefCodec && best.Codecid != prefCodec) || (v.ID == best.ID && v.Bandwidth > best.Bandwidth) {
			best = v
		}
	}
	return best
}

// BuildMultiTrackSpec builds a validated task.MultiTrackSpec from StreamCatalog selections.
func BuildMultiTrackSpec(info *bilibili.PlayInfo, videoKeys, audioKeys, subKeys []string, defVideo, defAudio, defSub string) (*task.MultiTrackSpec, error) {
	cat := BuildStreamCatalog(info)
	vByKey := map[string]bilibili.Media{}
	for _, v := range info.Dash.Video {
		k := fmt.Sprintf("v:%d:%d:%dx%d:%s", v.ID, v.Codecid, v.Width, v.Height, v.Codecs)
		if v.BaseURL != "" {
			vByKey[k] = v
		}
	}
	aByKey := map[string]bilibili.Media{}
	if info.Dash.Flac != nil && info.Dash.Flac.Audio != nil && info.Dash.Flac.Audio.BaseURL != "" {
		a := *info.Dash.Flac.Audio
		aByKey[fmt.Sprintf("a:%d:%s:flac", a.ID, a.Codecs)] = a
	}
	if info.Dash.Dolby != nil {
		for _, a := range info.Dash.Dolby.Audio {
			if a.BaseURL != "" {
				aByKey[fmt.Sprintf("a:%d:%s:dolby", a.ID, a.Codecs)] = a
			}
		}
	}
	for _, a := range info.Dash.Audio {
		if a.BaseURL != "" {
			aByKey[fmt.Sprintf("a:%d:%s:aac", a.ID, a.Codecs)] = a
		}
	}
	sByKey := map[string]bilibili.SubtitleTrack{}
	for _, s := range info.Subtitles {
		if s.SubtitleURL != "" {
			sByKey[fmt.Sprintf("s:%s:%s", s.Lan, s.SubtitleURL)] = s
		}
	}

	var tracks []task.TrackSpec
	for _, k := range videoKeys {
		v, ok := vByKey[k]
		if !ok {
			return nil, fmt.Errorf("未找到指定的视频轨：%s", k)
		}
		tracks = append(tracks, task.TrackSpec{
			Key: k, Kind: "video", URL: v.BaseURL, BackupURLs: v.BackupURL,
			Format: int(v.ID), Codec: v.Codecs, Label: FormatLabel(info, v.ID),
			Title: fmt.Sprintf("%s %dx%d", FormatLabel(info, v.ID), v.Width, v.Height),
			Width: v.Width, Height: v.Height, Bandwidth: v.Bandwidth,
			Default: defVideo != "" && k == defVideo,
		})
	}
	for _, k := range audioKeys {
		a, ok := aByKey[k]
		if !ok {
			return nil, fmt.Errorf("未找到指定的音频轨：%s", k)
		}
		tracks = append(tracks, task.TrackSpec{
			Key: k, Kind: "audio", URL: a.BaseURL, BackupURLs: a.BackupURL,
			Format: int(a.ID), Codec: a.Codecs, Label: AudioLabel(a),
			Language: "und", Title: AudioLabel(a), Bandwidth: a.Bandwidth,
			Default: defAudio != "" && k == defAudio,
		})
	}
	for _, k := range subKeys {
		if s, ok := sByKey[k]; ok {
			tracks = append(tracks, task.TrackSpec{
				Key: k, Kind: "subtitle", URL: s.SubtitleURL,
				Language: s.Lan, Label: s.LanDoc, Title: s.LanDoc,
				Default: defSub != "" && k == defSub,
			})
			continue
		}
		// Also accept language code matching (e.g. "zh-CN")
		matched := false
		for _, opt := range cat.Subtitles {
			if strings.EqualFold(opt.Language, k) {
				s := sByKey[opt.Key]
				tracks = append(tracks, task.TrackSpec{
					Key: opt.Key, Kind: "subtitle", URL: s.SubtitleURL,
					Language: s.Lan, Label: s.LanDoc, Title: s.LanDoc,
					Default: defSub != "" && (defSub == opt.Key || strings.EqualFold(defSub, opt.Language)),
				})
				matched = true
				break
			}
		}
		if !matched {
			return nil, fmt.Errorf("源站不提供指定的字幕轨：%s（subtitle_status=%s）", k, cat.SubtitleStatus)
		}
	}
	hasMedia := false
	for _, tr := range tracks {
		if tr.Kind == "video" || tr.Kind == "audio" {
			hasMedia = true
			break
		}
	}
	if !hasMedia {
		return nil, errors.New("多轨 MKV 至少需要选择 1 条视频或音频轨")
	}
	return &task.MultiTrackSpec{Tracks: tracks}, nil
}

// ReResolveMultiTrackSpec refreshes expired stream URLs for an existing multi-track MKV spec
// strictly by stable track keys/attributes, refusing silent downgrade if any track is missing.
func ReResolveMultiTrackSpec(info *bilibili.PlayInfo, prev *task.MultiTrackSpec) (*task.MultiTrackSpec, error) {
	if info == nil || info.Dash == nil {
		return nil, errors.New("当前视频没有可用的 DASH 媒体流")
	}
	if prev == nil || len(prev.Tracks) == 0 {
		return nil, errors.New("原任务缺少多轨清单信息")
	}
	vByKey := map[string]bilibili.Media{}
	for _, v := range info.Dash.Video {
		if v.BaseURL == "" {
			continue
		}
		k := fmt.Sprintf("v:%d:%d:%dx%d:%s", v.ID, v.Codecid, v.Width, v.Height, v.Codecs)
		vByKey[k] = v
	}
	aByKey := map[string]bilibili.Media{}
	if info.Dash.Flac != nil && info.Dash.Flac.Audio != nil && info.Dash.Flac.Audio.BaseURL != "" {
		a := *info.Dash.Flac.Audio
		aByKey[fmt.Sprintf("a:%d:%s:flac", a.ID, a.Codecs)] = a
	}
	if info.Dash.Dolby != nil {
		for _, a := range info.Dash.Dolby.Audio {
			if a.BaseURL != "" {
				aByKey[fmt.Sprintf("a:%d:%s:dolby", a.ID, a.Codecs)] = a
			}
		}
	}
	for _, a := range info.Dash.Audio {
		if a.BaseURL != "" {
			aByKey[fmt.Sprintf("a:%d:%s:aac", a.ID, a.Codecs)] = a
		}
	}
	sByKey := map[string]bilibili.SubtitleTrack{}
	for _, s := range info.Subtitles {
		if s.SubtitleURL != "" {
			sByKey[fmt.Sprintf("s:%s:%s", s.Lan, s.SubtitleURL)] = s
		}
	}

	out := make([]task.TrackSpec, 0, len(prev.Tracks))
	for _, orig := range prev.Tracks {
		tr := orig
		switch tr.Kind {
		case "video":
			matched, ok := vByKey[tr.Key]
			if !ok {
				for _, v := range info.Dash.Video {
					if v.BaseURL == "" {
						continue
					}
					if int(v.ID) == tr.Format && (tr.Codec == "" || strings.EqualFold(v.Codecs, tr.Codec)) &&
						(tr.Width == 0 || v.Width == tr.Width) && (tr.Height == 0 || v.Height == tr.Height) {
						matched = v
						ok = true
						break
					}
				}
			}
			if !ok {
				return nil, fmt.Errorf("原多轨视频流已不可用：%s", firstNonEmpty(tr.Key, tr.Label, strconv.Itoa(tr.Format)))
			}
			tr.URL = matched.BaseURL
			tr.BackupURLs = matched.BackupURL
			if tr.Bandwidth == 0 {
				tr.Bandwidth = matched.Bandwidth
			}
		case "audio":
			matched, ok := aByKey[tr.Key]
			if !ok {
				for _, a := range aByKey {
					if int(a.ID) == tr.Format && (tr.Codec == "" || strings.EqualFold(a.Codecs, tr.Codec)) {
						matched = a
						ok = true
						break
					}
				}
			}
			if !ok {
				return nil, fmt.Errorf("原多轨音频流已不可用：%s", firstNonEmpty(tr.Key, tr.Label, strconv.Itoa(tr.Format)))
			}
			tr.URL = matched.BaseURL
			tr.BackupURLs = matched.BackupURL
			if tr.Bandwidth == 0 {
				tr.Bandwidth = matched.Bandwidth
			}
		case "subtitle":
			matched, ok := sByKey[tr.Key]
			if !ok {
				for _, s := range info.Subtitles {
					if s.SubtitleURL == "" {
						continue
					}
					if tr.Language != "" && strings.EqualFold(s.Lan, tr.Language) {
						if tr.Label == "" || strings.EqualFold(strings.TrimSpace(s.LanDoc), strings.TrimSpace(tr.Label)) {
							matched = s
							ok = true
							break
						}
					}
				}
			}
			if !ok {
				return nil, fmt.Errorf("原多轨字幕已不可用：%s", firstNonEmpty(tr.Key, tr.Language, tr.Label))
			}
			tr.URL = matched.SubtitleURL
		default:
			return nil, fmt.Errorf("不支持的多轨类型：%s", tr.Kind)
		}
		out = append(out, tr)
	}
	return &task.MultiTrackSpec{Tracks: out}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
