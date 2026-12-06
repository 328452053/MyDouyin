package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// localApp is an app showing 推荐, 本地 in its dock, its settings in a
// folder of its own.
func localApp(t *testing.T) (*app, string) {
	t.Helper()
	home := t.TempDir()
	a := withRoots(&app{pages: []*page{{title: "推荐", done: true}}, settingsFile: filepath.Join(home, "settings.json"), posted: make(chan func(), 256)})
	a.loadLocalVideos()
	return a, home
}

// reloaded is a's 本地 as the next launch reads it.
func reloaded(a *app) *app {
	b := &app{settingsFile: a.settingsFile}
	b.loadLocalVideos()
	return b
}

func writeVideos(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(root, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("not really a video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func localNames(p *page) []string {
	var out []string
	for _, s := range p.list {
		out = append(out, filepath.Base(localVideoPath(s.v)))
	}
	return out
}

// openLocal shows 本地 from the dock and waits for its n cards.
func openLocal(t *testing.T, a *app, tt *ui.Tester, n int) {
	t.Helper()
	if err := tt.Click("本地"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return a.cur() == a.lv.page && len(a.lv.page.list) == n })
}

// 本地 lists the videos of every folder added and of the folders under
// them, each once, leaving out hidden files, files still downloading, the
// recycle bin and what is not a video.
func TestLocalListsVideosOfEveryFolderOnce(t *testing.T) {
	a, home := localApp(t)
	one, two := filepath.Join(home, "下载 视频"), filepath.Join(home, "two")
	writeVideos(t, one, "a.mp4", "B.MOV", "notes.txt", ".hidden.mp4", ".cache/x.mp4", "half.mp4.part", "子文件夹/c.mkv", "$RECYCLE.BIN/gone.mp4")
	writeVideos(t, two, "d.webm", "e.ts", "f.flv", "g.avi", "h.m4v")
	tt := newTester(a)
	tt.Frame()
	a.addLocalFolders([]string{one, two, filepath.Join(one, "子文件夹")})
	openLocal(t, a, tt, 8)

	got := localNames(a.lv.page)
	slices.Sort(got)
	if want := []string{"B.MOV", "a.mp4", "c.mkv", "d.webm", "e.ts", "f.flv", "g.avi", "h.m4v"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
	if !tt.HasText("共 8 个视频") {
		t.Fatalf("cards show %q", tt.Texts())
	}
	if folders := reloaded(a).lv.store.Folders; len(folders) != 3 {
		t.Fatalf("folders kept: %q", folders)
	}
}

// The least played come first, those played as often in another order
// each time the list is read.
func TestLocalPutsLeastPlayedFirstInAFreshOrder(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "new1.mp4", "new2.mp4", "new3.mp4", "new4.mp4", "once1.mp4", "once2.mp4", "often.mp4")
	at := func(name string) string { return filepath.Join(dir, name) }
	a.lv.store.Folders = []string{dir}
	a.lv.store.Videos = map[string]localStat{at("once1.mp4"): {Plays: 1}, at("once2.mp4"): {Plays: 1}, at("often.mp4"): {Plays: 5}}

	firsts := map[string]bool{}
	for range 20 {
		vs, err := a.localPager()()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, v := range vs {
			names = append(names, filepath.Base(localVideoPath(v)))
		}
		if len(names) != 7 || !allPrefixed(names[:4], "new") || !allPrefixed(names[4:6], "once") || names[6] != "often.mp4" {
			t.Fatalf("order %q", names)
		}
		firsts[strings.Join(names[:4], ",")] = true
	}
	if len(firsts) < 2 {
		t.Fatalf("the unplayed came in one order 20 times: %v", firsts)
	}
}

func allPrefixed(names []string, prefix string) bool {
	for _, n := range names {
		if !strings.HasPrefix(n, prefix) {
			return false
		}
	}
	return true
}

// A video counts as played once it played 2 s, as 抖音's count watched;
// again after another played or it looped, not while it goes on. The count
// is kept, and nothing is told Douyin.
func TestLocalCountsEachPlayAndKeepsIt(t *testing.T) {
	a, home := localApp(t)
	a.signedIn, a.sendWatched = true, func(string, string, int) error { return nil }
	path, other := filepath.Join(home, "a.mp4"), filepath.Join(home, "b.mp4")
	s := &slot{v: localFile{path: path}.video(localStat{}, path)}
	o := &slot{v: localFile{path: other}.video(localStat{}, other)}
	plays := func() int { return a.lv.store.Videos[path].Plays }

	a.watch(s, time.Second)
	if plays() != 0 {
		t.Fatalf("counted after 1 s: %d", plays())
	}
	a.watch(s, 2500*time.Millisecond)
	a.watch(s, 5*time.Second)
	if plays() != 1 {
		t.Fatalf("played on: %d, want 1", plays())
	}
	a.watch(s, 500*time.Millisecond) // looped
	a.watch(s, 3*time.Second)
	if plays() != 2 {
		t.Fatalf("looped: %d, want 2", plays())
	}
	a.watch(o, 3*time.Second)
	a.watch(s, 3*time.Second)
	if plays() != 3 || a.lv.store.Videos[other].Plays != 1 {
		t.Fatalf("back after another: %d and %d, want 3 and 1", plays(), a.lv.store.Videos[other].Plays)
	}
	if got := reloaded(a).lv.store.Videos[path].Plays; got != 3 {
		t.Fatalf("kept %d plays, want 3", got)
	}
	if len(a.watched) != 0 {
		t.Fatalf("queued for Douyin: %v", a.watched)
	}
}

// Over a local video Z likes it and C saves it, kept on disk; 抖音's
// comments, 稍后再看 and follow keys do nothing. 总览 goes back to the
// cards, whose 喜欢 and 收藏 show those alone.
func TestLocalLikeAndSaveFilterTheCards(t *testing.T) {
	a, home := localApp(t)
	dir := filepath.Join(home, "v")
	writeVideos(t, dir, "one.mp4", "two.mp4", "three.mp4")
	a.addLocalFolders([]string{dir})
	tt := newTester(a)
	tt.Frame()
	openLocal(t, a, tt, 3)

	p := a.lv.page
	second := p.list[1]
	ready(t, second)
	if err := tt.Click(second.v.Desc); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p.playing || p.idx != 1 {
		t.Fatalf("a card's click: playing %v at %d", p.playing, p.idx)
	}
	for _, k := range []ui.Key{ui.KeyZ, ui.KeyC, ui.KeyX, ui.KeyL, ui.KeyG} {
		tt.Key(0, k)
	}
	tt.Frame()
	path := localVideoPath(second.v)
	if st := a.lv.store.Videos[path]; !st.Liked || !st.Saved || !second.v.Liked || !second.v.Saved {
		t.Fatalf("after Z and C: %+v, video liked %v saved %v", st, second.v.Liked, second.v.Saved)
	}
	if a.sheet != nil || len(a.later) != 0 {
		t.Fatalf("抖音's keys acted on a file: sheet %v, later %v", a.sheet, a.later)
	}

	if err := tt.Click("全部视频"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if p.playing {
		t.Fatal("总览 kept playing")
	}
	for _, tab := range []string{"喜欢", "收藏"} {
		if err := tt.Click(tab); err != nil {
			t.Fatal(err)
		}
		waitFor(t, a, tt, func() bool { return len(p.list) == 1 })
		if got := localNames(p); got[0] != filepath.Base(path) {
			t.Fatalf("%s lists %q", tab, got)
		}
	}
	if err := tt.Click("全部"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a, tt, func() bool { return len(p.list) == 3 })
	if st := reloaded(a).lv.store.Videos[path]; !st.Liked || !st.Saved {
		t.Fatalf("kept %+v", st)
	}
}
