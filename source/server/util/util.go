// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package util

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"kamiyadown/common"
)

var bvidPattern = regexp.MustCompile(`^BV1[a-zA-Z0-9]{9}$`)
var invalidFileName = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]`)

func CheckBvidFormat(bvid string) bool { return bvidPattern.MatchString(bvid) }

var defaultDownloadMu sync.RWMutex
var defaultDownloadFolder string

// SetDefaultDownloadFolder overrides the default download folder (e.g. macOS ~/Downloads/kamiyadown or --data-dir/download).
func SetDefaultDownloadFolder(path string) {
	defaultDownloadMu.Lock()
	defaultDownloadFolder = strings.TrimSpace(path)
	defaultDownloadMu.Unlock()
}

// GetDefaultDownloadFolder 获取默认下载路径
func GetDefaultDownloadFolder() (string, error) {
	defaultDownloadMu.RLock()
	configured := defaultDownloadFolder
	defaultDownloadMu.RUnlock()
	if configured != "" {
		return filepath.Abs(configured)
	}
	return filepath.Abs("./download")
}

func IsNumber(str string) bool {
	_, err := strconv.Atoi(str)
	return err == nil
}

// IsValidURL 判断字符串是否为合法的URL
func IsValidURL(u string) bool {
	parsed, err := url.ParseRequestURI(u)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil
}

// IsValidFormatCode 判断格式码是否合法（兼容 6..200 之间的标准与新增清晰度标识）
func IsValidFormatCode(format common.MediaFormat) bool {
	return format >= 6 && format <= 200
}

// FilterFileName 过滤字符串中的特殊字符，使其允许作为文件名。
func FilterFileName(name string) string {
	name = strings.TrimRight(invalidFileName.ReplaceAllString(name, ""), " .")
	if name == "" {
		return "未命名视频"
	}
	return name
}

// FFmpegInfo reports the resolved external FFmpeg executable and platform installation guidance.
type FFmpegInfo struct {
	Available      bool   `json:"available"`
	Path           string `json:"path,omitempty"`
	ConfiguredPath string `json:"configuredPath,omitempty"`
	Guidance       string `json:"guidance"`
}

var ffmpegCfgMu sync.RWMutex
var configuredFFmpegPath string

// SetConfiguredFFmpegPath sets or clears the user-configured external FFmpeg path.
func SetConfiguredFFmpegPath(p string) {
	ffmpegCfgMu.Lock()
	configuredFFmpegPath = strings.TrimSpace(p)
	ffmpegCfgMu.Unlock()
}

// GetConfiguredFFmpegPath returns the currently configured external FFmpeg path (if any).
func GetConfiguredFFmpegPath() string {
	ffmpegCfgMu.RLock()
	defer ffmpegCfgMu.RUnlock()
	return configuredFFmpegPath
}

// FFmpegInstallGuidance returns OS-appropriate installation guidance for external FFmpeg.
func FFmpegInstallGuidance() string {
	switch runtime.GOOS {
	case "windows":
		return "请安装外部 FFmpeg（例如 winget install Gyan.FFmpeg），或在「设置 → FFmpeg」中指定 ffmpeg.exe 路径。"
	case "darwin":
		return "请安装外部 FFmpeg（例如 brew install ffmpeg），或在「设置 → FFmpeg」中指定 ffmpeg 路径。"
	default:
		return "请安装外部 FFmpeg（例如 sudo apt install ffmpeg），或在「设置 → FFmpeg」中指定 ffmpeg 路径。"
	}
}

// FFmpegStatus inspects the current external FFmpeg availability dynamically.
func FFmpegStatus() FFmpegInfo {
	cfg := GetConfiguredFFmpegPath()
	path, err := GetFFmpegPath()
	if err != nil {
		return FFmpegInfo{
			Available:      false,
			ConfiguredPath: cfg,
			Guidance:       FFmpegInstallGuidance(),
		}
	}
	return FFmpegInfo{
		Available:      true,
		Path:           path,
		ConfiguredPath: cfg,
		Guidance:       FFmpegInstallGuidance(),
	}
}

func GetFFmpegPath() (string, error) {
	cfg := GetConfiguredFFmpegPath()
	candidates := []string{cfg, os.Getenv("KAMIYADOWN_FFMPEG"), os.Getenv("BILIDOWN_FFMPEG")}
	if path, err := exec.LookPath("ffmpeg"); err == nil {
		candidates = append(candidates, path)
	}
	if runtime.GOOS == "windows" {
		// On Windows, an unmatched double quote in an earlier PATH entry can poison exec.LookPath.
		for _, entry := range strings.Split(os.Getenv("PATH"), ";") {
			dir := strings.TrimSpace(strings.Trim(entry, `"`))
			if dir != "" {
				candidates = append(candidates, filepath.Join(dir, "ffmpeg.exe"))
			}
		}
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			candidates = append(candidates, filepath.Join(local, "Microsoft", "WinGet", "Links", "ffmpeg.exe"))
		}
		if pd := os.Getenv("ProgramData"); pd != "" {
			candidates = append(candidates, filepath.Join(pd, "chocolatey", "bin", "ffmpeg.exe"))
		}
		if home, err := os.UserHomeDir(); err == nil {
			candidates = append(candidates, filepath.Join(home, "scoop", "shims", "ffmpeg.exe"))
		}
	}
	if executable, err := os.Executable(); err == nil {
		execDir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(execDir, "bin", "ffmpeg.exe"),
			filepath.Join(execDir, "bin", "ffmpeg"),
			filepath.Join(execDir, "..", "Resources", "bin", "ffmpeg"),
		)
	}
	candidates = append(candidates,
		filepath.Join("bin", "ffmpeg.exe"),
		filepath.Join("bin", "ffmpeg"),
		"/opt/homebrew/bin/ffmpeg",
		"/usr/local/bin/ffmpeg",
		"/usr/bin/ffmpeg",
	)
	for _, path := range candidates {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return filepath.Abs(path)
		}
	}
	return "", errors.New("未找到外部 FFmpeg。" + FFmpegInstallGuidance())
}

// GetRedirectedLocation 获取响应头中的 Location，不会自动跟随重定向。
func GetRedirectedLocation(url string) (string, error) {
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequest("HEAD", url, nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if locationURL, err := response.Location(); err != nil {
		return "", err
	} else {
		return locationURL.String(), nil
	}
}

func MD5Hash(str string) string {
	hasher := md5.New()
	hasher.Write([]byte(str))
	hash := hasher.Sum(nil)
	hashString := hex.EncodeToString(hash)
	return hashString
}
