package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"douyin/internal/dy"
	"douyin/internal/tiktok"
	"github.com/egoist/mygo/ui"
)

// fakeDouyin is a dy.Client whose requests reach h rather than Douyin, its
// login a ttwid from an empty config dir. It returns what h was asked for.
func fakeDouyin(t *testing.T, h http.HandlerFunc) (*dy.Client, func() []*url.URL) {
	var mu sync.Mutex
	var asked []*url.URL
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "ttwid") {
			http.SetCookie(w, &http.Cookie{Name: "ttwid", Value: "t"})
			return
		}
		mu.Lock()
		asked = append(asked, r.URL)
		mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	old := http.DefaultTransport
	http.DefaultTransport = &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	c, err := dy.New()
	http.DefaultTransport = old
	if err != nil {
		t.Fatal(err)
	}
	return c, func() []*url.URL {
		mu.Lock()
		defer mu.Unlock()
		return append([]*url.URL(nil), asked...)
	}
}

// awemes is a reply of videos with ids, each playable.
func awemes(ids ...string) string {
	var list []string
	for _, id := range ids {
		list = append(list, fmt.Sprintf(`{"aweme_id":%q,"desc":%q,"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?id=%s"]}}}`, id, "视频"+id, id))
	}
	return `{"status_code":0,"has_more":0,"aweme_list":[` + strings.Join(list, ",") + `]}`
}

// drain runs what a's goroutines posted until want is true.
func drain(t *testing.T, a *app, want func() bool) {
	t.Helper()
	for deadline := time.After(5 * time.Second); !want(); {
		select {
		case fn := <-a.posted:
			fn()
		case <-deadline:
			t.Fatal("timed out")
		}
	}
}

// Stepping with the panel open keeps its tab where the next video has it,
// and the series' or the author's list loaded once for all their videos; a
// video without a series falls back to the comments, a live room closes it.
func TestStepKeepsSheetTabAndFeeds(t *testing.T) {
	mix := dy.Mix{ID: "m", Name: "某剧", Episode: 1}
	p := &page{title: "推荐", done: true, list: []*slot{
		{v: dy.Video{ID: "e1", AuthorID: "au", Mix: mix}, loading: true},
		{v: dy.Video{ID: "e2", AuthorID: "au", Mix: mix}, loading: true},
		{v: dy.Video{ID: "x", AuthorID: "au"}, loading: true},
		{v: dy.Video{ID: "y", AuthorID: "other"}, loading: true},
		{v: dy.Video{ID: "live", Live: &dy.Live{RoomID: "r"}}, loading: true},
	}}
	a := withRoots(&app{pages: []*page{p}})
	a.comments(p.list[0])
	episodes := &sheetFeed{done: true, items: []dy.Video{p.list[0].v, p.list[1].v}}
	works := &sheetFeed{done: true, items: []dy.Video{{ID: "w"}}}
	a.sheet.mix, a.sheet.author, a.sheet.tab = episodes, works, sheetTabMix

	step := func(want string) {
		t.Helper()
		a.lastNav = time.Time{}
		a.step(1)
		if a.sheet == nil || a.sheet.v.ID != want {
			t.Fatalf("after a step: sheet %+v, want %s", a.sheet, want)
		}
	}
	step("e2")
	if a.sheet.tab != sheetTabMix || a.sheet.mix != episodes || a.sheet.author != works {
		t.Fatalf("same series: tab %d, mix kept %v, works kept %v", a.sheet.tab, a.sheet.mix == episodes, a.sheet.author == works)
	}
	step("x")
	if a.sheet.tab != sheetTabComments || a.sheet.mix == episodes || a.sheet.author != works {
		t.Fatalf("no series: tab %d, mix kept %v, works kept %v", a.sheet.tab, a.sheet.mix == episodes, a.sheet.author == works)
	}
	a.sheet.tab = sheetTabAuthor
	step("y")
	if a.sheet.tab != sheetTabAuthor || a.sheet.author == works {
		t.Fatalf("another author: tab %d, their works reused %v", a.sheet.tab, a.sheet.author == works)
	}
	a.lastNav = time.Time{}
	a.step(1)
	if a.sheet != nil {
		t.Fatal("a live room kept the panel")
	}
}

