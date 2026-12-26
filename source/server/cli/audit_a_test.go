// SPDX-License-Identifier: AGPL-3.0-only
package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"kamiyadown/common"
	"kamiyadown/service"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuditA_LoopbackRestrictionRejectsRemoteURLs(t *testing.T) {
	for _, bad := range []string{
		"http://example.com:8098",
		"http://192.168.1.10:8098",
		"https://10.0.0.5:8098",
		"ftp://127.0.0.1:8098",
	} {
		if _, err := NewClient(bad, 5*time.Second); err == nil {
			t.Fatalf("expected NewClient(%q) to reject non-loopback/non-http URL", bad)
		}
		var stdout, stderr bytes.Buffer
		code := Run([]string{"--server", bad, "health"}, Env{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr})
		if code != ExitUsage || !strings.Contains(stdout.String(), "INVALID_SERVER") {
			t.Fatalf("expected INVALID_SERVER for --server %s, got code=%d out=%s", bad, code, stdout.String())
		}
	}

	t.Setenv("KAMIYADOWN_SERVER", "http://192.168.1.99:8098")
	var stdout, stderr bytes.Buffer
	code := Run([]string{"health"}, Env{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr})
	if code != ExitUsage || !strings.Contains(stdout.String(), "INVALID_SERVER") {
		t.Fatalf("expected INVALID_SERVER for KAMIYADOWN_SERVER, got code=%d out=%s", code, stdout.String())
	}
}

func TestAuditA_LocalhostAndIPv6Normalization(t *testing.T) {
	c1, err := NewClient("http://localhost:18098/", 5*time.Second)
	if err != nil {
		t.Fatalf("expected localhost accepted: %v", err)
	}
	if c1.BaseURL != "http://127.0.0.1:18098" {
		t.Fatalf("expected localhost normalized to 127.0.0.1, got %q", c1.BaseURL)
	}
	c2, err := NewClient("http://[::1]:18098/", 5*time.Second)
	if err != nil {
		t.Fatalf("expected IPv6 loopback accepted: %v", err)
	}
	if c2.BaseURL != "http://[::1]:18098" {
		t.Fatalf("expected IPv6 loopback preserved, got %q", c2.BaseURL)
	}
}

func TestAuditA_FreshDataDirNeverFallsThroughTo8098(t *testing.T) {
	t.Setenv("KAMIYADOWN_SERVER", "")
	freshDir := t.TempDir()
	got := ResolveDefaultServerURL(freshDir)
	if strings.HasSuffix(got, ":8098") {
		t.Fatalf("fresh explicit --data-dir must NOT fall through to live port 8098, got %s", got)
	}
	if _, _, ok := isLoopbackURL(got); !ok {
		t.Fatalf("expected loopback URL for fresh data dir, got %s", got)
	}
}

func TestAuditA_StrictHealthIdentityRejectsFakeRedirectVersionDataDir(t *testing.T) {
	ctx := context.Background()
	wantID := service.ComputeDataDirID(t.TempDir())

	cases := []struct {
		name    string
		handler http.HandlerFunc
		wantID  string
		wantOK  bool
		wantErr bool
	}{
		{
			name: "fake_200_wrong_service",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"ok":true,"status":"some-other-app"}`))
			},
			wantErr: true,
		},
		{
			name: "redirect_302_rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "http://127.0.0.1:8098/api/health", http.StatusFound)
			},
			wantErr: true,
		},
		{
			name: "wrong_version_rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"v0.0.1"}}`))
			},
			wantErr: true,
		},
		{
			name: "wrong_datadir_rejected",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","dataDirId":"deadbeef"}}`, common.VersionTag)))
			},
			wantID:  wantID,
			wantErr: true,
		},
		{
			name: "matching_identity_accepted",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","protocolVersion":%d,"dataDirId":"%s"}}`, common.VersionTag, service.ProtocolVersion, wantID)))
			},
			wantID: wantID,
			wantOK: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			ok, err := ProbeBackendHealth(ctx, srv.URL, tc.wantID, time.Second)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want=%v err=%v", ok, tc.wantOK, err)
			}
			if tc.wantErr {
				var incompat *IncompatibleBackendError
				if !errors.As(err, &incompat) {
					t.Fatalf("expected IncompatibleBackendError, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
		})
	}
}
