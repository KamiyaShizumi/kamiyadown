package bilibili

import (
	"fmt"
	"math"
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

const (
	// MaxRepresentableRetryAfterSeconds is the largest whole-second delta representable in time.Duration (9223372036s).
	MaxRepresentableRetryAfterSeconds int64 = math.MaxInt64 / int64(time.Second)
	MaxRepresentableRetryAfter              = time.Duration(MaxRepresentableRetryAfterSeconds) * time.Second
)

type HTTPStatusError struct {
	Code               int
	ContentRange       string
	RetryAfter         time.Duration
	RetryAfterRaw      string
	RetryAfterValid    bool
	RetryAfterOverflow bool
}

func (err *HTTPStatusError) Error() string {
	return fmt.Sprintf("下载服务器返回 HTTP %d", err.Code)
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseRetryAfter(raw string, now time.Time) (dur time.Duration, valid bool, overflow bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false, false
	}
	if isASCIIDigits(raw) {
		trimmed := strings.TrimLeft(raw, "0")
		if trimmed == "" {
			return 0, true, false
		}
		if len(trimmed) > 10 {
			return MaxRepresentableRetryAfter, true, true
		}
		secs, err := strconv.ParseUint(trimmed, 10, 64)
		if err != nil || secs > uint64(MaxRepresentableRetryAfterSeconds) {
			return MaxRepresentableRetryAfter, true, true
		}
		return time.Duration(secs) * time.Second, true, false
	}
	if at, err := http.ParseTime(raw); err == nil {
		if !at.After(now) {
			return 0, true, false
		}
		d := at.Sub(now)
		if d == time.Duration(math.MaxInt64) || at.After(now.Add(MaxRepresentableRetryAfter)) {
			return MaxRepresentableRetryAfter, true, true
		}
		return d, true, false
	}
	return 0, false, false
}