// A video pressed in 合集 or TA的作品 plays at once, the panel staying open
// on that tab with the list and the one playing tinted; another pressed
// plays in the same page.
func TestSheetVideoClickKeepsPanel(t *testing.T) {
	for _, tc := range []struct {
		tab   sheetTab
		title string
	}{{sheetTabMix, "合集：某剧"}, {sheetTabAuthor, "@作者"}} {
		t.Run(tc.title, func(t *testing.T) {
			mix := dy.Mix{ID: "m", Name: "某剧"}
			ep := func(n int) dy.Video {
				m := mix
				m.Episode = n
				return dy.Video{ID: fmt.Sprint("e", n), Desc: fmt.Sprintf("第%d集正片", n), Author: "作者", AuthorID: "au", Mix: m}
			}
			p := stub("推荐", 1)
			p.list[0].v = ep(1)
			ready(t, p.list[0])
			a := withRoots(&app{pages: []*page{p}})
			a.comments(p.list[0])
			f := a.sheet.feed(tc.tab)
			f.items, f.done = []dy.Video{ep(1), ep(2), ep(3)}, true
			a.sheet.tab = tc.tab
			tt := newTester(a)

			if err := tt.Click("第2集正片"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			q := a.cur()
			if len(a.pages) != 2 || q.title != tc.title || q.idx != 1 || len(q.list) != 3 {
				t.Fatalf("after a click: %d pages, %q idx %d of %d", len(a.pages), q.title, q.idx, len(q.list))
			}
			if a.sheet == nil || a.sheet.tab != tc.tab || a.sheet.v.ID != "e2" || !tt.HasText("第3集正片") {
				t.Fatalf("panel after a click: %+v, texts %q", a.sheet, tt.Texts())
			}

			if err := tt.Click("第3集正片"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if len(a.pages) != 2 || a.cur() != q || q.idx != 2 || a.sheet == nil || a.sheet.tab != tc.tab || a.sheet.v.ID != "e3" {
				t.Fatalf("after another: %d pages, idx %d, sheet %+v", len(a.pages), q.idx, a.sheet)
			}
		})
	}
}

// TA的作品 asks for the logged-in user's own works as theirs (MyPosts), which
// Douyin gives none of asked for as another's; a series late in its run
// starts near the episode playing, 查看更早剧集 from its first.
func TestSheetFeedRequests(t *testing.T) {
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, awemes("a1", "a2"))
	})
	a := withRoots(&app{c: c, me: dy.User{ID: "me"}, pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	last := func(path string) url.Values {
		t.Helper()
		var q url.Values
		for _, u := range asked() {
			if u.Path == path {
				q = u.Query()
			}
		}
		if q == nil {
			t.Fatalf("%s not asked for", path)
		}
		return q
	}

	for _, tc := range []struct {
		author  string
		ownList bool
	}{{"me", true}, {"someone", false}} {
		sh := &sheet{v: dy.Video{ID: "v", AuthorID: tc.author}}
		a.showSheetTab(sh, sheetTabAuthor)
		drain(t, a, func() bool { return len(sh.author.items) == 2 })
		q := last("/aweme/v1/web/aweme/post/")
		if q.Get("sec_user_id") != tc.author || q.Has("publish_video_strategy_type") == tc.ownList {
			t.Fatalf("works of %s asked as %v", tc.author, q)
		}
	}

	sh := &sheet{v: dy.Video{ID: "v", Mix: dy.Mix{ID: "m", Name: "某剧", Episode: 30, Updated: 40}}}
	a.showSheetTab(sh, sheetTabMix)
	drain(t, a, func() bool { return len(sh.mix.items) == 2 })
	if got := last("/aweme/v1/web/mix/aweme/").Get("cursor"); got != "26" {
		t.Fatalf("episode 30 asked from cursor %s", got)
	}
	a.earlierEpisodes(sh)
	drain(t, a, func() bool { return len(sh.mix.items) == 2 })
	if got := last("/aweme/v1/web/mix/aweme/").Get("cursor"); got != "0" || sh.mix.startCursor != 0 {
		t.Fatalf("earlier episodes asked from cursor %s", got)
	}
}

// 大家都在搜 atop the comments searches its word, which the search box then
// shows; so does a search word linked in a comment. TikTok's client stands
// in: Douyin's signs a search and its accounts on two goroutines sharing one
// random source, which the race detector flags (internal/sign).
func TestSearchPromptBarAndLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) }))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	client, err := tiktok.New()
	if err != nil {
		t.Fatal(err)
	}
	client.SetBaseURLForTest(srv.URL)
	for _, tc := range []struct{ name, click, word string }{
		{"bar", "大家都在搜：猫咪", "猫咪"},
		{"link", "小狗", "小狗"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := stub("推荐", 1)
			ready(t, p.list[0])
			a := withRoots(&app{mode: modeTikTok, tt: client, pages: []*page{p}, posted: make(chan func(), 64)})
			text := "去搜小狗吧"
			start := strings.Index(text, "小狗")
			a.sheet = &sheet{done: true, v: dy.Video{ID: "v"}, searchPrompt: dy.SearchPrompt{Hint: "大家都在搜", Word: "猫咪"},
				items: []dy.Comment{{ID: "c", Author: "甲", Text: text, Links: []dy.CommentLink{{Start: start, End: start + len("小狗"), Kind: dy.CommentSearch, Target: "小狗"}}}}}
			tt := newTester(a)
			if err := tt.Click(tc.click); err != nil {
				t.Fatalf("%v; texts %q", err, tt.Texts())
			}
			if a.query != tc.word || a.cur().title != "搜索："+tc.word {
				t.Fatalf("query %q, page %q", a.query, a.cur().title)
			}
		})
	}
}

