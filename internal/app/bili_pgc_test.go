package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
	"douyin/internal/media"
)

func pgcTestSeason() bili.PGCSeason {
	return bili.PGCSeason{
		SeasonID: 47836, Title: "测试番剧", Kind: 1,
		Episodes: []bili.PGCEpisode{
			{EPID: 1001, AID: 1, CID: 2001, BVID: "BV1ep1000001", Title: "1", Duration: 24 * time.Minute},
			{EPID: 1002, AID: 2, CID: 2002, BVID: "BV1ep2000002", Title: "2", Duration: 24 * time.Minute},
			{EPID: 1003, AID: 3, CID: 2003, BVID: "BV1ep3000003", Title: "3", Duration: 24 * time.Minute},
		},
	}
}

// A season picks up at the later episode either side saw, the further place
// within one, and past an episode watched to its last seconds.
func TestPGCResumeAt(t *testing.T) {
	t.Parallel()
	eps := pgcTestSeason().Episodes
	local := func(ref int64, pos time.Duration) *hub.Item {
		return &hub.Item{Source: hub.Bili, ID: "ss47836", Ref: ref, Progress: pos, Duration: 24 * time.Minute}
	}
	cloud := func(ep int64, at time.Duration) *bili.PGCUserStatus {
		return &bili.PGCUserStatus{LastEPID: ep, LastTime: at}
	}
	for _, tc := range []struct {
		name   string
		local  *hub.Item
		cloud  *bili.PGCUserStatus
		want   pgcSpot
		wantOK bool
	}{
		{"nothing known", nil, nil, pgcSpot{}, false},
		{"local only", local(1003, 10*time.Minute), nil, pgcSpot{2, 10 * time.Minute}, true},
		{"cloud only, signed in elsewhere", nil, cloud(1002, 5*time.Minute), pgcSpot{1, 5 * time.Minute}, true},
		{"later episode stands", local(1002, 20*time.Minute), cloud(1003, time.Minute), pgcSpot{2, time.Minute}, true},
		{"same episode, further place", local(1002, 3*time.Minute), cloud(1002, 9*time.Minute), pgcSpot{1, 9 * time.Minute}, true},
		{"within 5s of the end moves on", local(1001, 24*time.Minute-4*time.Second), nil, pgcSpot{1, 0}, true},
		{"cloud watched through moves on", nil, cloud(1001, -time.Second), pgcSpot{1, 0}, true},
		{"last episode watched through starts it over", local(1003, 24*time.Minute), nil, pgcSpot{2, 0}, true},
		{"first episode at its start is nothing to pick up", local(1001, 0), nil, pgcSpot{}, false},
		{"older record by number", &hub.Item{Episode: 2, Progress: time.Minute}, nil, pgcSpot{1, time.Minute}, true},
		{"episode no longer listed", local(9999, time.Minute), nil, pgcSpot{}, false},
	} {
		got, ok := pgcResumeAt(eps, tc.local, tc.cloud)
		if ok != tc.wantOK || (ok && got != tc.want) {
			t.Errorf("%s: pgcResumeAt = %+v, %v; want %+v, %v", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func newPGCResumeApp(t *testing.T, svc *stubBiliService) (*app, *ui.Tester, *biliOpenedPlayers) {
	t.Helper()
	svc.pgcDetailFn = func(context.Context, int64, int64) (bili.PGCSeason, error) { return pgcTestSeason(), nil }
	a, tt, opened := newBiliTestApp(t, svc)
	a.openBiliStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 24 * time.Minute, volume: 1, speed: 1}
		opened.add(fp)
		return players{vp: fp}, nil
	}
	a.hub, _ = hub.OpenLog("")
	a.switchMode(modeBili)
	a.bili.signedIn = svc.loggedIn
	return a, tt, opened
}

// Opened from a card, a season waits for B站's word, picks up where it was
// left, says so once the picture shows, and 从头播放 takes the episode back
// to its start (#302).
func TestBiliPGCOpensWhereLeft(t *testing.T) {
	t.Parallel()
	asked := make(chan int64, 1)
	svc := &stubBiliService{loggedIn: true}
	svc.pgcStatusFn = func(_ context.Context, sid int64) (bili.PGCUserStatus, error) {
		asked <- sid
		return bili.PGCUserStatus{Follow: true, LastEPID: 1003, LastTime: 10 * time.Minute}, nil
	}
	var mu sync.Mutex
	var reported []bili.WatchProgress
	svc.reportProgFn = func(_ context.Context, w bili.WatchProgress) error {
		mu.Lock()
		reported = append(reported, w)
		mu.Unlock()
		return nil
	}
	a, tt, opened := newPGCResumeApp(t, svc)
	// This machine saw an earlier episode; B站 saw the third.
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1001, Episode: 1, Progress: 20 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 0, "测试番剧", "")
	waitUntil(t, a, tt, "third episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if sid := <-asked; sid != 47836 {
		t.Fatalf("user/status asked for season %d", sid)
	}
	bp := a.bili.player
	if bp.pgcEpIdx != 2 {
		t.Fatalf("pgcEpIdx = %d, want 2 (第3话)", bp.pgcEpIdx)
	}
	fp := opened.at(opened.len() - 1)
	if seeks := fp.seekLog(); len(seeks) == 0 || seeks[len(seeks)-1] != 10*time.Minute {
		t.Fatalf("seeks = %v, want one to 10:00", seeks)
	}
	waitUntil(t, a, tt, "hint shown", func() bool { return tt.HasText("已为您定位到上次播放 第3话 10:00") })
	if got := english("已为您定位到上次播放 第3话 10:00"); got != "Picked up where you left off: Episode 3 10:00" {
		t.Fatalf("English hint = %q", got)
	}

	if err := tt.Click("从头播放"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if seeks := fp.seekLog(); seeks[len(seeks)-1] != 0 {
		t.Fatalf("从头播放 seeks = %v, want the last at 0", seeks)
	}
	if tt.HasText("从头播放") {
		t.Fatal("hint still shown after 从头播放")
	}

	// What it reports goes to B站 as the season's episode.
	a.biliReportProgress(bp, 30*time.Second, true)
	waitUntil(t, a, tt, "progress reported", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(reported) > 0 && reported[len(reported)-1].Progress == 30*time.Second
	})
	mu.Lock()
	w := reported[len(reported)-1]
	mu.Unlock()
	if w.SeasonID != 47836 || w.EPID != 1003 || w.Kind != 1 || w.AID != 3 || w.CID != 2003 || w.Progress != 30*time.Second {
		t.Fatalf("reported %+v", w)
	}
	if it, ok := a.hub.Get(hub.Bili, "ss47836"); !ok || it.Ref != 1003 || it.Episode != 3 || it.Progress != 30*time.Second {
		t.Fatalf("local record = %+v, %v", it, ok)
	}
}

// An episode named, as from 选集, a history entry or 分屏, plays as asked,
// whatever was last watched, and says nothing.
func TestBiliPGCNamedEpisodeIsNotResumed(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{loggedIn: true}
	svc.pgcStatusFn = func(context.Context, int64) (bili.PGCUserStatus, error) {
		return bili.PGCUserStatus{LastEPID: 1003, LastTime: 10 * time.Minute}, nil
	}
	a, tt, opened := newPGCResumeApp(t, svc)
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1002, Progress: 5 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 1001, "测试番剧", "")
	waitUntil(t, a, tt, "first episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if bp := a.bili.player; bp.pgcEpIdx != 0 {
		t.Fatalf("pgcEpIdx = %d, want 0", bp.pgcEpIdx)
	}
	if seeks := opened.at(0).seekLog(); len(seeks) != 0 {
		t.Fatalf("seeks = %v, want none", seeks)
	}
	tt.Frame()
	if tt.HasText("从头播放") {
		t.Fatal("a named episode showed the resume hint")
	}
}

// Signed out, the season picks up from this machine alone, without asking B站.
func TestBiliPGCSignedOutResumesFromLocal(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{}
	svc.pgcStatusFn = func(context.Context, int64) (bili.PGCUserStatus, error) {
		t.Error("asked user/status while signed out")
		return bili.PGCUserStatus{}, nil
	}
	a, tt, _ := newPGCResumeApp(t, svc)
	a.hub.Record(hub.Item{Source: hub.Bili, ID: "ss47836", Ref: 1002, Progress: 7 * time.Minute, Duration: 24 * time.Minute})

	a.biliOpenPGC(47836, 0, "测试番剧", "")
	waitUntil(t, a, tt, "second episode playing", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if bp := a.bili.player; bp.pgcEpIdx != 1 || bp.pgcHint.at != 7*time.Minute {
		t.Fatalf("pgcEpIdx = %d hint = %+v, want 1 at 7:00", bp.pgcEpIdx, bp.pgcHint)
	}
}
