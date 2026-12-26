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

var ffmpegOnce sync.Once
var ffmpegExecutable string
var ffmpegError error

func GetFFmpegPath() (string, error) {
	ffmpegOnce.Do(func() {
		candidates := []string{os.Getenv("KAMIYADOWN_FFMPEG"), os.Getenv("BILIDOWN_FFMPEG")}
		if path, err := exec.LookPath("ffmpeg"); err == nil {
			candidates = append(candidates, path)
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
		)
		for _, path := range candidates {
			if path == "" {
				continue
			}
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				ffmpegExecutable, ffmpegError = filepath.Abs(path)
				return
			}
		}
		ffmpegError = errors.New("未找到 FFmpeg，请检查 bin 文件夹")
	})
	return ffmpegExecutable, ffmpegError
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
