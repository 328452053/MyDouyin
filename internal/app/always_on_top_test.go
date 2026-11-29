package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/hg"
)

func TestAlwaysOnTopButtonToggleToastAndTooltip(t *testing.T) {
	var applied []bool
	a := withRoots(&app{
		pages: []*page{stub("推荐", 1)},
		applyAlwaysOnTop: func(on bool) {
			applied = append(applied, on)
		},
	})
	tt := newTester(a)
	tt.Frame()

	// Platform-specific tooltip formatting.
	if got := pinTooltipForOS("darwin", false); got != "窗口置顶 (⌘⇧T)" {
		t.Fatalf("darwin unpinned tooltip = %q", got)
	}
	if got := pinTooltipForOS("darwin", true); got != "取消置顶 (⌘⇧T)" {
		t.Fatalf("darwin pinned tooltip = %q", got)
	}
	if got := pinTooltipForOS("windows", false); got != "窗口置顶 (Ctrl+Shift+T)" {
		t.Fatalf("windows unpinned tooltip = %q", got)
	}
	if got := pinTooltipForOS("windows", true); got != "取消置顶 (Ctrl+Shift+T)" {
		t.Fatalf("windows pinned tooltip = %q", got)
	}
	if got := pinTooltipForOS("linux", false); got != "窗口置顶 (Ctrl+Shift+T)" {
		t.Fatalf("linux unpinned tooltip = %q", got)
	}

	// Hovering over the unpinned button reveals the live tooltip.
	pinRect, ok := tt.Find("窗口置顶")
	if !ok {
		t.Fatalf("missing unpinned button: %q", tt.Texts())
	}
	tt.Move(pinRect.X+pinRect.W/2, pinRect.Y+pinRect.H/2)
	tt.Advance(time.Second)
	wantTip := pinTooltipForOS(runtime.GOOS, false)
	if !tt.HasText(wantTip) {
		t.Fatalf("expected hover tooltip %q, texts=%q", wantTip, tt.Texts())
	}

	// Clicking pins the window, swaps label, invokes hook, and shows toast.
	if err := tt.Click("窗口置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.alwaysOnTop || !slices.Equal(applied, []bool{true}) {
		t.Fatalf("after pin click: alwaysOnTop=%v applied=%v", a.alwaysOnTop, applied)
	}
	if _, ok := tt.Find("窗口置顶"); ok {
		t.Fatal("unpinned label should not remain after pinning")
	}
	if _, ok := tt.Find("取消置顶"); !ok {
		t.Fatalf("missing pinned label 取消置顶: %q", tt.Texts())
	}
	if !tt.HasText("已置顶窗口") {
		t.Fatalf("missing pin toast 已置顶窗口: %q", tt.Texts())
	}

	// Clicking again unpins the window, restores label, invokes hook, and shows toast.
	if err := tt.Click("取消置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.alwaysOnTop || !slices.Equal(applied, []bool{true, false}) {
		t.Fatalf("after unpin click: alwaysOnTop=%v applied=%v", a.alwaysOnTop, applied)
	}
	if _, ok := tt.Find("窗口置顶"); !ok {
		t.Fatalf("missing restored label 窗口置顶: %q", tt.Texts())
	}
	if _, ok := tt.Find("取消置顶"); ok {
		t.Fatal("pinned label should not remain after unpinning")
	}
	if !tt.HasText("已取消置顶") {
		t.Fatalf("missing unpin toast 已取消置顶: %q", tt.Texts())
	}
}

