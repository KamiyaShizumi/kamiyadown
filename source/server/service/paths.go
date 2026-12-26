package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const sqliteHeaderMagic = "SQLite format 3\x00"

// PathEnv describes the host environment used to resolve writable service paths.
// It is injectable so macOS and Windows path rules can be unit-tested on any OS.
type PathEnv struct {
	GOOS          string
	ExePath       string
	UserConfigDir string
	UserHomeDir   string
	FlagDataDir   string
	Stat          func(string) (os.FileInfo, error)
}

// ResolvedPaths contains all resolved runtime paths for kamiyadown.
type ResolvedPaths struct {
	ExeDir             string
	StaticDir          string
	DataDir            string
	DBPath             string
	LogDir             string
	DefaultDownloadDir string
	ConfigPath         string
	LegacyDBPath       string
	ExplicitDataDir    bool
	InMacAppBundle     bool
}

// ServiceConfig persists user-selected service settings such as a non-default port.
type ServiceConfig struct {
	Port int `json:"port,omitempty"`
}

// MigrationResult describes the outcome of non-destructive legacy DB detection/migration.
type MigrationResult struct {
	Action string // "none" | "migrated" | "skipped_ambiguous"
	Source string
	Target string
	Reason string
}

func isMacAppBundleDir(goos, exeDir string) bool {
	if goos != "darwin" {
		return false
	}
	slash := strings.ToLower(filepath.ToSlash(filepath.Clean(exeDir)))
	return strings.Contains(slash, ".app/contents/macos")
}

