package lan

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCorrespondingSourceStaticBeforeConsent(t *testing.T) {
	d := t.TempDir()
	files := map[string]string{"source-offer.html": "<h1>Source offer</h1>", "corresponding-source.zip": "synthetic-source-bytes"}
	for n, v := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := &Manager{staticDir: d}
	h := m.RoutesForTest("127.0.0.1:18615")
	for n, v := range files {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18615/"+n, nil)
		req.RemoteAddr = "192.168.2.20:50000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != v {
			t.Fatalf("%s: %d %q", n, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodHead, "http://127.0.0.1:18615/corresponding-source.zip", nil)
	req.RemoteAddr = "192.168.2.20:50000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") == "" || rec.Body.Len() != 0 {
		t.Fatal("invalid source HEAD response")
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18615/claim", nil)
	req.RemoteAddr = "192.168.2.20:50000"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/source-offer.html") {
		t.Fatal("claim interface lacks source offer")
	}
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18615/corresponding-source.zip", nil)
	req.RemoteAddr = "8.8.8.8:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatal("LAN boundary changed")
	}
}

func TestPrivateInterfaceEnumerationUnavailableFallsBackToLoopbackOnly(t *testing.T) {
	got, err := listPrivateInterfaces(func() ([]net.Interface, error) {
		return nil, errors.New("test: network enumeration denied")
	})
	if err != nil || len(got) != 1 || !got[0].Loopback || got[0].IP != "127.0.0.1" || got[0].ConnectionType != "loopback" {
		t.Fatalf("expected exactly explicit loopback on enumeration failure: %+v, %v", got, err)
	}
	if IsAllowedRemoteAddr("8.8.8.8:12345") || IsAllowedBindIP("8.8.8.8") == nil || IsAllowedBindIP("0.0.0.0") == nil {
		t.Fatal("public/broad bind restrictions must stay closed")
	}
}
