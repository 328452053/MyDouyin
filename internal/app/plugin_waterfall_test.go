package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"douyin/internal/plugin"
)

// fakeNotesPlugin is MyXHS's manifest over canned notes: 发现 and 视频, and 我
// once signed in; a guest's second page is refused, as the site's captcha does.
type fakeNotesPlugin struct {
	emptyPluginInstance
	mu       sync.Mutex
	signedIn bool
	queries  []string
}

func (f *fakeNotesPlugin) AuthStatus(context.Context) (plugin.AuthInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return plugin.AuthInfo{SignedIn: f.signedIn}, nil
}

func (f *fakeNotesPlugin) Channels(context.Context) ([]plugin.ChannelSpec, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	specs := slicesClone(f.M.Channels)
	if f.signedIn {
		specs = append(specs, plugin.ChannelSpec{ID: "me", Title: "我", Kind: "grid", Filters: []plugin.FilterGroup{{Key: "tab", Options: []plugin.FilterOption{{Value: "notes", Label: "笔记"}, {Value: "collect", Label: "收藏"}}}}})
	}
	return specs, nil
}

func slicesClone(in []plugin.ChannelSpec) []plugin.ChannelSpec {
	return append([]plugin.ChannelSpec(nil), in...)
}

func (f *fakeNotesPlugin) BrowseCatalog(_ context.Context, q plugin.BrowseQuery) (plugin.BrowsePage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tab := q.Filters["category"] + q.Filters["tab"]
	f.queries = append(f.queries, fmt.Sprintf("%s/%s/%d", q.Kind, tab, q.Page))
	if (q.Page > 1 || q.Filters["category"] == "gaming") && !f.signedIn {
		return plugin.BrowsePage{}, errors.New("xhs: 触发人机验证，请在浏览器或手机 App 完成验证后重试")
	}
	var cards []plugin.CatalogCard
	for i := range 6 {
		cards = append(cards, plugin.CatalogCard{
			ID: fmt.Sprintf("%s-%s-%d-%d", q.Kind, tab, q.Page, i), Title: fmt.Sprintf("%s笔记%d", tab, i),
			Actors: []string{"博主"}, HeatValue: 12000, ContentKind: plugin.ContentKindGallery,
			PosterAspect: []float64{0.75, 1.333}[i%2],
		})
	}
	return plugin.BrowsePage{Cards: cards, Page: q.Page, HasMore: true}, nil
}

func TestWaterfallPluginSidebarTabsAndNotes(t *testing.T) {
	t.Parallel()
	env := newPluginTestEnv(t)
	b, ok := plugin.BuiltinBundle("xhs")
	if !ok {
		t.Fatal("xhs bundle missing")
	}
	var m plugin.Manifest
	if err := json.Unmarshal(b.ManifestJSON, &m); err != nil {
		t.Fatal(err)
	}
	fake := &fakeNotesPlugin{}
	reg := env.a.ensurePluginRegistry()
	reg.RegisterCustom(m, func(man plugin.Manifest, _ plugin.RuntimeConfig, hist *plugin.HistoryStore) (plugin.Instance, error) {
		fake.BaseInstance = plugin.BaseInstance{M: man, Hist: hist}
		return fake, nil
	})
	internPluginManifest(m)
	env.tt.SetSize(1400, 1600)
	env.a.switchMode(pluginMode("xhs"))
	p := env.a.activePlugin()
	env.wait(t, "发现/推荐", func() bool { return env.tt.HasText("home笔记0") })

	// The sidebar is the plugin's channels, not 推荐/影视库; 发现 has the web's tabs.
	for _, s := range []string{"发现", "视频", "推荐", "穿搭", "彩妆", "情感", "健身", "博主", "1.2万"} {
		if !env.tt.HasText(s) {
			t.Fatalf("missing %q: %q", s, env.tt.Texts())
		}
	}
	if env.tt.HasText("影视库") || env.tt.HasText("热播影视精选与你的续看片单") || env.tt.HasText("我") {
		t.Fatalf("generic or signed-in chrome on a guest's waterfall: %q", env.tt.Texts())
	}
	// Covers keep their shape: a 3:4 note's card is taller than a 4:3 one's.
	tall, _ := env.tt.Find("home笔记0")
	wide, _ := env.tt.Find("home笔记1")
	if tall.W != wide.W || tall.H-wide.H < tall.W*0.5 {
		t.Fatalf("cards %v and %v: covers do not keep their shape", tall, wide)
	}

	// A guest's refused second page asks to sign in instead of showing the error.
	env.a.pluginWaterfallLoad(p, mustChannel(t, p, "explore"), true)
	env.wait(t, "page 2 refused", func() bool { return env.tt.HasText("登录后继续浏览更多笔记") })
	if env.tt.HasText("xhs: 触发人机验证，请在浏览器或手机 App 完成验证后重试") {
		t.Fatalf("guest sees the captcha error: %q", env.tt.Texts())
	}

	// So does a first page refused.
	if err := env.tt.Click("游戏"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "游戏 refused", func() bool { return env.tt.HasText("登录后继续浏览更多笔记") })
	if env.tt.HasText("xhs: 触发人机验证，请在浏览器或手机 App 完成验证后重试") {
		t.Fatalf("guest sees the captcha error on a first page: %q", env.tt.Texts())
	}

	if err := env.tt.Click("美食"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "美食", func() bool { return env.tt.HasText("food笔记0") })
	if err := env.tt.Click("视频"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "视频", func() bool { return env.tt.HasText("笔记0") && !env.tt.HasText("food笔记0") })

	// Signed in, 我 joins the sidebar with its own tabs.
	fake.mu.Lock()
	fake.signedIn = true
	fake.mu.Unlock()
	env.a.pluginRefreshAuthFor(p)
	env.wait(t, "我 in the sidebar", func() bool { return env.tt.HasText("我") })
	if err := env.tt.Click("我"); err != nil {
		t.Fatal(err)
	}
	env.wait(t, "我的笔记", func() bool { return env.tt.HasText("notes笔记0") && env.tt.HasText("收藏") })

	fake.mu.Lock()
	defer fake.mu.Unlock()
	want := map[string]bool{"explore/home/1": true, "explore/home/2": true, "explore/food/1": true, "video//1": true, "me/notes/1": true}
	for _, q := range fake.queries {
		delete(want, q)
	}
	if len(want) > 0 {
		t.Fatalf("queries %q miss %v", fake.queries, want)
	}
}

func mustChannel(t *testing.T, p *pluginApp, id string) plugin.ChannelSpec {
	t.Helper()
	for _, ch := range p.waterfallChannels() {
		if ch.ID == id {
			return ch
		}
	}
	t.Fatalf("no channel %q", id)
	return plugin.ChannelSpec{}
}