func absPreserveClean(p string) (string, error) {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return "", errors.New("路径不能为空")
	}
	if filepath.IsAbs(trimmed) {
		return filepath.Clean(trimmed), nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

// ResolvePaths computes cross-platform writable locations for DB, logs, downloads, and static assets.
// On macOS, defaults NEVER point inside an .app bundle. Explicit --data-dir always takes precedence.
func ResolvePaths(env PathEnv) (ResolvedPaths, error) {
	if strings.TrimSpace(env.ExePath) == "" {
		return ResolvedPaths{}, errors.New("无法确定可执行文件路径")
	}
	exeDir := filepath.Clean(filepath.Dir(env.ExePath))
	statFn := env.Stat
	if statFn == nil {
		statFn = os.Stat
	}

	res := ResolvedPaths{
		ExeDir:         exeDir,
		StaticDir:      filepath.Join(exeDir, "static"),
		InMacAppBundle: isMacAppBundleDir(env.GOOS, exeDir),
	}

	// Resolve static assets independently of --data-dir so custom data directories
	// always keep packaged or relocatable GUI assets intact.
	relLinuxStatic := filepath.Clean(filepath.Join(exeDir, "..", "share", "kamiyadown", "static"))
	sysLinuxStatic := "/usr/share/kamiyadown/static"
	_, localStaticErr := statFn(res.StaticDir)
	_, relLinuxStaticErr := statFn(relLinuxStatic)
	_, sysLinuxStaticErr := statFn(sysLinuxStatic)

	// macOS .app bundles commonly place static assets in Contents/Resources/static.
	if env.GOOS == "darwin" {
		if localStaticErr != nil {
			bundleStatic := filepath.Clean(filepath.Join(exeDir, "..", "Resources", "static"))
			if _, rerr := statFn(bundleStatic); rerr == nil {
				res.StaticDir = bundleStatic
			}
		}
	}
	// Linux .deb and relocatable extracted packages place static assets under share/kamiyadown/static.
	if env.GOOS == "linux" && localStaticErr != nil {
		if relLinuxStaticErr == nil {
			res.StaticDir = relLinuxStatic
		} else if sysLinuxStaticErr == nil {
			res.StaticDir = sysLinuxStatic
		}
	}

	// 1. Explicit --data-dir always wins on every platform.
	if strings.TrimSpace(env.FlagDataDir) != "" {
		dataDir, err := absPreserveClean(env.FlagDataDir)
		if err != nil {
			return ResolvedPaths{}, err
		}
		res.ExplicitDataDir = true
		res.DataDir = dataDir
		res.DBPath = filepath.Join(dataDir, "data.db")
		res.LogDir = filepath.Join(dataDir, "logs")
		res.DefaultDownloadDir = filepath.Join(dataDir, "download")
		res.ConfigPath = filepath.Join(dataDir, "service-config.json")
		res.LegacyDBPath = ""
		return res, nil
	}

	// 2. macOS defaults use user-writable standard directories (never inside .app).
	if env.GOOS == "darwin" {
		var baseDir string
		if strings.TrimSpace(env.UserConfigDir) != "" {
			baseDir = filepath.Join(strings.TrimSpace(env.UserConfigDir), "kamiyadown")
		} else if strings.TrimSpace(env.UserHomeDir) != "" {
			baseDir = filepath.Join(strings.TrimSpace(env.UserHomeDir), "Library", "Application Support", "kamiyadown")
		} else {
			return ResolvedPaths{}, errors.New("无法确定 macOS 用户可写数据目录，请通过 --data-dir 指定")
		}
		baseDir = filepath.Clean(baseDir)
		res.DataDir = baseDir
		res.DBPath = filepath.Join(baseDir, "data.db")
		res.ConfigPath = filepath.Join(baseDir, "service-config.json")

		if strings.TrimSpace(env.UserHomeDir) != "" {
			home := strings.TrimSpace(env.UserHomeDir)
			res.LogDir = filepath.Clean(filepath.Join(home, "Library", "Logs", "kamiyadown"))
			res.DefaultDownloadDir = filepath.Clean(filepath.Join(home, "Downloads", "kamiyadown"))
		} else {
			res.LogDir = filepath.Join(baseDir, "logs")
			res.DefaultDownloadDir = filepath.Join(baseDir, "download")
		}

		if filepath.Clean(exeDir) != baseDir {
			res.LegacyDBPath = filepath.Join(exeDir, "data.db")
		}
		return res, nil
	}

	// 3. Linux system or extracted package installation uses XDG user dirs.
	if env.GOOS == "linux" {
		normExeDir := filepath.ToSlash(exeDir)
		inSysBin := normExeDir == "/usr/bin" || normExeDir == "/usr/local/bin" || normExeDir == "/bin"
		if inSysBin || (localStaticErr != nil && (relLinuxStaticErr == nil || sysLinuxStaticErr == nil)) {
			var dataBase string
			if xdgData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdgData != "" {
				dataBase = filepath.Join(xdgData, "kamiyadown")
			} else if strings.TrimSpace(env.UserHomeDir) != "" {
				dataBase = filepath.Join(strings.TrimSpace(env.UserHomeDir), ".local", "share", "kamiyadown")
			} else if strings.TrimSpace(env.UserConfigDir) != "" {
				dataBase = filepath.Join(strings.TrimSpace(env.UserConfigDir), "kamiyadown")
			} else {
				return ResolvedPaths{}, errors.New("无法确定 Linux 用户可写数据目录，请通过 --data-dir 指定")
			}
			dataBase = filepath.Clean(dataBase)
			res.DataDir = dataBase
			res.DBPath = filepath.Join(dataBase, "data.db")
			res.ConfigPath = filepath.Join(dataBase, "service-config.json")
			if xdgState := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); xdgState != "" {
				res.LogDir = filepath.Clean(filepath.Join(xdgState, "kamiyadown", "logs"))
			} else if strings.TrimSpace(env.UserHomeDir) != "" {
				res.LogDir = filepath.Clean(filepath.Join(strings.TrimSpace(env.UserHomeDir), ".local", "state", "kamiyadown", "logs"))
			} else {
				res.LogDir = filepath.Join(dataBase, "logs")
			}
			if strings.TrimSpace(env.UserHomeDir) != "" {
				res.DefaultDownloadDir = filepath.Clean(filepath.Join(strings.TrimSpace(env.UserHomeDir), "Downloads", "kamiyadown"))
			} else {
				res.DefaultDownloadDir = filepath.Join(dataBase, "download")
			}
			return res, nil
		}
	}

	// 4. Windows / portable Linux default keeps backward compatibility with executable directory.
	res.DataDir = exeDir
	res.DBPath = filepath.Join(exeDir, "data.db")
	res.LogDir = filepath.Join(exeDir, "logs")
	res.DefaultDownloadDir = filepath.Join(exeDir, "download")
	res.ConfigPath = filepath.Join(exeDir, "service-config.json")
	res.LegacyDBPath = ""
	return res, nil
}

// LoadServiceConfig reads persisted service settings from configPath if present.
func LoadServiceConfig(configPath string) (ServiceConfig, bool, error) {
	if strings.TrimSpace(configPath) == "" {
		return ServiceConfig{}, false, nil
	}
	data, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return ServiceConfig{}, false, nil
	}
	if err != nil {
		return ServiceConfig{}, false, err
	}
	var cfg ServiceConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ServiceConfig{}, true, fmt.Errorf("配置文件解析失败：%w", err)
	}
	if cfg.Port != 0 && (cfg.Port < 1 || cfg.Port > 65535) {
		return ServiceConfig{}, true, fmt.Errorf("配置端口无效：%d", cfg.Port)
	}
	return cfg, true, nil
}

