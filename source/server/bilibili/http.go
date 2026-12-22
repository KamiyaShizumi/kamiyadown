package bilibili

import (
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var wbiImagePattern = regexp.MustCompile(`/bfs/wbi/([a-z0-9]+)\.`)
var sharedTransport = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          64,
	MaxIdleConnsPerHost:   16,
	MaxConnsPerHost:       24,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 20 * time.Second,
}
var mediaTransport = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	DisableCompression:    true,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          128,
	MaxIdleConnsPerHost:   32,
	MaxConnsPerHost:       48,
	ReadBufferSize:        256 * 1024,
	WriteBufferSize:       64 * 1024,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 20 * time.Second,
}
var apiHTTPClient = &http.Client{Transport: sharedTransport, Timeout: 20 * time.Second, CheckRedirect: checkRedirect}

// A whole-file timeout would incorrectly abort large or slow downloads.
var mediaHTTPClient = &http.Client{Transport: mediaTransport, CheckRedirect: checkRedirect}

func cookieHost(host string) bool {
	host = strings.ToLower(host)
	return host == "bilibili.com" || strings.HasSuffix(host, ".bilibili.com")
}
func checkRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return fmt.Errorf("重定向次数过多")
	}
	if !cookieHost(request.URL.Hostname()) {
		request.Header.Del("Cookie")
	}
	return nil
}

type HTTPStatusError struct {
	Code         int
	ContentRange string
	RetryAfter   time.Duration
}

func (err *HTTPStatusError) Error() string {
	return fmt.Sprintf("下载服务器返回 HTTP %d", err.Code)
}

const maxRetryAfterDelay = 60 * time.Second

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		d := time.Duration(secs) * time.Second
		if d > maxRetryAfterDelay {
			return maxRetryAfterDelay
		}
		return d
	}
	if at, err := http.ParseTime(raw); err == nil {
		d := at.Sub(now)
		if d <= 0 {
			return 0
		}
		if d > maxRetryAfterDelay {
			return maxRetryAfterDelay
		}
		return d
	}
	return 0
}
