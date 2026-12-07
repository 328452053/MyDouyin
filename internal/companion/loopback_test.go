package companion

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
)

// A port arriving one byte per read is granted whole, never cut short.
func TestGrantScannerGrantsPortsSplitAcrossReads(t *testing.T) {
	var got []string
	g := &grantScanner{
		ReadCloser: io.NopCloser(iotest.OneByteReader(strings.NewReader(`{"url":"http://127.0.0.1:19979/chunk","sub":"http:\/\/localhost:9978"}`))),
		left:       maxGrantScan,
		grant:      func(p string) { got = append(got, p) },
	}
	if _, err := io.ReadAll(g); err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		if p != "19979" && p != "9978" {
			t.Fatalf("granted %q (all: %v)", p, got)
		}
	}
	if !strings.Contains(strings.Join(got, ","), "19979") || !strings.Contains(strings.Join(got, ","), "9978") {
		t.Fatalf("granted %v, want 19979 and 9978", got)
	}
}

// A relative redirect from a relayed loopback service comes back absolute on
// that service, so the TV relays it again.
func TestLoopbackRelayMakesRelativeRedirectsAbsolute(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/real.m3u8?t=1", http.StatusFound)
	}))
	defer media.Close()
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"url":"`+media.URL+`/play"}`)
	}))
	defer engine.Close()
	_, c := startPair(t, Handlers{EngineURL: func(context.Context) (string, error) { return engine.URL, nil }})
	resp, err := http.Get(c.EngineURL() + "/spider/call")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	mu, _ := url.Parse(media.URL)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err = noFollow.Get(c.EngineURL() + "/" + LoopbackSegment + "/" + mu.Port() + "/play")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if want := media.URL + "/real.m3u8?t=1"; resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != want {
		t.Fatalf("relayed redirect = %d %q, want 302 %q", resp.StatusCode, resp.Header.Get("Location"), want)
	}
}