// SaveServiceConfig writes service settings atomically inside the data directory.
func SaveServiceConfig(configPath string, cfg ServiceConfig) error {
	if strings.TrimSpace(configPath) == "" {
		return errors.New("配置路径不能为空")
	}
	if cfg.Port != 0 && (cfg.Port < 1 || cfg.Port > 65535) {
		return fmt.Errorf("服务端口超出有效范围：%d", cfg.Port)
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := configPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, configPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ResolveEffectivePort resolves the HTTP port from CLI flag or persisted service-config.json.
func ResolveEffectivePort(cliPort int, cliPortExplicit bool, defaultPort int, configPath string) (port int, shouldPersist bool, err error) {
	if cliPortExplicit {
		if cliPort < 1 || cliPort > 65535 {
			return 0, false, fmt.Errorf("端口 %d 无效，应为 1 至 65535 之间的整数", cliPort)
		}
		_, found, _ := LoadServiceConfig(configPath)
		return cliPort, cliPort != defaultPort || found, nil
	}
	cfg, found, loadErr := LoadServiceConfig(configPath)
	if loadErr != nil {
		return defaultPort, false, loadErr
	}
	if found && cfg.Port >= 1 && cfg.Port <= 65535 {
		return cfg.Port, false, nil
	}
	return defaultPort, false, nil
}

// MigrateLegacyDataIfSafe performs a non-destructive atomic copy of legacyDBPath to targetDBPath
// only when the target does not exist and the legacy SQLite database is unambiguous and quiescent.
// The original legacy file is never deleted or modified.
func MigrateLegacyDataIfSafe(legacyDBPath, targetDBPath string) (MigrationResult, error) {
	res := MigrationResult{
		Action: "none",
		Source: legacyDBPath,
		Target: targetDBPath,
	}
	if strings.TrimSpace(legacyDBPath) == "" || strings.TrimSpace(targetDBPath) == "" {
		return res, nil
	}
	if filepath.Clean(legacyDBPath) == filepath.Clean(targetDBPath) {
		return res, nil
	}

	srcInfo, err := os.Stat(legacyDBPath)
	if os.IsNotExist(err) {
		return res, nil
	}
	if err != nil {
		res.Action = "skipped_ambiguous"
		res.Reason = "无法读取旧数据库状态"
		return res, err
	}
	if !srcInfo.Mode().IsRegular() || srcInfo.Size() < int64(len(sqliteHeaderMagic)) {
		res.Action = "skipped_ambiguous"
		res.Reason = "旧数据库文件不是有效的常规 SQLite 文件，已跳过自动迁移"
		return res, nil
	}

	// Never overwrite an existing target database.
	if _, terr := os.Stat(targetDBPath); terr == nil {
		res.Action = "skipped_ambiguous"
		res.Reason = "目标数据库已存在，已保留目标数据并跳过自动迁移"
		return res, nil
	} else if !os.IsNotExist(terr) {
		res.Action = "skipped_ambiguous"
		res.Reason = "无法检查目标数据库状态，已跳过自动迁移"
		return res, terr
	}

	// Skip if an active non-empty WAL sidecar exists (avoid copying inconsistent state).
	if walInfo, werr := os.Stat(legacyDBPath + "-wal"); werr == nil && walInfo.Size() > 0 {
		res.Action = "skipped_ambiguous"
		res.Reason = "旧数据库存在未合并的 WAL 文件，请先关闭旧实例或显式使用 --data-dir"
		return res, nil
	}

	src, err := os.Open(legacyDBPath)
	if err != nil {
		res.Action = "skipped_ambiguous"
		res.Reason = "无法打开旧数据库文件"
		return res, err
	}
	defer src.Close()

	header := make([]byte, len(sqliteHeaderMagic))
	if _, err := io.ReadFull(src, header); err != nil || string(header) != sqliteHeaderMagic {
		res.Action = "skipped_ambiguous"
		res.Reason = "旧文件并非有效 SQLite 3 数据库，已跳过自动迁移"
		return res, nil
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return res, err
	}

	if err := os.MkdirAll(filepath.Dir(targetDBPath), 0755); err != nil {
		return res, err
	}
	tmpPath := targetDBPath + ".migrate.tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return res, err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return res, err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return res, err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return res, err
	}
	if err := os.Rename(tmpPath, targetDBPath); err != nil {
		_ = os.Remove(tmpPath)
		return res, err
	}

	res.Action = "migrated"
	res.Reason = "已安全无损复制旧数据库至用户可写目录，原文件已完整保留"
	return res, nil
}
