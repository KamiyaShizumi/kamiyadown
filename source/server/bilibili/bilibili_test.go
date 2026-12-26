// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package bilibili

import (
	"kamiyadown/util"
	"context"
	"errors"
	"io"
	_ "modernc.org/sqlite"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type observedBody struct {
	io.Reader
	closed *atomic.Int32
}

func (b *observedBody) Close() error { b.closed.Add(1); return nil }
func fixtureClient(body string, status int, closed *atomic.Int32, inspect func(*http.Request)) *BiliClient {
	return &BiliClient{SESSDATA: "fixture-session", HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(r)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: &observedBody{strings.NewReader(body), closed}, ContentLength: int64(len(body)), Request: r}, nil
	})}}
}
func TestAPIResponsesClosed(t *testing.T) {
	for _, name := range []string{"video", "season", "play", "invalid-json", "invalid-key"} {
		t.Run(name, func(t *testing.T) {
			var closed atomic.Int32
			body := `{"code":0,"data":{},"result":{}}`
			if name == "invalid-json" {
				body = "not json"
			}
			client := fixtureClient(body, 200, &closed, nil)
			var err error
			switch name {
			case "video":
				_, err = client.GetVideoInfo("BV1KX4y1V7sA")
			case "season":
				_, err = client.GetSeasonInfo(1, 0)
			case "play":
				_, err = client.GetPlayInfo("BV1KX4y1V7sA", 123)
			case "invalid-json":
				_, err = client.GetVideoInfo("BV1KX4y1V7sA")
			case "invalid-key":
				_, err = client.getWbiKeyRemote()
			}
			if name != "invalid-json" && name != "invalid-key" && err != nil {
				t.Fatal(err)
			}
			if (name == "invalid-json" || name == "invalid-key") && err == nil {
				t.Fatal("malformed response accepted")
			}
			if closed.Load() != 1 {
				t.Fatalf("response body closed %d times", closed.Load())
			}
		})
	}
}
func TestSignedURLPreservedAndCookieScoped(t *testing.T) {
	var closed atomic.Int32
	raw := "https://cdn.example/media?z=last&signature=a%2fb%20c&z=second"
	client := fixtureClient("media", 200, &closed, func(r *http.Request) {
		if r.URL.String() != raw {
			t.Errorf("signed URL changed: %s", r.URL)
		}
		if r.Header.Get("Cookie") != "" {
			t.Fatal("session cookie sent outside Bilibili")
		}
	})
	response, err := client.StreamGET(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	client.HTTPClient = fixtureClient("{}", 200, &closed, func(r *http.Request) {
		if r.Header.Get("Cookie") != "SESSDATA=fixture-session" {
			t.Fatal("API login cookie missing")
		}
		if r.URL.Query().Get("original") != "1" || r.URL.Query().Get("cid") != "2" {
			t.Fatal("existing query lost")
		}
	}).HTTPClient
	response, err = client.SimpleGET("https://api.bilibili.com/test?original=1", map[string]string{"cid": "2"})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
}
func TestHTTPErrorClosesResponse(t *testing.T) {
	var closed atomic.Int32
	client := fixtureClient("error", 403, &closed, nil)
	if _, err := client.SimpleGET("https://api.bilibili.com/test", nil); err == nil {
		t.Fatal("403 accepted")
	}
	if closed.Load() != 1 {
		t.Fatal("error response leaked")
	}
}
func TestRedirectDoesNotForwardSession(t *testing.T) {
	request := httptest.NewRequest("GET", "http://other.example/file", nil)
	request.Header.Set("Cookie", "SESSDATA=fixture-session")
	if err := checkRedirect(request, []*http.Request{{}}); err != nil {
		t.Fatal(err)
	}
	if request.Header.Get("Cookie") != "" {
		t.Fatal("redirect leaked session")
	}
}
func TestHTTPConnectionsReused(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"code":0,"data":{}}`)) }))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	client := &BiliClient{}
	for i := 0; i < 4; i++ {
		response, err := client.SimpleGET(server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
	}
	if connections.Load() != 1 {
		t.Fatalf("created %d connections for four requests", connections.Load())
	}
}
func TestAPIRequestCancelledWithParent(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &BiliClient{Context: ctx}
	done := make(chan error, 1)
	go func() {
		response, err := client.SimpleGET(server.URL, nil)
		if response != nil {
			response.Body.Close()
		}
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("parent cancellation lost: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled API request kept running")
	}
}
func TestSessionStorageIsolated(t *testing.T) {
	db, err := util.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY,value TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err = SaveSessdata(db, "fixture-only"); err != nil {
		t.Fatal(err)
	}
	session, err := GetSessdata(db)
	if err != nil || session != "fixture-only" {
		t.Fatal("session round-trip failed")
	}
	if err = SaveSessdata(db, ""); err != nil {
		t.Fatal(err)
	}
}

func TestHighSpecPlayInfoNormalization(t *testing.T) {
	var closed atomic.Int32
	payload := `{"code":0,"data":{"timelength":120000,"accept_quality":[127,126,125,120],"dash":{"video":[{"id":126,"base_url":"https://upos.example/dv.m4s","backup_url":["https://mcdn.example/dv.m4s"],"codecs":"dvh1.08.08","codecid":12}],"audio":[{"id":30280,"baseUrl":"https://upos.example/aac.m4s"}],"dolby":{"type":2,"audio":[{"id":30250,"baseUrl":"https://upos.example/ec3.m4s","codecs":"ec-3"}]},"flac":{"display":false,"audio":null}}}}`
	client := fixtureClient(payload, 200, &closed, nil)
	info, err := client.GetPlayInfo("BV1KX4y1V7sA", 123)
	if err != nil {
		t.Fatal(err)
	}
	if info.Dash == nil || info.Dash.Duration != 120 {
		t.Fatalf("expected normalized duration 120, got %+v", info.Dash)
	}
	if info.Dash.Video[0].BaseURL != "https://upos.example/dv.m4s" || len(info.Dash.Video[0].BackupURL) != 1 {
		t.Fatalf("snake_case URLs not normalized: %+v", info.Dash.Video[0])
	}
	if info.Dash.Dolby == nil || len(info.Dash.Dolby.Audio) != 1 || info.Dash.Dolby.Audio[0].ID != 30250 {
		t.Fatalf("dolby audio missing: %+v", info.Dash.Dolby)
	}
	if info.Dash.Flac == nil || info.Dash.Flac.Audio != nil {
		t.Fatalf("expected nil flac audio when null, got %+v", info.Dash.Flac)
	}
}