func TestAlwaysOnTopWorksAcrossAllModes(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // tiktok.New reads TikTok/cookies.json under HOME

	var applied []bool
	home := &page{title: "引力场", grid: true}
	a := withRoots(&app{
		home:     home,
		pages:    []*page{home},
		hgDirect: true,
		newHGService: func(hg.Config) (hg.Service, error) {
			return &fakeHGService{}, nil
		},
		applyAlwaysOnTop: func(on bool) {
			applied = append(applied, on)
		},
	})
	tt := newTester(a)
	tt.Frame()

	// Douyin mode: click pin on.
	if err := tt.Click("窗口置顶"); err != nil {
		t.Fatalf("Douyin pin click: %v", err)
	}
	tt.Frame()
	if !a.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=true in Douyin")
	}

	// Hongguo mode: pin state stays active and clicking unpins.
	a.switchMode(modeHongguo)
	tt.Frame()
	if _, ok := tt.Find("取消置顶"); !ok {
		t.Fatalf("Hongguo missing active pin button: %q", tt.Texts())
	}
	if err := tt.Click("取消置顶"); err != nil {
		t.Fatalf("Hongguo unpin click: %v", err)
	}
	tt.Frame()
	if a.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=false after unpin in Hongguo")
	}

	// TikTok mode: pin button is present and toggles on.
	a.switchMode(modeTikTok)
	tt.Frame()
	if _, ok := tt.Find("窗口置顶"); !ok {
		t.Fatalf("TikTok missing pin button: %q", tt.Texts())
	}
	if err := tt.Click("窗口置顶"); err != nil {
		t.Fatalf("TikTok pin click: %v", err)
	}
	tt.Frame()
	if !a.alwaysOnTop {
		t.Fatal("expected alwaysOnTop=true after pin in TikTok")
	}
	if !slices.Equal(applied, []bool{true, false, true}) {
		t.Fatalf("applied sequence = %v, want [true false true]", applied)
	}
}

