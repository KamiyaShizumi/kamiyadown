//go:build kamiyadown_qa

package bilibili

import (
	"net"
	"net/url"
	"os"
	"strings"
)

// rewriteQABiliURL is compiled ONLY with -tags kamiyadown_qa for isolated
// loopback synthetic end-to-end tests. Non-loopback overrides are rejected.
func rewriteQABiliURL(rawURL string) (string, bool) {
	override := strings.TrimSpace(os.Getenv("KAMIYADOWN_QA_BILI_UPSTREAM"))
	if override == "" {
		return rawURL, false
	}
	base, err := url.Parse(override)
	if err != nil || base.Scheme != "http" || base.Host == "" || base.User != nil {
		return rawURL, false
	}
	host := base.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return rawURL, false
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return rawURL, false
	}
	th := strings.ToLower(target.Hostname())
	switch th {
	case "api.bilibili.com", "passport.bilibili.com", "b23.tv":
		target.Scheme = base.Scheme
		target.Host = base.Host
		return target.String(), true
	default:
		return rawURL, false
	}
}
