package app

import (
	"context"
	"image"
	"testing"
	"time"

	"douyin/internal/bili"
	"douyin/internal/media"
)

// #515: Bilibili left dock offers a direct 稍后再看 entry beside 历史 and 下载列表,
// popping any open sub-page, loading Watch Later directly, and keeping 我的 distinct.
func TestBiliDockWatchLaterEntry(t *testing.T) {
	t.Parallel()
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 42, Name: "测试号"},
		watchLaterFn: func(context.Context) ([]bili.Video, error) {
			return []bili.Video{{AID: 901, BVID: "BV1wl0000901", Title: "侧栏稍后再看视频", Duration: 3 * time.Minute}}, nil
		},
		historyFn: func(context.Context, bili.HistoryCursor) (bili.HistoryPage, error) {
			return bili.HistoryPage{Items: []bili.HistoryItem{
				{Video: bili.Video{AID: 902, BVID: "BV1hs0000902", Title: "历史里的视频", Duration: 2 * time.Minute}, Business: "archive"},
			}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.SetSize(1440, 900)
	tt.Frame()
	waitUntil(t, a, tt, "auth checked", func() bool { return a.bili.authChecked && a.bili.signedIn })
	tt.Frame()

	histBtn, okH := tt.Access("历史")
	wlBtn, okW := tt.Access("稍后再看")
	homeBtn, okHome := tt.Access("首页")
	if !okH || !okW || !okHome {
		t.Fatalf("dock entries missing: 历史=%v 稍后再看=%v 首页=%v", okH, okW, okHome)
	}
	if wlBtn.Bounds.X != histBtn.Bounds.X || !(histBtn.Bounds.Y < wlBtn.Bounds.Y && wlBtn.Bounds.Y < homeBtn.Bounds.Y) {
		t.Fatalf("expected 稍后再看 right under 历史 in dock: hist=%+v wl=%+v home=%+v", histBtn.Bounds, wlBtn.Bounds, homeBtn.Bounds)
	}

	// Clicking 稍后再看 in the dock opens Watch Later directly and loads items.
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatalf("click dock 稍后再看: %v", err)
	}
	waitUntil(t, a, tt, "watch later loaded via dock", func() bool {
		return a.bili.root == biliRootMine && a.bili.mine != nil && a.bili.mine.tab == biliMineTabWatchLater && tt.HasText("侧栏稍后再看视频")
	})

	// Clicking 我的 from 稍后再看 switches off Watch Later to History so the two dock entries stay distinct.
	if err := tt.Click("我的"); err != nil {
		t.Fatalf("click dock 我的: %v", err)
	}
	waitUntil(t, a, tt, "mine switched to history", func() bool {
		return a.bili.root == biliRootMine && a.bili.mine.tab == biliMineTabHistory && tt.HasText("历史里的视频")
	})

	// Pushing a sub-page (UP Space) and clicking the dock's 稍后再看 pops the stack and returns to Watch Later.
	a.biliOpenSpace(99, "某UP", "")
	tt.Frame()
	if len(a.bili.stack) != 1 {
		t.Fatalf("expected space sub-page on stack, got %d", len(a.bili.stack))
	}
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatalf("click dock 稍后再看 from sub-page: %v", err)
	}
	tt.Frame()
	if len(a.bili.stack) != 0 || a.bili.root != biliRootMine || a.bili.mine.tab != biliMineTabWatchLater {
		t.Fatalf("expected stack cleared and Watch Later active, stack=%d root=%v tab=%d", len(a.bili.stack), a.bili.root, a.bili.mine.tab)
	}
}

// #516: in immersive stage mode, bili-stage extends to y = 0 so danmaku with
// 占上方黑边 flies from the window's very top edge while the floating top bar
// auto-hides during active playback and reappears on top hover or pause.
func TestBiliImmersiveDanmakuTopEdge(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	open := a.openBiliStream
	a.openBiliStream = func(ctx context.Context, u string, o media.StreamOptions, f bool) (players, error) {
		p, err := open(ctx, u, o, f)
		p.vp = landscapePlayer{p.vp.(*fakeHGVideoPlayer)}
		return p, err
	}
	bp := a.bili.player
	a.biliLoadStream(bp, bp.currentCID(), 0)
	waitUntil(t, a, tt, "landscape stream ready", func() bool { _, ok := bp.pl.vp.(landscapePlayer); return ok })

	a.biliWatchLayout = "immersive"
	bp.drawerOpen = false
	a.dmOverBars = true
	tt.SetSize(1600, 1000) // 16:10 window with 16:9 video -> black bars above & below picture
	tt.Frame()
	tt.Frame()

	// Move pointer away from top bar and let the floating top bar auto-hide.
	tt.Move(800, 500)
	tt.Advance(biliImmTopBarHideDelay + 300*time.Millisecond)
	tt.Frame()

	// Floating top bar is hidden while actively playing away from top.
	if err := tt.Click("经典布局"); err == nil {
		t.Fatal("expected floating top bar auto-hidden while playing away from top")
	}

	// Fly a bright white top-lane bullet and verify pixels appear right at the
	// window's top edge (y < 30, well above topBarHeight = 56).
	fp := bp.pl.vp.(landscapePlayer).fakeHGVideoPlayer
	fp.mu.Lock()
	fp.pos, fp.playing = 10*time.Second, true
	fp.mu.Unlock()
	bp.paused, bp.dmLoading, bp.dmLoaded = false, false, true
	bp.danmaku = []bili.Danmaku{{At: 9500 * time.Millisecond, Text: "最顶上弹幕测试最顶上弹幕测试", Color: 0xFFFFFF}}
	bp.dm = dmField{}
	tt.Frame()

	minLitY := firstBrightYInBand(tt.Image(), 20, 1580, 0, int(topBarHeight))
	if minLitY < 0 || minLitY >= 30 {
		t.Fatalf("with dmOverBars=true in immersive stage, expected danmaku pixels near y=0 (<30), got first bright y=%d", minLitY)
	}

	// Turning off dmOverBars keeps that same top edge clear of danmaku.
	a.dmOverBars = false
	bp.dm = dmField{}
	tt.Frame()
	if yOff := firstBrightYInBand(tt.Image(), 20, 1580, 0, 30); yOff >= 0 {
		t.Fatalf("with dmOverBars=false, expected top 30px clear of danmaku, got bright pixel at y=%d", yOff)
	}

	// Pausing while pointer is still away from top reveals the floating top bar.
	bp.paused = true
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.Access("返回"); !ok {
		t.Fatal("expected floating top bar visible when playback is paused")
	}

	// Resume playback, let it hide again, then hover near the top edge to reveal and switch back to classic.
	bp.paused = false
	tt.Move(800, 500)
	tt.Advance(biliImmTopBarHideDelay + 300*time.Millisecond)
	tt.Frame()
	tt.Move(200, 20)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if err := tt.Click("经典布局"); err != nil {
		t.Fatalf("expected floating top bar clickable on top hover: %v", err)
	}
	tt.Frame()
	if a.biliImmersiveWatch() {
		t.Fatal("expected classic layout restored via floating top bar")
	}
}

func firstBrightYInBand(img *image.RGBA, x0, x1, y0, y1 int) int {
	if img == nil {
		return -1
	}
	b := img.Bounds()
	x0 = max(b.Min.X, x0)
	x1 = min(b.Max.X, x1)
	y0 = max(b.Min.Y, y0)
	y1 = min(b.Max.Y, y1)
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if c.R >= 180 && c.G >= 180 && c.B >= 180 {
				return y
			}
		}
	}
	return -1
}
