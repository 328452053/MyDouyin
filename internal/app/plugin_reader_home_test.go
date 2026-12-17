package app

import (
	"context"
	"sync"
	"testing"

	"douyin/internal/plugin"
)

// fakeShelfPlugin is a reader plugin that signs in by QR code: weread.qq.com's
// home sections, and a QR that is confirmed on its second poll.
type fakeShelfPlugin struct {
	emptyPluginInstance
	mu       sync.Mutex
	polls    int
	signedIn bool
}

func (f *fakeShelfPlugin) HomeFeed(context.Context, string) (plugin.HomeFeed, error) {
	book := func(id, title string) plugin.CatalogCard {
		return plugin.CatalogCard{ID: id, Title: title, Actors: []string{"作者"}, Remarks: "322 人在读"}
	}
	return plugin.HomeFeed{Sections: []plugin.FeedSection{
		{ID: "hot", Type: "chips", Title: "最近热搜", Cards: []plugin.CatalogCard{book("9", "瘸腿的先进去")}},
		{ID: "promo", Title: "大家都在看", Cards: []plugin.CatalogCard{book("1", "明朝那些事儿")}},
		{ID: "rank_rising", Type: "ranking", Title: "飙升榜", Subtitle: "微信读书用户近期热读的出版书", Cards: []plugin.CatalogCard{book("2", "这就是人性")}},
		{ID: "rank_newbook", Type: "ranking", Title: "新书榜", Cards: []plugin.CatalogCard{book("3", "农民自杀研究")}},
	}}, nil
}

func (f *fakeShelfPlugin) AuthStatus(context.Context) (plugin.AuthInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return plugin.AuthInfo{SignedIn: f.signedIn, Nickname: "读者"}, nil
}

func (f *fakeShelfPlugin) QRSessionStart(context.Context) (plugin.QRSessionStart, error) {
	return plugin.QRSessionStart{SessionID: "u1", QRURL: "https://weread.qq.com/web/confirm?uid=u1", ExpiresInSec: 55, PollIntervalSec: 1, Hint: "用微信扫一扫"}, nil
}

func (f *fakeShelfPlugin) QRSessionPoll(context.Context, string) (plugin.QRSessionPoll, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.polls++; f.polls < 2 {
		return plugin.QRSessionPoll{Status: "waiting", Message: "等待微信扫码确认…"}, nil
	}
	f.signedIn = true
	return plugin.QRSessionPoll{Status: "confirmed", Account: "读者"}, nil
}

// MyWXRead's desktop home reads like weread.qq.com (a centered search, hot
// searches, 大家都在看, rankings), and signing in is a QR code, not a paste.
func TestReaderPluginHomeAndQRSignIn(t *testing.T) {
	t.Parallel()
	env := newPluginTestEnv(t)
	reg := env.a.ensurePluginRegistry()
	m, ok := reg.Manifest("weread")
	if !ok {
		t.Fatal("builtin weread manifest missing")
	}
	fake := &fakeShelfPlugin{}
	reg.RegisterCustom(m, func(man plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
		fake.BaseInstance = plugin.BaseInstance{M: man, Hist: hist}
		return fake, nil
	})
	internPluginManifest(m)

	env.a.switchMode(parseModeWith("myweread", reg)) // the former built-in's saved name
	env.wait(t, "home", func() bool {
		p := env.a.activePlugin()
		return p != nil && p.id == "weread" && p.homeLoaded && p.authChecked && !p.authLoading
	})
	for _, text := range []string{"瘸腿的先进去", "大家都在看", "明朝那些事儿", "飙升榜", "新书榜", "1", "扫码登录"} {
		if !env.tt.HasText(text) {
			t.Fatalf("home misses %q: %q", text, env.tt.Texts())
		}
	}
	p := env.a.activePlugin()
	if err := env.tt.Click("扫码登录"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "QR shown", func() bool { return p.qr.bmp != nil })
	if !env.tt.HasText("用微信扫一扫") || env.tt.HasText("保存会话") {
		t.Fatalf("QR dialog: %q", env.tt.Texts())
	}
	env.wait(t, "signed in by QR", func() bool { return !p.authOpen && p.authInfo.SignedIn })
	if env.tt.HasText("扫码登录") {
		t.Fatalf("signed-in home still offers 扫码登录: %q", env.tt.Texts())
	}
}

// A plugin's Cookie import takes DevTools "Copy as cURL" as well as a header.
func TestPluginCookieFromInput(t *testing.T) {
	for in, want := range map[string]string{
		"wr_vid=1; wr_skey=abc": "wr_vid=1; wr_skey=abc",
		"curl 'https://weread.qq.com/web/user?userVid=1' \\\n  -H 'accept: application/json' \\\n  -b 'wr_vid=1; wr_skey=abc' \\\n  -H 'user-agent: x'": "wr_vid=1; wr_skey=abc",
		"curl 'https://x.example/' -H 'Cookie: a=1; b=2'": "a=1; b=2",
		"curl 'https://x.example/' -H 'accept: */*'":      "",
	} {
		if got := pluginCookieFromInput(in); got != want {
			t.Errorf("pluginCookieFromInput(%.40q) = %q, want %q", in, got, want)
		}
	}
}
