package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/dy"
	"douyin/internal/hg"
	"douyin/internal/hub"
	"douyin/internal/tiktok"
	"douyin/internal/yt"

	"github.com/egoist/mygo/ui"
)

// newHubApp is a test app with the cross-mode log open beside a settings file.
// The modes it has never entered come up on stub services, as the hub sets
// them up for a search across every source, and TikTok goes nowhere.
func newHubApp(t *testing.T) *app {
	t.Helper()
	// tiktok.New reads its cookies from the config dir: never the user's.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "settings.json")
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	a.loadSettings(file)
	a.openHubLog()
	a.posted = make(chan func(), 64)
	a.newHGService = func(hg.Config) (hg.Service, error) { return &fakeHGService{}, nil }
	a.newBiliService = func(bili.Config) bili.Service { return &stubBiliService{} }
	a.newYTService = func(yt.Config) yt.Service { return &stubYTService{} }
	tt, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := tt.SetProxy("http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	a.tt = tt
	return a
}

// drainPost runs what a worker posted, so a test sees what the window would.
func drainPost(t *testing.T, a *app) {
	t.Helper()
	select {
	case fn := <-a.posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("nothing posted back")
	}
}

// The dock's 历史 opens the merged timeline: the local log first, then what
// the ready modes' own histories answer.
func TestHubHistoryPanel(t *testing.T) {
	a := newHubApp(t)
	a.hub.Record(hub.Item{Source: hub.Douyin, ID: "v1", Title: "抖音看过的视频", Author: "阿三"})
	a.hub.Record(hub.Item{Source: hub.Hongguo, ID: "s1", Title: "红果看过的短剧", Episode: 3, Progress: 10 * time.Second})
	tt := newTester(a)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.hubUI.open || a.hubUI.mode != hubPanelHistory {
		t.Fatal("历史 did not open the panel")
	}
	drainPost(t, a)
	tt.Frame()
	if got := a.hubUI.items; len(got) != 2 {
		t.Fatalf("timeline = %+v", got)
	}
	if !tt.HasText("抖音看过的视频") || !tt.HasText("红果看过的短剧") {
		t.Fatalf("panel texts = %q", tt.Texts())
	}
	// The 红果 chip narrows the timeline to that source alone.
	if err := tt.Click("红果"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.hubUI.filter != hub.Hongguo {
		t.Fatalf("filter = %q", a.hubUI.filter)
	}
	if tt.HasText("抖音看过的视频") || !tt.HasText("红果看过的短剧") {
		t.Fatalf("filtered texts = %q", tt.Texts())
	}
}

// A short video on the timeline is read again by id before it plays: the
// timeline keeps no play address, so the page opened carries the one the site
// gives now, not the bare record.
func TestHubOpenItemFetchesPlayAddress(t *testing.T) {
	a := newHubApp(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/item/detail/" && r.URL.Query().Get("itemId") == "v9" {
			_, _ = w.Write([]byte(`{"statusCode":0,"itemInfo":{"itemStruct":{"id":"v9","desc":"看过","author":{"nickname":"阿四","secUid":"MS4w_a"},"video":{"playAddr":"https://v16.tiktokcdn.com/v9.mp4","duration":10}}}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	tt, err := tiktok.New() // without newHubApp's dead proxy, which this server is behind too
	if err != nil {
		t.Fatal(err)
	}
	tt.SetBaseURLForTest(srv.URL)
	a.tt = tt
	a.mode = modeTikTok // this test app has no TikTok pages to switch to
	a.hubUI.open = true
	a.hubOpenItem(hub.Item{Source: hub.TikTok, ID: "v9", Title: "看过", Author: "阿四"})
	if a.hubUI.open {
		t.Fatal("panel stayed open")
	}
	drainPost(t, a)
	top := a.cur()
	if top == nil || len(top.list) != 1 || top.list[0].v.ID != "v9" || top.list[0].v.PlayURL == "" {
		t.Fatalf("page = %+v", top)
	}
}

// Watching keeps being told to the site when signed in, and lands on the
// cross-mode timeline either way.
func TestMarkWatchedRecordsWithoutLogin(t *testing.T) {
	a := newHubApp(t)
	a.markWatched(dy.Video{ID: "x1", Desc: "带字", Author: "作者", AuthorUID: "9", Cover: "c"})
	got := a.hub.Recent(0)
	if len(got) != 1 {
		t.Fatalf("timeline = %+v", got)
	}
	it := got[0]
	if it.Source != hub.Douyin || it.ID != "x1" || it.Title != "带字" || it.UID != "9" || it.Cover != "c" {
		t.Fatalf("recorded = %+v", it)
	}
	if len(a.watched) != 0 {
		t.Fatalf("signed out, queued to tell: %+v", a.watched)
	}
}

// The search box's dropdown carries the searches every mode shares, and the
// search itself puts its word in that list.
func TestSearchRecordsAndShowsRecent(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("短剧", hub.Hongguo)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("短剧")
	tt.Frame()
	// With the box focused and a word typed, the dropdown offers all sources.
	if err := tt.Click("在所有来源中搜索"); err != nil {
		t.Fatalf("dropdown: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.open || a.hubUI.mode != hubPanelSearch || a.hubUI.query != "短剧" {
		t.Fatalf("panel = %+v", a.hubUI)
	}
}

// 全部来源 reaches the modes this run never entered: each section shows as
// its site answers, a failed one says why.
func TestHubSearchReachesModesNeverEntered(t *testing.T) {
	a := newHubApp(t)
	a.newBiliService = func(bili.Config) bili.Service {
		return &stubBiliService{searchFn: func(context.Context, string, int) ([]bili.Video, bool, error) {
			return []bili.Video{{BVID: "BV1cat", Title: "B站的猫"}}, false, nil
		}}
	}
	a.newYTService = func(yt.Config) yt.Service {
		return &stubYTService{searchFn: func(context.Context, string, string) (yt.FeedPage, error) {
			return yt.FeedPage{Items: []yt.Video{{ID: "ytcat", Title: "YouTube 的猫"}}}, nil
		}}
	}
	tt := newTester(a)
	a.openHubSearch("猫")
	for deadline := time.Now().Add(10 * time.Second); len(a.hubUI.pending) > 0; {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting on %v", a.hubUI.pending)
		}
		drainPost(t, a)
	}
	tt.Frame()
	if !tt.HasText("B站的猫") || !tt.HasText("YouTube 的猫") {
		t.Fatalf("texts = %q", tt.Texts())
	}
	if !tt.HasText("红果") || !tt.HasText("TikTok") {
		t.Fatalf("a source went missing: %q", tt.Texts())
	}
}

// With nothing typed the dropdown lists the recent searches instead of hot
// words, and picking one searches it.
func TestRecentSearchRowsAppearWhenEmpty(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("猫猫", hub.Douyin)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("最近搜索") || !tt.HasText("猫猫") {
		t.Fatalf("texts = %q", tt.Texts())
	}
}

// The search box is one text across the modes: what was typed in Douyin is
// what B站's box searches after switching.
func TestSearchTextFollowsModeSwitch(t *testing.T) {
	a := newHubApp(t)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("猫猫")
	tt.Frame()
	a.switchMode(modeBili)
	tt.Frame()
	if err := tt.Click("搜索"); err != nil {
		t.Fatalf("B站 box: %v", err)
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if got := a.hub.Searches(1); len(got) != 1 || got[0].Text != "猫猫" || got[0].Source != hub.Bili {
		t.Fatalf("B站 searched %+v", got)
	}
}

// A recent search can be forgotten one by one, or all at once, and the
// dropdown stays open while doing so.
func TestForgetRecentSearches(t *testing.T) {
	a := newHubApp(t)
	a.hub.RecordSearch("猫猫", hub.Douyin)
	a.hub.RecordSearch("狗狗", hub.Bili)
	tt := newTester(a)
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除 猫猫"); err != nil {
		t.Fatalf("×: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if tt.HasText("猫猫") || !tt.HasText("狗狗") {
		t.Fatalf("after ×: %q", tt.Texts())
	}
	if err := tt.Click("清空最近搜索"); err != nil {
		t.Fatalf("清空: %v", err)
	}
	tt.Frame()
	if len(a.hub.Searches(0)) != 0 || tt.HasText("最近搜索") {
		t.Fatalf("after 清空: %+v %q", a.hub.Searches(0), tt.Texts())
	}
}

// Every mode's dock carries the same 历史 entry: MyBili's opens the shared
// panel over Bilibili's own pages, and Escape puts it away.
func TestBiliDockOpensHubHistory(t *testing.T) {
	svc := &stubBiliService{recommendFn: func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{AID: 1, BVID: "BV1aa411c7m1", CID: 11, Title: "B站推荐视频"}}, nil
	}}
	a, tt, _ := newBiliTestApp(t, svc)
	a.openHubLog()
	a.switchMode(modeBili)
	tt.Frame()
	if err := tt.Click("历史"); err != nil {
		t.Fatalf("dock 历史: %v, texts %q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hubUI.open || a.mode != modeBili {
		t.Fatalf("panel = %+v in mode %v", a.hubUI, a.mode)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.hubUI.open {
		t.Fatal("Escape left the panel open")
	}
}
