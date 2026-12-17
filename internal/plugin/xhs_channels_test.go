package plugin

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// openXHSAt compiles the xhs bundle against a fake edith/so server.
func openXHSAt(t *testing.T, h http.Handler) *scriptInstance {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	sub, err := fs.Sub(builtinFS, "builtin/xhs")
	if err != nil {
		t.Fatal(err)
	}
	m, err := readManifestFromFS(sub, true, "")
	if err != nil {
		t.Fatal(err)
	}
	m.Network.BaseURL = srv.URL
	cp, err := compilePluginFS(m, sub)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := newScriptInstance(m, RuntimeConfig{BaseURL: srv.URL}, nil, cp)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inst.Close() })
	return inst
}

// The 频道 tab sends its category as filters.category and pages by number;
// each page must request that category and continue from the previous
// page's cursor_score instead of refreshing the recommend feed. Feed cards
// carry display_title, not title.
func TestXHSExploreChannelFollowsCategoryAndCursor(t *testing.T) {
	type req struct{ Category, Cursor string }
	var (
		mu   sync.Mutex
		seen []req
	)
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/sns/web/v1/homefeed" {
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
			return
		}
		var body struct {
			Category string `json:"category"`
			Cursor   string `json:"cursor_score"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		seen = append(seen, req{body.Category, body.Cursor})
		n := len(seen)
		mu.Unlock()
		next := "c" + string(rune('0'+n))
		_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"cursor_score":"` + next + `","has_more":true,"items":[
			{"id":"66f000000000000000000001","xsec_token":"T=","note_card":{"type":"normal","display_title":"露营清单","user":{"nickname":"n"}}}]}}`))
	}))
	ctx := context.Background()
	for page := 1; page <= 2; page++ {
		pg, err := inst.BrowseCatalog(ctx, BrowseQuery{Kind: "explore", Page: page, Filters: map[string]string{"category": "food"}})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(pg.Cards) != 1 || !pg.HasMore || pg.Cards[0].Title != "露营清单" {
			t.Fatalf("page %d = %+v", page, pg)
		}
	}
	want := []req{{"homefeed.food_v3", ""}, {"homefeed.food_v3", "c1"}}
	if len(seen) != len(want) || seen[0] != want[0] || seen[1] != want[1] {
		t.Fatalf("homefeed requests = %+v, want %+v", seen, want)
	}
}

// qrPoll can land on a different pool worker than qrStart (any concurrent
// hook call takes the idle one); the session must still be found.
func TestXHSQRPollOnAnotherWorker(t *testing.T) {
	inst := openXHSAt(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sns/web/v1/login/qrcode/create":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"qr_id":"q1","code":"k1","url":"https://xhslink.com/q1"}}`))
		case "/api/qrcode/userinfo":
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{"codeStatus":1}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"success":true,"data":{}}`))
		}
	}))
	ctx := context.Background()
	start, err := inst.QRSessionStart(ctx)
	if err != nil {
		t.Fatalf("QRSessionStart: %v", err)
	}
	busy, err := inst.acquireWorker() // the worker qrStart ran on
	if err != nil {
		t.Fatal(err)
	}
	defer inst.releaseWorker(busy, false)
	poll, err := inst.QRSessionPoll(ctx, start.SessionID)
	if err != nil {
		t.Fatalf("QRSessionPoll: %v", err)
	}
	if poll.Status != "scanned" {
		t.Fatalf("poll on a second worker = %+v, want scanned", poll)
	}
}
