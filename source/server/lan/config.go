package lan

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"kamiyadown/util"
)

type Config struct {
	Enabled         bool   `json:"enabled"`
	BindIP          string `json:"bindIp"`
	Port            int    `json:"port"`
	UseTLS          bool   `json:"useTls"`
	StageTTLHours   int    `json:"stageTtlHours"`
	StageMaxMB      int    `json:"stageMaxMb"`
	ClaimTTLMinutes int    `json:"claimTtlMinutes"`
}

func DefaultConfig() Config {
	return Config{
		Enabled:         false,
		BindIP:          "",
		Port:            8099,
		UseTLS:          false,
		StageTTLHours:   24,
		StageMaxMB:      2048,
		ClaimTTLMinutes: 30,
	}
}

var lanFieldKeys = []string{
	"lan_enabled",
	"lan_bind_ip",
	"lan_port",
	"lan_tls",
	"lan_stage_ttl_hours",
	"lan_stage_max_mb",
	"lan_claim_ttl_minutes",
}

func LoadConfig(db *sql.DB) Config {
	cfg := DefaultConfig()
	if db == nil {
		return cfg
	}
	fields, err := util.GetFields(db, lanFieldKeys...)
	if err != nil {
		return cfg
	}
	cfg.Enabled = strings.TrimSpace(fields["lan_enabled"]) == "1"
	cfg.BindIP = strings.TrimSpace(fields["lan_bind_ip"])
	if v, err := strconv.Atoi(strings.TrimSpace(fields["lan_port"])); err == nil && v >= 1024 && v <= 65535 {
		cfg.Port = v
	}
	cfg.UseTLS = strings.TrimSpace(fields["lan_tls"]) == "1"
	if v, err := strconv.Atoi(strings.TrimSpace(fields["lan_stage_ttl_hours"])); err == nil && v >= 1 && v <= 168 {
		cfg.StageTTLHours = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(fields["lan_stage_max_mb"])); err == nil && v >= 1 && v <= 102400 {
		cfg.StageMaxMB = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(fields["lan_claim_ttl_minutes"])); err == nil && v >= 1 && v <= 1440 {
		cfg.ClaimTTLMinutes = v
	}
	return cfg
}

func ValidateConfig(cfg Config, mainPort int) error {
	if cfg.Port < 1024 || cfg.Port > 65535 {
		return errors.New("局域网端口需在 1024 至 65535 之间")
	}
	if mainPort > 0 && cfg.Port == mainPort {
		return fmt.Errorf("局域网端口不能与本地主端口 %d 相同", mainPort)
	}
	if cfg.StageTTLHours < 1 || cfg.StageTTLHours > 168 {
		return errors.New("暂存保留期限需在 1 至 168 小时之间")
	}
	if cfg.StageMaxMB < 1 || cfg.StageMaxMB > 102400 {
		return errors.New("暂存磁盘上限需在 1 至 102400 MB 之间")
	}
	if cfg.ClaimTTLMinutes < 1 || cfg.ClaimTTLMinutes > 1440 {
		return errors.New("领取码有效期需在 1 至 1440 分钟之间")
	}
	if cfg.Enabled {
		if err := IsAllowedBindIP(cfg.BindIP); err != nil {
			return err
		}
	} else if strings.TrimSpace(cfg.BindIP) != "" {
		if err := IsAllowedBindIP(cfg.BindIP); err != nil {
			return err
		}
	}
	return nil
}

func SaveConfig(db *sql.DB, cfg Config) error {
	enabledStr := "0"
	if cfg.Enabled {
		enabledStr = "1"
	}
	tlsStr := "0"
	if cfg.UseTLS {
		tlsStr = "1"
	}
	return util.SaveFields(db, [][2]string{
		{"lan_enabled", enabledStr},
		{"lan_bind_ip", strings.TrimSpace(cfg.BindIP)},
		{"lan_port", strconv.Itoa(cfg.Port)},
		{"lan_tls", tlsStr},
		{"lan_stage_ttl_hours", strconv.Itoa(cfg.StageTTLHours)},
		{"lan_stage_max_mb", strconv.Itoa(cfg.StageMaxMB)},
		{"lan_claim_ttl_minutes", strconv.Itoa(cfg.ClaimTTLMinutes)},
	})
}

// DirectNeedsMux reports whether a direct-mode transfer requires FFmpeg streaming muxing.
func DirectNeedsMux(downloadType, outputExt string, includeDanmaku bool) bool {
	dt := strings.ToLower(strings.TrimSpace(downloadType))
	if dt == "" {
		dt = "merge"
	}
	ext := strings.ToLower(strings.TrimSpace(outputExt))
	return dt == "merge" || includeDanmaku || ext == ".mkv"
}

// ValidateDirectMode allows single-stream byte proxy and FFmpeg streaming mux (fMP4 / MKV),
// while explicitly rejecting MP4 + danmaku (requires dual sidecar files) and audio-only MKV.
func ValidateDirectMode(downloadType, outputExt string, includeDanmaku bool) error {
	dt := strings.ToLower(strings.TrimSpace(downloadType))
	if dt == "" {
		dt = "merge"
	}
	ext := strings.ToLower(strings.TrimSpace(outputExt))
	if dt != "audio" && dt != "video" && dt != "merge" {
		return errors.New("当前下载方式不支持直传；请改选「主机暂存」。")
	}
	if dt == "audio" && includeDanmaku {
		return errors.New("仅音频模式不支持内嵌弹幕；请取消「包含弹幕」或改选「主机暂存」。")
	}
	if dt == "audio" && ext == ".mkv" {
		return errors.New("仅音频不支持 MKV 直传；请改选自动/M4A/FLAC 或改选「主机暂存」。")
	}
	if includeDanmaku && (ext == "" || ext == ".mp4") {
		return errors.New("MP4 容器无法在单流直传中无损保留 ASS 弹幕（外挂 .ass 需双文件输出）；请改选「MKV 容器」以流式无损内嵌 danmaku 轨，或改选「主机暂存」。")
	}
	switch ext {
	case "", ".mp4", ".mkv", ".m4a", ".flac":
		return nil
	default:
		return errors.New("当前输出容器不支持直传；请改选 MP4/MKV 或改选「主机暂存」。")
	}
}
