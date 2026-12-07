package bili

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// pgcTestServer answers path with body and keeps each request's form or
// query by path.
func pgcTestServer(t *testing.T, bodies map[string]string) (*Client, func(path string) url.Values) {
	t.Helper()
	var mu sync.Mutex
	got := map[string]url.Values{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		mu.Lock()
		got[r.URL.Path] = r.Form
		mu.Unlock()
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	c := New(Config{BaseURL: srv.URL, HTTPClient: srv.Client()})
	c.SetSession(Session{SESSDATA: "SESS1", BiliJCT: "CSRF1", Account: Account{MID: 77}})
	return c, func(path string) url.Values {
		mu.Lock()
		defer mu.Unlock()
		return got[path]
	}
}

// A Bangumi episode's progress goes out as the web player's type=4
// heartbeat, which keeps the season's 上次看到, as well as to history.
func TestReportProgressSendsPGCHeartbeat(t *testing.T) {
	t.Parallel()
	ok := `{"code":0,"message":"0"}`
	c, req := pgcTestServer(t, map[string]string{"/x/click-interface/web/heartbeat": ok, "/x/v2/history/report": ok})
	ctx := context.Background()

	err := c.ReportProgress(ctx, WatchProgress{AID: 3, CID: 2003, SeasonID: 47836, EPID: 1003, Kind: 4, Progress: 600 * time.Second, Duration: 24 * time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	hb := req("/x/click-interface/web/heartbeat")
	for k, v := range map[string]string{"aid": "3", "cid": "2003", "epid": "1003", "sid": "47836", "type": "4", "sub_type": "4", "played_time": "600", "video_duration": "1440", "csrf": "CSRF1"} {
		if hb.Get(k) != v {
			t.Errorf("heartbeat %s = %q, want %q (form %v)", k, hb.Get(k), v, hb)
		}
	}
	if h := req("/x/v2/history/report"); h.Get("progress") != "600" || h.Get("aid") != "3" {
		t.Errorf("history report = %v", h)
	}

	// Watched through, it says so as the web player does.
	if err := c.ReportProgress(ctx, WatchProgress{AID: 3, CID: 2003, SeasonID: 47836, EPID: 1003, Progress: 24 * time.Minute, Duration: 24 * time.Minute}); err != nil {
		t.Fatal(err)
	}
	if hb := req("/x/click-interface/web/heartbeat"); hb.Get("played_time") != "-1" || hb.Get("sub_type") != "1" {
		t.Errorf("finished heartbeat = %v, want played_time=-1 sub_type=1", hb)
	}
}

// A plain video keeps to history alone.
func TestReportProgressPlainVideoSkipsHeartbeat(t *testing.T) {
	t.Parallel()
	c, req := pgcTestServer(t, map[string]string{"/x/v2/history/report": `{"code":0}`})
	if err := c.ReportProgress(context.Background(), WatchProgress{AID: 1, CID: 2, Progress: time.Minute}); err != nil {
		t.Fatal(err)
	}
	if req("/x/click-interface/web/heartbeat") != nil {
		t.Fatal("a plain video sent a PGC heartbeat")
	}
}

func TestPGCUserStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		want       PGCUserStatus
	}{
		{"followed, stopped mid-episode", `{"code":0,"result":{"follow":1,"progress":{"last_ep_id":1003,"last_ep_index":"3","last_time":600}}}`,
			PGCUserStatus{Follow: true, LastEPID: 1003, LastTime: 10 * time.Minute}},
		{"watched through", `{"code":0,"result":{"follow":0,"progress":{"last_ep_id":"1001","last_time":-1}}}`,
			PGCUserStatus{LastEPID: 1001, LastTime: -time.Second}},
		{"never played", `{"code":0,"result":{"follow":1}}`, PGCUserStatus{Follow: true}},
	} {
		c, req := pgcTestServer(t, map[string]string{"/pgc/view/web/season/user/status": tc.body})
		got, err := c.PGCUserStatus(context.Background(), 47836)
		if err != nil || got != tc.want {
			t.Errorf("%s: PGCUserStatus = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
		if q := req("/pgc/view/web/season/user/status"); q.Get("season_id") != "47836" {
			t.Errorf("%s: query = %v", tc.name, q)
		}
	}
	signedOut := New(Config{BaseURL: "http://127.0.0.1:1"})
	if _, err := signedOut.PGCUserStatus(context.Background(), 1); err == nil {
		t.Error("signed out: want an error, not a request")
	}
}
