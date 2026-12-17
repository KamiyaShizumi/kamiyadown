package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStartupRejectsNonLocalOrForeignOrigin(t *testing.T) {
	tests := []struct {
		address, origin, fetchSite string
		allowed                    bool
	}{
		{"127.0.0.1:1234", "http://127.0.0.1:8098", "same-origin", true},
		{"[::1]:1234", "", "", true},
		{"192.168.1.20:1234", "", "", false},
		{"127.0.0.1:1234", "https://untrusted.example", "", false},
		{"127.0.0.1:1234", "", "cross-site", false},
		{"invalid", "", "", false},
	}
	for _, test := range tests {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8098/api/setStartup", strings.NewReader(`{"enabled":true}`))
		request.RemoteAddr = test.address
		request.Header.Set("Origin", test.origin)
		request.Header.Set("Sec-Fetch-Site", test.fetchSite)
		if got := localStartupRequest(request); got != test.allowed {
			t.Errorf("%+v got %v", test, got)
		}
	}
}
func TestStartupInvalidWritesHaveNoSideEffects(t *testing.T) {
	for _, body := range []string{`{}`, `{"enabled":"true"}`, `{"enabled":null}`, `{"enabled":true,"other":1}`, `{"enabled":true} {}`} {
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8098/api/setStartup", strings.NewReader(body))
		request.RemoteAddr = "127.0.0.1:1234"
		response := httptest.NewRecorder()
		setStartup(response, request)
		if !strings.Contains(response.Body.String(), `"success":false`) {
			t.Errorf("invalid write accepted: %s -> %s", body, response.Body.String())
		}
	}
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8098/api/setStartup?enabled=true", nil)
	response := httptest.NewRecorder()
	setStartup(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET allowed to mutate settings: %d", response.Code)
	}
}

func TestStartupRejectsReboundHost(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "http://attacker.invalid:8098/api/setStartup", strings.NewReader(`{"enabled":true}`))
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("Origin", "http://attacker.invalid:8098")
	if localStartupRequest(request) {
		t.Fatal("non-local host was allowed to change Windows startup")
	}
}
