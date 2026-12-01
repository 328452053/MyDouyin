package app

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"douyin/internal/hg"
)

// A season to come: its detail page offers the reservation where it said
// 暂未上线, and the season pills say it is reserved.
func TestHGReserveUpcomingSeason(t *testing.T) {
	svc := &stubHGService{
		getSeriesFn: func(_ context.Context, id string) (hg.Series, error) {
			return hg.Series{ID: id, Title: "逆袭千金", ReleaseStatus: hg.ReleaseUpcoming}, nil
		},
		episodesFn: func(context.Context, string) ([]hg.Episode, error) { return nil, nil },
		seasonsFn: func(context.Context, string) ([]hg.Season, error) {
			return []hg.Season{
				{SeriesID: "2001", Label: "第1季", EpisodeCount: 80, ReleaseStatus: hg.ReleaseReleased},
				{SeriesID: "2002", Label: "第2季", ReleaseStatus: hg.ReleaseUpcoming, StatusText: "待上线"},
			}, nil
		},
		newReleasesFn: func(context.Context, string, string) (hg.NewReleasePage, error) {
			return hg.NewReleasePage{Items: []hg.Series{{ID: "2002", Title: "逆袭千金", ReleaseStatus: hg.ReleaseUpcoming, StatusText: "12-03上线"}}}, nil
		},
	}
	a, tt := newHGTestApp(t, svc)
	a.switchMode(modeHongguo)
	tt.Frame()
	publish := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	a.hgOpenDetail(hg.Series{ID: "2002", Title: "逆袭千金", ReleaseStatus: hg.ReleaseUpcoming, StatusText: "预计12月3日上线", PublishAt: publish})
	tt.Frame()
	waitUntil(t, a, tt, "seasons loaded", func() bool { return tt.HasText("第2季 · 待上线") })
	if tt.HasText("暂未上线") && !tt.HasText("预约上线提醒") {
		t.Fatalf("detail still offers only 暂未上线: %q", tt.Texts())
	}

	if err := tt.Click("预约上线提醒"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	e, ok := a.hg.res.Get("2002")
	if !ok || e.SeasonLabel != "第2季" || e.ExpectedText != "预计12月3日上线" || !e.ExpectedPublishAt.Equal(publish) || e.Title != "逆袭千金" {
		t.Fatalf("reservation = %+v, %v", e, ok)
	}
	if !tt.HasText("第2季 · 已预约") || !tt.HasText("已预约，上线后会提醒你") {
		t.Fatalf("after reserving: %q", tt.Texts())
	}
	a.hgPop()
	a.hgSelectRoot(hgRootNew)
	tt.Frame()
	waitUntil(t, a, tt, "上新 card marked", func() bool { return tt.HasText("已预约 · 12-03上线") })
	a.hgOpenDetail(hg.Series{ID: "2002", Title: "逆袭千金", ReleaseStatus: hg.ReleaseUpcoming})
	tt.Frame()

	if err := tt.Click("已预约"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := a.hg.res.Get("2002"); ok || !tt.HasText("预约上线提醒") {
		t.Fatalf("unreserve left %v; texts %q", ok, tt.Texts())
	}
}

// The check finds a reserved series out: the user is told once, the dock
// marks 追剧 until it is watched, and 我的预约 lists it to watch above what
// is still to come.
func TestHGReleaseCheck(t *testing.T) {
	var mu sync.Mutex
	var asked [][]string
	svc := &playerStubHGService{}
	svc.batchFn = func(_ context.Context, ids []string) ([]hg.Series, error) {
		mu.Lock()
		asked = append(asked, slices.Clone(ids))
		mu.Unlock()
		return []hg.Series{{ID: "3001", EpisodeCount: 12}, {ID: "3002"}}, nil
	}
	a, tt, _, _ := newHGPlayerTestEnv(t, svc, 90*time.Second)
	a.switchMode(modeHongguo)
	tt.Frame()
	now := time.Now()
	for _, e := range []hg.ReservationEntry{
		{SeriesID: "3001", Title: "神医归来"},
		{SeriesID: "3002", Title: "闪婚总裁", ExpectedText: "预计12月8日上线"},
	} {
		if err := a.hg.res.Reserve(e, now); err != nil {
			t.Fatal(err)
		}
	}

	check := func() {
		t.Helper()
		a.hgCheckReleases(true)
		waitUntil(t, a, tt, "check done", func() bool { return !a.hg.resChecking })
	}
	check()
	if !tt.HasText("预约新剧已上线：《神医归来》") {
		t.Fatalf("no toast: %q", tt.Texts())
	}
	if !tt.HasText("1 部预约已上线") {
		t.Fatalf("no dot on 追剧: %q", tt.Texts())
	}
	check()
	if !tt.HasText("预约的剧还没上线") {
		t.Fatalf("second check: %q, want nothing new", tt.Texts())
	}
	mu.Lock()
	if len(asked) != 2 || !slices.Equal(asked[0], []string{"3001", "3002"}) || !slices.Equal(asked[1], []string{"3002"}) {
		t.Fatalf("asked %v: the first check both, the second only what is still to come", asked)
	}
	mu.Unlock()

	a.hgSelectRoot(hgRootTrack) // the dock's 追剧; 引力场 has a 追剧 of its own
	tt.Frame()
	if err := tt.Click("我的预约 · 1 部上线"); err != nil {
		t.Fatalf("%v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	for _, s := range []string{"1 部待上线 · 1 部已上线", "已上线 · 共12集", "立即观看", "待上线", "预计12月8日上线", "取消预约", "检查上线"} {
		if !tt.HasText(s) {
			t.Fatalf("我的预约 lacks %q: %q", s, tt.Texts())
		}
	}
	if err := tt.Click("立即观看"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if e, _ := a.hg.res.Get("3001"); !e.SeenOnline || a.hg.top() == nil || a.hg.top().kind != hgPagePlayer {
		t.Fatalf("立即观看: seen %v, top %+v", e.SeenOnline, a.hg.top())
	}
	if tt.HasText("1 部预约已上线") {
		t.Fatal("the dot stays after watching")
	}
}

// A click on the release notification opens the series in 红果, from any mode.
func TestHGReleaseNoticeOpensDetail(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	tt.Frame()
	if a.hgOpenReleaseNotice("chat:ada") || a.mode == modeHongguo {
		t.Fatal("another notification opened 红果")
	}
	if !a.hgOpenReleaseNotice(hgReleaseNotice + "4001") {
		t.Fatal("release notification not handled")
	}
	tt.Frame()
	if a.mode != modeHongguo {
		t.Fatalf("mode = %v", a.mode)
	}
	if p := a.hg.top(); p == nil || p.kind != hgPageDetail || p.seriesID != "4001" {
		t.Fatalf("top = %+v", p)
	}
}

// The timer starts 红果 outside it only for reservations still to come.
func TestHGReleaseTick(t *testing.T) {
	asked := make(chan []string, 1)
	svc := &stubHGService{batchFn: func(_ context.Context, ids []string) ([]hg.Series, error) {
		asked <- ids
		return nil, nil
	}}
	a, tt := newHGTestApp(t, svc)
	tt.Frame()
	a.hgReleaseTick()
	if a.hg != nil {
		t.Fatal("the timer started 红果 with nothing reserved")
	}

	res, err := hg.NewReservationStore(filepath.Join(a.hgDir(), hgReservationsFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := res.Reserve(hg.ReservationEntry{SeriesID: "5001", Title: "待上线"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	a.hgReleaseTick()
	select {
	case ids := <-asked:
		if !slices.Equal(ids, []string{"5001"}) {
			t.Fatalf("asked %v", ids)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the timer did not check")
	}
	if a.mode == modeHongguo {
		t.Fatal("the timer switched to 红果")
	}
}
