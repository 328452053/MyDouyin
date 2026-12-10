package app

import (
	"path/filepath"
	"testing"

	igsvc "douyin/internal/ig"
)

func TestInstagramLazyInitAndLifecycle(t *testing.T) {
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 64),
		settingsFile: filepath.Join(t.TempDir(), "Douyin", "settings.json"),
	})
	if a.ig != nil {
		t.Fatal("a.ig must stay nil before entering modeInstagram")
	}

	ig := a.ensureIG()
	if ig == nil || ig.svc == nil || ig.web == nil {
		t.Fatal("ensureIG did not initialize igApp")
	}
	if got, want := a.igDir(), filepath.Dir(a.settingsFile); got != want {
		t.Fatalf("igDir() = %q, want %q", got, want)
	}
	if ig.web.v != nil {
		t.Fatal("ensureIG must not eagerly create WebView")
	}

	// Entering modeInstagram with already-loaded items must not force WebView creation.
	ig.loaded = true
	a.mode = modeInstagram
	a.igResume()
	if ig.web.v != nil {
		t.Fatal("igResume must not eagerly create WebView when feed is already loaded")
	}

	// Proxy update must propagate to ig.svc.
	if err := a.applyProxySetting("http://127.0.0.1:7890"); err != nil {
		t.Fatalf("applyProxySetting: %v", err)
	}

	// Suspend clears login overlay and releases player.
	ig.login = true
	ig.player = &igPlayer{reel: igsvc.Reel{ID: "1"}}
	a.igSuspend()
	if ig.login {
		t.Fatal("igSuspend did not close login overlay")
	}
	if ig.player != nil {
		t.Fatal("igSuspend did not release player")
	}

	// Close cancels lifecycle context and permanently closes igWeb.
	ctx := ig.baseCtx()
	a.igClose()
	if a.ig != nil {
		t.Fatal("igClose did not clear a.ig")
	}
	if ctx.Err() == nil {
		t.Fatal("igClose did not cancel ig lifecycle context")
	}
	if !ig.web.closed.Load() {
		t.Fatal("igClose did not mark igWeb closed")
	}
}

func TestAllowIGNavigationAndPopup(t *testing.T) {
	if !allowIGNavigation("https://www.instagram.com/reels/") {
		t.Fatal("expected instagram.com navigation to be allowed")
	}
	if allowIGNavigation("http://www.instagram.com/reels/") || allowIGNavigation("https://evil.example/") {
		t.Fatal("unexpected non-HTTPS or cross-origin navigation allowed")
	}
	if !allowIGPopup("https://accounts.google.com/o/oauth2/auth") {
		t.Fatal("expected OAuth popup to be allowed")
	}
	if allowIGPopup("https://evil.example/phish") {
		t.Fatal("unexpected cross-origin popup allowed")
	}
}
