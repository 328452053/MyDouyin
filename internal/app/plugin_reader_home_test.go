package app

import (
	"context"
	"sync"
	"testing"

	"douyin/internal/plugin"
)

// fakeShelfPlugin is a reader plugin whose home (the shelf) stays empty
// until a session Cookie is imported.
type fakeShelfPlugin struct {
	emptyPluginInstance
	mu       sync.Mutex
	imported string
}

func (f *fakeShelfPlugin) AuthStatus(context.Context) (plugin.AuthInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return plugin.AuthInfo{SignedIn: f.imported != "", Nickname: "读者"}, nil
}

func (f *fakeShelfPlugin) ImportCookie(raw string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imported = raw
	return nil
}

// MyWXRead on desktop is the weread plugin: a signed-out shelf says how to
// sign in, and a DevTools "Copy as cURL" pasted there imports its Cookie.
func TestReaderPluginSignedOutShelfImportsCurlCookie(t *testing.T) {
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
	env.wait(t, "signed-out shelf", func() bool {
		p := env.a.activePlugin()
		return p != nil && p.id == "weread" && p.homeLoaded && p.authChecked && !p.authLoading
	})
	if !env.tt.HasText("我的书架") || !env.tt.HasText("登录后这里会显示你的内容；未登录也可以先搜索") {
		t.Fatalf("signed-out shelf: %q", env.tt.Texts())
	}
	if err := env.tt.Click("去登录 / 导入 Cookie"); err != nil {
		t.Fatal(err)
	}
	env.tt.Frame()
	p := env.a.activePlugin()
	p.cookieDraft = "curl 'https://weread.qq.com/web/user?userVid=1' \\\n  -H 'accept: application/json' \\\n  -b 'wr_vid=1; wr_skey=abc' \\\n  -H 'user-agent: x'"
	if err := env.tt.Click("保存会话"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "cookie imported", func() bool { return !p.authOpen && p.authInfo.SignedIn })
	fake.mu.Lock()
	got := fake.imported
	fake.mu.Unlock()
	if got != "wr_vid=1; wr_skey=abc" {
		t.Fatalf("imported %q, want the cURL's cookie", got)
	}
}