// The search word asked for when the video carried none is asked for once,
// when the comments show, and shows atop them.
func TestSearchPromptAskedOnce(t *testing.T) {
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"words":[{"word":"热词"}]}]}`)
	})
	p := stub("推荐", 1)
	a := withRoots(&app{c: c, pages: []*page{p}, posted: make(chan func(), 64)})
	sh := &sheet{done: true, v: dy.Video{ID: "v"}}
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh) }, 1100, 760)
	drain(t, a, func() bool { return sh.searchPrompt.Word != "" })
	tt.Frame()
	tt.Frame()
	n := 0
	for _, u := range asked() {
		if strings.HasSuffix(u.Path, "/suggest_words/") {
			n++
		}
	}
	if n != 1 || !tt.HasText("热词") {
		t.Fatalf("asked %d times, texts %q", n, tt.Texts())
	}
}

// In the narrowest panel, 340 wide, the four tabs and the close button sit
// on one line, each label whole, none past the panel's edge.
func TestSheetTabsFitNarrowPanel(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	sh := &sheet{total: 123456, done: true, v: dy.Video{ID: "v", AuthorID: "au", Mix: dy.Mix{ID: "m", Name: "某剧"}}}
	labels := []string{"评论 " + count(sh.total), "合集", "TA的作品", "相关推荐", "关闭评论"}
	widths := func(winW int) []ui.Rect {
		tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh) }, winW, 760)
		var rs []ui.Rect
		for _, l := range labels {
			r, ok := tt.Find(l)
			if !ok {
				t.Fatalf("%q not shown at %d: %q", l, winW, tt.Texts())
			}
			rs = append(rs, r)
		}
		return rs
	}
	if w := sideW(1100); w != 340 {
		t.Fatalf("narrow panel %v", w)
	}
	narrow, wide := widths(1100), widths(1600)
	for i, r := range narrow {
		if r.X+r.W > 340 || r.W < wide[i].W-0.5 {
			t.Errorf("%q at %+v in 340, %+v in 420", labels[i], r, wide[i])
		}
		if i > 0 && (r.X < narrow[i-1].X+narrow[i-1].W || r.Y > narrow[0].Y+narrow[0].H) {
			t.Errorf("%q at %+v after %+v: not on one line", labels[i], r, narrow[i-1])
		}
	}
	a.mode = modeTikTok
	tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh) }, 1100, 760)
	if tt.HasText("合集") || tt.HasText("相关推荐") || !tt.HasText("TA的作品") {
		t.Fatalf("TikTok tabs: %q", tt.Texts())
	}
}

// A search link in a comment ends in a magnifier, its own inline object;
// the emoji on both sides of it still draw at theirs.
func TestCommentSearchLinkIcon(t *testing.T) {
	var buf bytes.Buffer
	blue := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for i := range blue.Pix {
		blue.Pix[i] = []byte{0, 0, 255, 255}[i%4]
	}
	if err := png.Encode(&buf, blue); err != nil {
		t.Fatal(err)
	}
	// The columns of a band through the text that show the emoji's blue,
	// and the link's color, in runs from the left.
	columns := func(kind dy.CommentLinkKind) (blues, yellows [][2]int) {
		a := &app{emoji: map[string]string{"[赞]": "e"}, posted: make(chan func(), 64)}
		a.img = newImages(func(string) ([]byte, error) { return buf.Bytes(), nil }, func(fn func()) { a.posted <- fn })
		text := "[赞]搜索词[赞]"
		start := strings.Index(text, "搜索词")
		cm := dy.Comment{Text: text, Links: []dy.CommentLink{{Start: start, End: start + len("搜索词"), Kind: kind, Target: "搜索词"}}}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Padding(20).Children(func() { a.commentRichText(c, &sheet{}, cm, 20) })
		}, 400, 100)
		tt.Frame()
		drain(t, a, func() bool { return a.img.get("e") != nil || a.img.getSized("e", emojiEdge) != nil })
		tt.Frame()
		img := tt.Image()
		sx := float32(img.Bounds().Dx()) / 400
		r, ok := tt.Find("搜索词")
		if !ok {
			t.Fatalf("no text: %q", tt.Texts())
		}
		run := func(runs [][2]int, x int, on bool) [][2]int {
			if !on {
				return runs
			}
			if n := len(runs); n > 0 && runs[n-1][1] >= x-1 {
				runs[n-1][1] = x
				return runs
			}
			return append(runs, [2]int{x, x})
		}
		wantLink := color.RGBA{0xf9, 0xcc, 0x66, 255}
		if !pal.dark {
			wantLink = color.RGBA{0xb8, 0x6b, 0x00, 255}
		}
		for x := 0; x < img.Bounds().Dx(); x++ {
			var isBlue, isYellow bool
			for y := int((r.Y + 2) * sx); y < int((r.Y+r.H-2)*sx); y++ {
				c := img.RGBAAt(x, y)
				isBlue = isBlue || (c.B > 200 && c.R < 60 && c.G < 60)
				isYellow = isYellow || near(c, wantLink)
			}
			blues, yellows = run(blues, x, isBlue), run(yellows, x, isYellow)
		}
		return blues, yellows
	}
	sb, sy := columns(dy.CommentSearch)
	ub, uy := columns(dy.CommentURL)
	if len(sb) != 2 || len(ub) != 2 {
		t.Fatalf("emoji drawn in %v with the search link, %v with a plain one", sb, ub)
	}
	extent := func(runs [][2]int) int { return runs[len(runs)-1][1] - runs[0][0] }
	if len(sy) == 0 || len(uy) == 0 || sy[0][0] < sb[0][1] || sy[len(sy)-1][1] > sb[1][0] || extent(sy) < extent(uy)+10 {
		t.Fatalf("link colored in %v between emoji %v; a plain link in %v", sy, sb, uy)
	}
}

func near(c, want color.RGBA) bool {
	d := func(a, b uint8) int { return max(int(a), int(b)) - min(int(a), int(b)) }
	return d(c.R, want.R) < 24 && d(c.G, want.G) < 24 && d(c.B, want.B) < 24
}

// BenchmarkCommentPanel lays out the panel of 200 comments, and of a
// series of 40 episodes.
func BenchmarkCommentPanel(b *testing.B) {
	sh := makePerfComments(200, 0)
	sh.v.Mix = dy.Mix{ID: "m", Name: "某剧", Episode: 3, Updated: 40}
	sh.v.AuthorID = "au"
	sh.searchPrompt = dy.SearchPrompt{Hint: "大家都在搜", Word: "热词"}
	f := sh.feed(sheetTabMix)
	f.done = true
	for i := range 40 {
		f.items = append(f.items, dy.Video{ID: fmt.Sprint("e", i), Desc: fmt.Sprintf("第%d集", i+1), Mix: dy.Mix{ID: "m", Episode: i + 1}, Likes: 1000 * i})
	}
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	for _, tab := range []sheetTab{sheetTabComments, sheetTabMix} {
		b.Run(sheetTabs[tab].label, func(b *testing.B) {
			sh.tab = tab
			tt := ui.NewTester(func(c *ui.Context) { a.commentPanel(c, sh) }, 1100, 760)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				tt.Frame()
			}
		})
	}
}
