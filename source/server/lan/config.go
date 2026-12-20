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

// ValidateDirectMode rejects formats that require host-side FFmpeg muxing or subtitle packaging.
func ValidateDirectMode(downloadType, outputExt string, includeDanmaku bool) error {
	dt := strings.ToLower(strings.TrimSpace(downloadType))
	if dt == "" {
		dt = "merge"
	}
	if dt == "merge" {
		return errors.New("音视频合并需要完整文件经 FFmpeg 混流封装，不支持直传；请改选「主机暂存」。")
	}
	if dt != "audio" && dt != "video" {
		return errors.New("当前下载方式不支持直传；请改选「主机暂存」。")
	}
	if includeDanmaku {
		return errors.New("包含弹幕需要本地生成并封装字幕，不支持直传；请改选「主机暂存」。")
	}
	if strings.EqualFold(strings.TrimSpace(outputExt), ".mkv") {
		return errors.New("MKV 封装需要本地混流处理，不支持直传；请改选「主机暂存」。")
	}
	return nil
}