func TestAlwaysOnTopShortcutNormalTheaterAndTextInput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var applied []bool
	a := withRoots(&app{
		pages: []*page{stub("推荐", 2)},
		applyAlwaysOnTop: func(on bool) {
			applied = append(applied, on)
		},
	})
	tt := newTester(a)
	tt.Frame()

	// Normal Douyin view: Cmd/Ctrl + Shift + T toggles on and off.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if !a.alwaysOnTop || !tt.HasText("已置顶窗口") {
		t.Fatalf("shortcut in Douyin normal view failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if a.alwaysOnTop || !tt.HasText("已取消置顶") {
		t.Fatalf("second shortcut in Douyin normal view failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}

	// Focused text input: typing "t" types normally without toggling; Cmd/Ctrl+Shift+T toggles without altering query.
	if err := tt.Click("搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("t")
	tt.Frame()
	if a.alwaysOnTop || a.query != "t" {
		t.Fatalf("typing 't' should not toggle pin: on=%v query=%q", a.alwaysOnTop, a.query)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if !a.alwaysOnTop || a.query != "t" {
		t.Fatalf("Cmd+Shift+T with search focused: on=%v query=%q", a.alwaysOnTop, a.query)
	}
	// Reset to unpinned before theater test.
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()

	// Douyin 网页全屏 (theater): topRight pin button hides, shortcut still works.
	a.theater = true
	tt.Frame()
	if _, ok := tt.Find("窗口置顶"); ok {
		t.Fatal("pin button should be hidden in Douyin theater mode")
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if !a.alwaysOnTop || !tt.HasText("已置顶窗口") {
		t.Fatalf("shortcut in Douyin theater failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if a.alwaysOnTop || !tt.HasText("已取消置顶") {
		t.Fatalf("second shortcut in Douyin theater failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}

	// TikTok mode: shortcut toggles on and off.
	a.theater = false
	a.switchMode(modeTikTok)
	tt.Frame()
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if !a.alwaysOnTop || !tt.HasText("已置顶窗口") {
		t.Fatalf("shortcut in TikTok failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyT)
	tt.Frame()
	if a.alwaysOnTop || !tt.HasText("已取消置顶") {
		t.Fatalf("second shortcut in TikTok failed: on=%v texts=%q", a.alwaysOnTop, tt.Texts())
	}

	// Hongguo 网页全屏 (theater): pin button hides, shortcut still works.
	svc := &playerStubHGService{
		resolveFn: func(_ context.Context, epID string) (hg.Playback, error) {
			return hg.Playback{
				EpisodeID: epID,
				Duration:  60 * time.Second,
				ExpiresAt: time.Now().Add(10 * time.Minute),
				Streams:   []hg.Stream{{Definition: "720p", Codec: "h264", URL: "https://cdn.example/" + epID + ".mp4", Height: 720}},
			}, nil
		},
	}
	hgApp, hgTT, _, _ := newHGPlayerTestEnv(t, svc, 60*time.Second)
	var hgApplied []bool
	hgApp.applyAlwaysOnTop = func(on bool) { hgApplied = append(hgApplied, on) }
	hgApp.switchMode(modeHongguo)
	hgTT.Frame()

	hgApp.hgOpenPlayer(hg.Series{ID: "ser-pin", Title: "置顶测试"}, []hg.Episode{{ID: "ep-1", Index: 1, Duration: 60 * time.Second}}, 0)
	hgTT.Frame()
	waitUntil(t, hgApp, hgTT, "hongguo player ready", func() bool {
		return hgApp.hg.player != nil && hgApp.hg.player.pl.vp != nil
	})
	if _, ok := hgTT.Find("窗口置顶"); !ok {
		t.Fatal("pin button should be visible in Hongguo non-theater player")
	}

	hgApp.theater = true
	hgTT.Frame()
	if _, ok := hgTT.Find("窗口置顶"); ok {
		t.Fatal("pin button should be hidden in Hongguo theater mode")
	}
	hgTT.Key(ui.Cmd|ui.Shift, ui.KeyT)
	hgTT.Frame()
	if !hgApp.alwaysOnTop || !hgTT.HasText("已置顶窗口") {
		t.Fatalf("shortcut in Hongguo theater failed: on=%v texts=%q", hgApp.alwaysOnTop, hgTT.Texts())
	}
	hgTT.Key(ui.Cmd|ui.Shift, ui.KeyT)
	hgTT.Frame()
	if hgApp.alwaysOnTop || !hgTT.HasText("已取消置顶") {
		t.Fatalf("second shortcut in Hongguo theater failed: on=%v texts=%q", hgApp.alwaysOnTop, hgTT.Texts())
	}
	if !slices.Equal(hgApplied, []bool{true, false}) {
		t.Fatalf("hg applied = %v, want [true false]", hgApplied)
	}
	_ = applied
}

func TestAlwaysOnTopSessionOnlyNotPersisted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	a := &app{settingsFile: file}
	a.setAlwaysOnTop(true)
	a.saveSettings()

	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "always") || strings.Contains(strings.ToLower(string(raw)), "top") {
		t.Fatalf("settings.json must not persist always-on-top: %s", raw)
	}

	b := &app{}
	b.loadSettings(file)
	if b.alwaysOnTop {
		t.Fatal("alwaysOnTop must reset to false after reload")
	}
}

func TestAlwaysOnTopShortcutInDialogs(test *testing.T) {
	scenarios := []struct {
		name    string
		prepare func(*app) *bool
		focus   string
	}{
		{
			name: "settings_text_input",
			prepare: func(application *app) *bool {
				application.openSettings(settingsDanmaku)
				return &application.settingsOpen
			},
			focus: "添加屏蔽词",
		},
		{
			name: "login",
			prepare: func(application *app) *bool {
				application.c = &dy.Client{}
				application.loginOpen = true
				return &application.loginOpen
			},
		},
		{
			name: "update",
			prepare: func(application *app) *bool {
				application.upd.found = &release{Version: "9.9.9"}
				application.upd.dialogOpen = true
				return &application.upd.dialogOpen
			},
		},
		{
			name: "comment_group",
			prepare: func(application *app) *bool {
				application.group = groupPreview{open: true, data: &groupDetails{loading: true}}
				return &application.group.open
			},
		},
		{
			name: "comment_picture",
			prepare: func(application *app) *bool {
				application.picViewer.open = true
				application.picViewer.pics = []dy.CommentPic{{}}
				return &application.picViewer.open
			},
		},
		{
			name: "live_gifts",
			prepare: func(application *app) *bool {
				room := &dy.Live{WebRID: "123"}
				application.cur().list[0].v.Live = room
				application.liveChat = &liveRoomView{room: room, gifts: liveGiftPanel{open: true}}
				return &application.liveChat.gifts.open
			},
		},
	}
	for _, scenario := range scenarios {
		test.Run(scenario.name, func(test *testing.T) {
			var applied []bool
			application := withRoots(&app{
				pages: []*page{stub("推荐", 1)},
				applyAlwaysOnTop: func(on bool) {
					applied = append(applied, on)
				},
			})
			dialogOpen := scenario.prepare(application)
			tester := newTester(application)
			tester.Frame()
			tester.Frame()
			if scenario.focus != "" {
				if err := tester.Click(scenario.focus); err != nil {
					test.Fatal(err)
				}
				tester.Type("t")
				tester.Frame()
			}
			tester.Key(ui.Cmd|ui.Shift, ui.KeyT)
			tester.Frame()
			if !*dialogOpen || !application.alwaysOnTop || !slices.Equal(applied, []bool{true}) {
				test.Fatalf("pin with dialog open: open=%v pinned=%v applied=%v", *dialogOpen, application.alwaysOnTop, applied)
			}
			tester.Key(ui.Cmd|ui.Shift, ui.KeyT)
			tester.Frame()
			if !*dialogOpen || application.alwaysOnTop || !slices.Equal(applied, []bool{true, false}) {
				test.Fatalf("unpin with dialog open: open=%v pinned=%v applied=%v", *dialogOpen, application.alwaysOnTop, applied)
			}
			if scenario.focus != "" && application.dmBlockText != "t" {
				test.Fatalf("shortcut changed focused input: %q", application.dmBlockText)
			}
			tester.Key(0, ui.KeyEscape)
			tester.Frame()
			tester.Frame()
			if *dialogOpen {
				test.Fatal("Escape did not close dialog")
			}
			tester.Key(ui.Cmd|ui.Shift, ui.KeyT)
			tester.Frame()
			if !application.alwaysOnTop || !slices.Equal(applied, []bool{true, false, true}) {
				test.Fatalf("pin after closing dialog: pinned=%v applied=%v", application.alwaysOnTop, applied)
			}
		})
	}
}

func TestAlwaysOnTopSyncAndIndependentFromPipAndFullscreen(t *testing.T) {
	var applied []bool
	a := &app{
		applyAlwaysOnTop: func(on bool) {
			applied = append(applied, on)
		},
	}

	// setAlwaysOnTop sets state, calls hook, and sets toast.
	a.setAlwaysOnTop(true)
	if !a.alwaysOnTop || a.toast != "已置顶窗口" || !slices.Equal(applied, []bool{true}) {
		t.Fatalf("setAlwaysOnTop(true): on=%v toast=%q applied=%v", a.alwaysOnTop, a.toast, applied)
	}
	a.toast = ""

	// syncAlwaysOnTop re-applies state (e.g. after leaving native fullscreen) without altering state or emitting a toast.
	a.syncAlwaysOnTop()
	if !a.alwaysOnTop || a.toast != "" || !slices.Equal(applied, []bool{true, true}) {
		t.Fatalf("syncAlwaysOnTop(): on=%v toast=%q applied=%v", a.alwaysOnTop, a.toast, applied)
	}

	// PiP open/close must not alter main-window alwaysOnTop.
	a.setPip(true)
	if !a.pipOn || !a.alwaysOnTop || len(applied) != 2 {
		t.Fatalf("after setPip(true): pipOn=%v alwaysOnTop=%v applied=%v", a.pipOn, a.alwaysOnTop, applied)
	}
	a.setPip(false)
	if a.pipOn || !a.alwaysOnTop || len(applied) != 2 {
		t.Fatalf("after setPip(false): pipOn=%v alwaysOnTop=%v applied=%v", a.pipOn, a.alwaysOnTop, applied)
	}

	// Fullscreen toggle must not alter alwaysOnTop.
	a.setFullScreen(true)
	if !a.theater || !a.alwaysOnTop {
		t.Fatalf("after setFullScreen(true): theater=%v alwaysOnTop=%v", a.theater, a.alwaysOnTop)
	}
	a.setFullScreen(false)
	if a.theater || !a.alwaysOnTop {
		t.Fatalf("after setFullScreen(false): theater=%v alwaysOnTop=%v", a.theater, a.alwaysOnTop)
	}
	// Simulating OnLeaveFullScreen callback re-syncs alwaysOnTop=true.
	a.syncAlwaysOnTop()
	if !slices.Equal(applied, []bool{true, true, true}) {
		t.Fatalf("applied after leave-fullscreen sync = %v", applied)
	}

	// Unpinning while PiP is active also stays independent.
	a.setPip(true)
	a.setAlwaysOnTop(false)
	if !a.pipOn || a.alwaysOnTop || a.toast != "已取消置顶" {
		t.Fatalf("unpin while pipOn: pipOn=%v alwaysOnTop=%v toast=%q", a.pipOn, a.alwaysOnTop, a.toast)
	}
	a.syncAlwaysOnTop()
	if !slices.Equal(applied, []bool{true, true, true, false, false}) {
		t.Fatalf("final applied = %v", applied)
	}
}

func TestAlwaysOnTopTopRightLayoutNoOverlap(t *testing.T) {
	cases := []struct {
		name       string
		w, h       int
		updatePill bool
		signedIn   bool
	}{
		{name: "min_width_no_pill", w: 960, h: 620},
		{name: "min_width_with_pill", w: 960, h: 620, updatePill: true},
		{name: "compact_pill_signed_in", w: 1079, h: 720, updatePill: true, signedIn: true},
		{name: "default_tester_with_pill", w: 1100, h: 760, updatePill: true, signedIn: true},
		{name: "wide_with_pill", w: 1280, h: 820, updatePill: true, signedIn: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := withRoots(&app{
				pages: []*page{stub("推荐", 1)},
			})
			if tc.signedIn {
				a.signedIn = true
				a.me = dy.User{Name: "测试用户"}
			}
			if tc.updatePill {
				a.upd.found = &release{Version: "9.9.9", Notes: "- note"}
			}
			tt := ui.NewTester(a.view, tc.w, tc.h)
			tt.Frame()

			pinRect, ok := tt.Find("窗口置顶")
			if !ok {
				t.Fatalf("missing pin button")
			}
			themeRect, ok := tt.Find("切换深色主题")
			if !ok {
				t.Fatalf("missing theme button")
			}
			settingsRect, ok := tt.Find("设置")
			if !ok {
				t.Fatalf("missing settings button")
			}
			searchInputRect, ok := tt.Find("搜索")
			if !ok {
				t.Fatalf("missing search input")
			}
			searchBtnRect, ok := tt.Find("搜索按钮")
			if !ok {
				t.Fatalf("missing search button")
			}
			if pinRect.Y+pinRect.H > topBarHeight {
				t.Fatalf("pin button outside top bar (%d): %+v", topBarHeight, pinRect)
			}
			if themeRect.X+themeRect.W > pinRect.X {
				t.Fatalf("theme button overlaps pin button: theme=%+v pin=%+v", themeRect, pinRect)
			}
			if pinRect.X+pinRect.W > settingsRect.X {
				t.Fatalf("pin button overlaps settings button: pin=%+v settings=%+v", pinRect, settingsRect)
			}

			leftmostTopRight := themeRect.X
			if tc.updatePill {
				pillRect, ok := tt.Find("有新版本 v9.9.9")
				if !ok {
					t.Fatalf("missing update pill")
				}
				if pillRect.X+pillRect.W > themeRect.X {
					t.Fatalf("update pill overlaps theme button: pill=%+v theme=%+v", pillRect, themeRect)
				}
				leftmostTopRight = pillRect.X
			}
			searchRight := max(searchInputRect.X+searchInputRect.W, searchBtnRect.X+searchBtnRect.W)
			if searchRight > leftmostTopRight {
				t.Fatalf("search bar overlaps topRight: searchRight=%.1f (input=%+v btn=%+v) leftmostTopRight=%.1f pin=%+v",
					searchRight, searchInputRect, searchBtnRect, leftmostTopRight, pinRect)
			}
		})
	}
}
