package app

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// fakeMusic is a 图文 post's music that plays nothing, keeping what it was told.
type fakeMusic struct {
	mu                   sync.Mutex
	url                  string
	start, end           time.Duration
	playing, muted, shut bool
	vol                  float64
	norm                 bool
}

func (m *fakeMusic) Play()                  { m.mu.Lock(); m.playing = true; m.mu.Unlock() }
func (m *fakeMusic) Pause()                 { m.mu.Lock(); m.playing = false; m.mu.Unlock() }
func (m *fakeMusic) Playing() bool          { m.mu.Lock(); defer m.mu.Unlock(); return m.playing }
func (m *fakeMusic) SetMuted(b bool)        { m.mu.Lock(); m.muted = b; m.mu.Unlock() }
func (m *fakeMusic) SetVolume(v float64)    { m.mu.Lock(); m.vol = v; m.mu.Unlock() }
func (m *fakeMusic) SetLoudnessNorm(b bool) { m.mu.Lock(); m.norm = b; m.mu.Unlock() }
func (m *fakeMusic) Close()                 { m.mu.Lock(); m.playing, m.shut = false, true; m.mu.Unlock() }

// albumPhotos is n pictures at x.test, WebP first and the JPEG after, as
// Douyin's url_list gives them.
func albumPhotos(id string, n int) []dy.Photo {
	ps := make([]dy.Photo, n)
	for i := range ps {
		u := fmt.Sprintf("https://x.test/%s/%d~tplv-dy-aweme-images-v2:3000:3000:q75", id, i)
		ps[i] = dy.Photo{URL: u + ".webp", FallbackURL: u + ".jpeg", W: 900, H: 1200}
	}
	return ps
}

func albumVideo(id string, n int, music string) dy.Video {
	ps := albumPhotos(id, n)
	return dy.Video{ID: id, Author: "作者", AuthorUID: "u" + id, AwemeType: 68, Cover: ps[0].URL, Poster: ps[0].URL,
		Album: &dy.PhotoAlbum{Photos: ps, MusicURL: music, MusicTitle: onOff(music != "", "夜曲", ""), MusicStart: time.Second, MusicEnd: 9 * time.Second}}
}

// pngBytes is a w by h picture.
func pngBytes(w, h int) []byte {
	var buf bytes.Buffer
	png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)))
	return buf.Bytes()
}

// albumServer answers Douyin's comments and detail, and serves every picture
// as a PNG, but those whose path holds broken: their WebP does not decode.
func albumServer(t *testing.T, detail func(id string) string) (*dy.Client, func() []string) {
	pic := pngBytes(40, 50)
	c, asked := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/comment/list/"):
			fmt.Fprint(w, `{"status_code":0,"comments":[],"has_more":0,"total":0}`)
		case strings.Contains(r.URL.Path, "/aweme/detail/") && detail != nil:
			fmt.Fprint(w, detail(r.URL.Query().Get("aweme_id")))
		case strings.Contains(r.URL.Path, "broken") && strings.HasSuffix(r.URL.Path, ".webp"):
			w.Write([]byte("RIFF....WEBPnot really"))
		case strings.Contains(r.URL.Path, "missing"):
			http.Error(w, "gone", http.StatusNotFound)
		default:
			w.Write(pic)
		}
	})
	return c, func() []string {
		var ps []string
		for _, u := range asked() {
			ps = append(ps, u.Path)
		}
		return ps
	}
}

// newAlbumApp is 推荐 showing vs, the first a 图文 post, opened as the window
// would: its music, if any, a fakeMusic.
func newAlbumApp(t *testing.T, vs ...dy.Video) (*app, *ui.Tester, *fakeMusic) {
	t.Helper()
	c, _ := albumServer(t, nil)
	p := &page{title: "推荐", done: true}
	for _, v := range vs {
		p.list = append(p.list, &slot{v: v})
	}
	a := withRoots(&app{pages: []*page{p}, c: c, signedIn: true, posted: make(chan func(), 256)})
	a.img = newImages(a.fetchImage, a.post)
	a.photos = newImages(a.fetchImage, a.post)
	a.photos.keep, a.photos.budget = photoKeep, photoBudget
	a.sendWatched = func(string, string, int) error { return nil }
	fm := &fakeMusic{}
	a.openMusic = func(_ context.Context, url string, _ media.StreamOptions, start, end time.Duration) (musicPlayer, error) {
		fm.url, fm.start, fm.end = url, start, end
		return fm, nil
	}
	tt := newTester(a)
	a.now = tt.Now
	a.fill()
	s := p.list[0]
	waitFor(t, a, tt, func() bool { return s.albumOpen() && a.photo(s.photos()[0]) != nil })
	return a, tt, fm
}

// run runs what a posted and frames d on.
func run(a *app, tt *ui.Tester, d time.Duration) {
	for end := tt.Now().Add(d); tt.Now().Before(end); {
		for drained := false; !drained; {
			select {
			case fn := <-a.posted:
				fn()
			default:
				drained = true
			}
		}
		tt.Advance(min(100*time.Millisecond, end.Sub(tt.Now())))
	}
	tt.Frame()
}

// A 图文 post plays its pictures one after another with its music under
// them, looping to the first; a pause holds both.
func TestAlbumSlideshow(t *testing.T) {
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	s := a.cur().list[0]
	if fm.url != "https://x.test/m.mp3" || fm.start != time.Second || fm.end != 9*time.Second || !fm.Playing() || fm.muted {
		t.Fatalf("music %+v", fm)
	}
	if !tt.HasText("1 / 3  ♪ 夜曲") {
		t.Fatalf("bar: %q", tt.Texts())
	}
	for _, want := range []int{1, 2, 0} {
		run(a, tt, albumDwell)
		if s.clock.idx != want {
			t.Fatalf("after a dwell: picture %d, want %d", s.clock.idx, want)
		}
	}
	tt.ClickAt(400, 300) // the picture
	run(a, tt, 2*albumDwell)
	if !a.paused || fm.Playing() || s.clock.idx != 0 {
		t.Fatalf("paused %v: music playing %v, picture %d", a.paused, fm.Playing(), s.clock.idx)
	}
	tt.Key(0, ui.KeySpace)
	run(a, tt, albumDwell)
	if a.paused || !fm.Playing() || s.clock.idx != 1 {
		t.Fatalf("played again %v: music playing %v, picture %d", !a.paused, fm.Playing(), s.clock.idx)
	}
}

// The presses beside the picture, ← → A D and a sideways swipe go through
// the pictures, each its dwell anew; up and down go through the list.
func TestAlbumNavigation(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 4, ""), albumVideo("q", 2, ""))
	s := a.cur().list[0]
	at := func(want int, how string) {
		t.Helper()
		tt.Frame()
		if s.clock.idx != want {
			t.Fatalf("%s: picture %d, want %d", how, s.clock.idx, want)
		}
	}
	tt.Move(500, 300) // the presses show with the pointer over the picture
	tt.Frame()
	if err := tt.Click("下一张"); err != nil {
		t.Fatal(err)
	}
	at(1, "下一张")
	if err := tt.Click("上一张"); err != nil {
		t.Fatal(err)
	}
	at(0, "上一张")
	tt.Key(0, ui.KeyLeft)
	at(3, "← round the start")
	tt.Key(0, ui.KeyRight)
	at(0, "→ round the end")
	tt.Key(0, ui.KeyD)
	at(1, "D")
	tt.Key(0, ui.KeyA)
	at(0, "A")
	run(a, tt, albumDwell-time.Second)
	tt.Key(0, ui.KeyRight)
	run(a, tt, 2*time.Second)
	at(1, "a press starts the dwell anew")

	tt.Scroll(500, 300, 40, 2)
	at(2, "a sideways swipe")
	tt.Advance(300 * time.Millisecond) // the swipe over
	if a.cur().idx != 0 {
		t.Fatal("a sideways swipe stepped the list")
	}
	tt.Scroll(500, 300, 0, 40)
	tt.Frame()
	if a.cur().idx != 1 {
		t.Fatalf("a swipe down: list at %d, want 1", a.cur().idx)
	}
}

// pressProgress presses the album's progress at frac of its width, then
// moves to frac2, and lets go.
func pressProgress(t *testing.T, tt *ui.Tester, frac, frac2 float32) {
	t.Helper()
	var r ui.Rect
	for _, in := range tt.AccessAll() {
		if in.Name == "图片进度" {
			r = in.Bounds
		}
	}
	if r.W == 0 {
		t.Fatalf("no progress in %q", tt.Texts())
	}
	tt.Press(r.X+r.W*frac, r.Y+r.H/2)
	tt.Frame()
	tt.Move(r.X+r.W*frac2, r.Y+r.H/2)
	tt.Frame()
	tt.Release(r.X+r.W*frac2, r.Y+r.H/2)
	tt.Frame()
}

// Up to 20 pictures have a bar each, which a press goes to; more have one
// line, which a drag goes along, and the count.
func TestAlbumProgress(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 5, ""))
	s := a.cur().list[0]
	tt.Move(500, 300)
	pressProgress(t, tt, 0.7, 0.1)
	if s.clock.idx != 3 {
		t.Fatalf("pressed at 70%% of 5 bars: picture %d, want 3 (a drag does not move it)", s.clock.idx)
	}

	a, tt, _ = newAlbumApp(t, albumVideo("q", 30, ""))
	s = a.cur().list[0]
	tt.Move(500, 300)
	pressProgress(t, tt, 0.1, 0.52)
	if s.clock.idx != 15 || !tt.HasText("16 / 30") {
		t.Fatalf("dragged to 52%% of 30: picture %d, want 15; bar %q", s.clock.idx, tt.Texts())
	}
}

// With 连播 the last picture's dwell goes to the next video, the post's
// music closed with it.
func TestAlbumAutoNext(t *testing.T) {
	a, tt, fm := newAlbumApp(t, albumVideo("p", 2, "https://x.test/m.mp3"), albumVideo("q", 2, ""))
	a.autoNext = true
	run(a, tt, 2*albumDwell+500*time.Millisecond)
	if a.cur().idx != 1 || !fm.shut {
		t.Fatalf("list at %d, music closed %v", a.cur().idx, fm.shut)
	}
}

// A silent post plays as long and is as watched: its comments fetched a
// second in, Douyin told of it as a 图文 post two seconds in.
func TestAlbumSilentWatched(t *testing.T) {
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, ""))
	s := a.cur().list[0]
	if s.music != nil || fm.url != "" {
		t.Fatalf("a silent post opened music %q", fm.url)
	}
	run(a, tt, 1200*time.Millisecond)
	if s.comments == nil || s.reported {
		t.Fatalf("1.2 s in: comments %v, reported %v", s.comments != nil, s.reported)
	}
	run(a, tt, time.Second)
	if !s.reported || len(a.watched) != 1 || a.watched[0].AwemeType != 68 {
		t.Fatalf("2.2 s in: reported %v, queued %+v", s.reported, a.watched)
	}
}

// The pictures keep a cache of their own, the one shown and those around it
// at most, which leaves the covers' alone.
func TestAlbumPhotoCache(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 12, ""))
	s := a.cur().list[0]
	cover := "https://x.test/cover.jpeg"
	for range 12 {
		a.img.get(cover)
		tt.Key(0, ui.KeyRight)
		run(a, tt, 200*time.Millisecond)
	}
	if n := len(a.photos.m); n > photoKeep {
		t.Fatalf("%d pictures kept, want at most %d", n, photoKeep)
	}
	for k := range a.img.m { // the first picture is the post's cover too, at a cover's size
		if strings.Contains(k, "/p/") && k != s.v.Poster {
			t.Fatalf("a picture in the covers' cache: %s", k)
		}
	}
	if a.img.m[cover] == nil || a.img.m[cover].bmp == nil {
		t.Fatal("the cover was let go")
	}
	if ph, _ := s.photoAt(); a.photo(ph) == nil {
		t.Fatal("the picture shown is not loaded")
	}
}

// A WebP that does not decode shows its JPEG.
func TestAlbumWebPFallsBackToJPEG(t *testing.T) {
	v := albumVideo("p", 2, "")
	v.Album.Photos[1].URL = "https://x.test/broken/1.webp"
	v.Album.Photos[1].FallbackURL = "https://x.test/broken/1.jpeg"
	a, tt, _ := newAlbumApp(t, v)
	tt.Key(0, ui.KeyRight)
	ph := v.Album.Photos[1]
	waitFor(t, a, tt, func() bool { return a.photo(ph) != nil })
	if !a.photos.failedAt(ph.URL) || a.photos.m[ph.FallbackURL] == nil {
		t.Fatal("the JPEG did not stand in for the WebP")
	}
}

// A post from the disk cache is read again before it opens, and one whose
// picture shown fails (its signed address expired) is read again then.
func TestAlbumRefreshesExpiredAddresses(t *testing.T) {
	detail := func(id string) string {
		img := `{"width":900,"height":1200,"url_list":["https://x.test/fresh/` + id + `.webp","https://x.test/fresh/` + id + `.jpeg"]}`
		return `{"status_code":0,"aweme_detail":{"aweme_id":"` + id + `","aweme_type":68,"images":[` + img + `,` + img + `]}}`
	}
	c, _ := albumServer(t, detail)
	stale := albumVideo("p", 2, "")
	broken := albumVideo("q", 2, "")
	for i := range broken.Album.Photos {
		broken.Album.Photos[i].URL, broken.Album.Photos[i].FallbackURL = "https://x.test/broken/q.webp", "https://x.test/broken/q.webp"
	}
	p := &page{title: "推荐", done: true, list: []*slot{{v: stale, cached: true}, {v: broken}}}
	a := withRoots(&app{pages: []*page{p}, c: c, posted: make(chan func(), 256)})
	a.photos = newImages(a.fetchImage, a.post)
	tt := newTester(a)
	a.now = tt.Now
	a.fill()
	waitFor(t, a, tt, func() bool { return p.list[0].albumOpen() })
	if u := p.list[0].v.Album.Photos[0].URL; u != "https://x.test/fresh/p.webp" || p.list[0].cached {
		t.Fatalf("the cached post shows %s", u)
	}
	a.lastNav = time.Time{}
	a.step(1)
	waitFor(t, a, tt, func() bool { return strings.Contains(p.list[1].v.Album.Photos[0].URL, "/fresh/") })
}

// Cards say 图文 · n where a video's say its length, 精选's big card shows
// the cover and opens nothing.
func TestAlbumCards(t *testing.T) {
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, posted: make(chan func(), 64)})
	a.picks.list = []*slot{{v: albumVideo("p", 9, "https://x.test/m.mp3")}, {v: albumVideo("q", 1, "")}, {v: dy.Video{ID: "v", Duration: 15 * time.Second}}}
	a.picks.done = true
	opened := 0
	a.openMusic = func(context.Context, string, media.StreamOptions, time.Duration, time.Duration) (musicPlayer, error) {
		opened++
		return &fakeMusic{}, nil
	}
	tt := newTester(a)
	a.root(a.picks)
	tt.Frame()
	texts := tt.Texts()
	if !slices.Contains(texts, "图文 · 9") || !slices.Contains(texts, "图文") || !slices.Contains(texts, "00:15") || slices.Contains(texts, "00:00") {
		t.Fatalf("cards: %q", texts)
	}
	if s := a.picks.list[0]; s.loading || s.opened() || opened != 0 {
		t.Fatalf("the big card opened the post: loading %v, opened %v, music %d", s.loading, s.opened(), opened)
	}
}

// Before the next item, a 图文 post's first picture loads; a video's stream
// warms as before, which a window does.
func TestPreloadNextAlbum(t *testing.T) {
	c, _ := albumServer(t, nil)
	cur := &slot{v: dy.Video{ID: "v"}}
	ready(t, cur)
	next := &slot{v: albumVideo("p", 3, "")}
	p := &page{title: "推荐", done: true, list: []*slot{cur, next}}
	a := &app{pages: []*page{p}, c: c, posted: make(chan func(), 64)}
	a.photos = newImages(a.fetchImage, a.post)
	a.preloadNextVideo(p)
	first := next.photos()[0]
	if a.photos.m[first.URL] == nil || a.photos.m[next.photos()[1].URL] != nil {
		t.Fatalf("loading %v, want the first picture alone", keysOf(a.photos.m))
	}
	if a.preload.asset != nil {
		t.Fatal("a stream warmed for a 图文 post")
	}
}

func keysOf(m map[string]*picture) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// 小窗 shows the picture shown, and goes on to the next as the main window does.
func TestPipShowsAlbum(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 3, ""))
	s := a.cur().list[0]
	a.pipOn = true
	pip := ui.NewTester(a.pipView, 320, 180)
	a.now = pip.Now
	s.clock.since = pip.Now() // its clock now pip's
	pip.Frame()
	if pip.HasText("在主窗口里选一个视频播放") {
		t.Fatal("小窗 shows no post")
	}
	pip.Advance(albumDwell + 100*time.Millisecond) // the main window draws nothing meanwhile
	if s.clock.idx != 1 {
		t.Fatalf("小窗 alone: picture %d, want 1", s.clock.idx)
	}
	_ = tt
}

// A 图文 post's link is its /note/ page.
func TestAlbumLink(t *testing.T) {
	if u := videoURL(albumVideo("7", 2, "")); u != "https://www.douyin.com/note/7" {
		t.Fatal(u)
	}
	if u := videoURL(dy.Video{ID: "8"}); u != "https://www.douyin.com/video/8" {
		t.Fatal(u)
	}
}

// 保存全部图片 puts every picture in Downloads/抖音-<author>-<id>/; 保存当前
// 图片 the one shown.
func TestSaveAlbumPhotos(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 3, ""))
	home := t.TempDir() // after fakeDouyin's own HOME
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s := a.cur().list[0]
	dir := filepath.Join(home, "Downloads", "抖音-作者-p")
	a.save(s)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	names := func() []string {
		es, _ := os.ReadDir(dir)
		var ns []string
		for _, e := range es {
			ns = append(ns, e.Name())
		}
		return ns
	}
	if got := names(); !slices.Equal(got, []string{"01.jpeg", "02.jpeg", "03.jpeg"}) {
		t.Fatalf("saved %q (%s)", got, s.saved)
	}
	os.RemoveAll(dir)
	tt.Key(0, ui.KeyRight)
	s.saved = ""
	a.savePhotos(s, false)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	if got := names(); !slices.Equal(got, []string{"02.jpeg"}) {
		t.Fatalf("saved the one shown as %q", got)
	}
	os.RemoveAll(dir)
	s.v.Album.Photos[1].DownloadURL = "https://x.test/missing/1.jpeg"
	s.v.Album.Photos[1].FallbackURL = "https://x.test/missing/1.jpeg"
	s.saved = ""
	a.savePhotos(s, false)
	waitFor(t, a, tt, func() bool { return strings.HasPrefix(s.saved, "已存到") })
	if got := names(); !slices.Equal(got, []string{"02.webp"}) {
		t.Fatalf("fallback saved as %q, want [02.webp]", got)
	}
}

// Hovering the album nav buttons pins the stage HUD; 查看原图 pauses and opens
// the viewer at photoEdge with photo labels instead of comment labels.
func TestAlbumNavPinsHUDAndPhotoViewer(t *testing.T) {
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	tt.Move(500, 300)
	tt.Frame()
	var nextBounds ui.Rect
	for _, in := range tt.AccessAll() {
		if in.Name == "下一张" {
			nextBounds = in.Bounds
		}
	}
	if nextBounds.W == 0 {
		t.Fatal("下一张 button not found")
	}
	tt.Move(nextBounds.X+nextBounds.W/2, nextBounds.Y+nextBounds.H/2)
	tt.Frame()
	if !a.stageHUD.overlayHovered {
		t.Fatal("hovering 下一张 did not pin stage HUD")
	}
	if err := tt.Click("查看原图"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.picViewer.open || !a.paused || fm.Playing() {
		t.Fatalf("viewer open=%v paused=%v music=%v", a.picViewer.open, a.paused, fm.Playing())
	}
	if a.picViewer.label != "查看原图" || a.picViewer.saveTitle != "保存图片" || a.picViewer.fullEdge != photoEdge {
		t.Fatalf("viewer metadata: label=%q saveTitle=%q fullEdge=%d", a.picViewer.label, a.picViewer.saveTitle, a.picViewer.fullEdge)
	}
}

// 收藏 tells Douyin it is a 图文 post (aweme_type 68).
func TestCollectAlbum(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 2, ""))
	var kinds []int
	a.setSaved = func(_ string, kind int, _ bool) error { kinds = append(kinds, kind); return nil }
	tt.Key(0, ui.KeyC)
	waitFor(t, a, tt, func() bool { return len(kinds) == 1 })
	if kinds[0] != 68 {
		t.Fatalf("aweme_type %d", kinds[0])
	}
}

// Another page over the post holds its music and its slideshow, where they
// were; back, both go on; another root lets the music go. The computer stays
// awake while it plays, not while it is paused.
func TestAlbumLifecycle(t *testing.T) {
	a, tt, fm := newAlbumApp(t, albumVideo("p", 3, "https://x.test/m.mp3"))
	held := 0
	a.keepAwake = func(string, bool) func() { held++; return func() { held-- } }
	s := a.cur().list[0]
	tt.Frame()
	if held != 1 {
		t.Fatalf("playing, %d holds on sleep", held)
	}
	a.toggle()
	tt.Frame()
	if held != 0 {
		t.Fatalf("paused, %d holds on sleep", held)
	}
	a.toggle()
	run(a, tt, time.Second)
	a.open(stub("搜索", 1))
	run(a, tt, 2*albumDwell)
	if fm.Playing() || s.clock.running() || s.clock.idx != 0 || fm.shut {
		t.Fatalf("held: music playing %v closed %v, slideshow running %v at %d", fm.Playing(), fm.shut, s.clock.running(), s.clock.idx)
	}
	a.back()
	run(a, tt, albumDwell-time.Second+100*time.Millisecond)
	if !fm.Playing() || s.clock.idx != 1 {
		t.Fatalf("back: music playing %v, picture %d, want 1", fm.Playing(), s.clock.idx)
	}
	a.setVolume(0.3, false)
	if fm.vol != 0.3 {
		t.Fatalf("volume %g", fm.vol)
	}
	a.root(a.picks)
	if !fm.shut {
		t.Fatal("another root left the music open")
	}
}

// B and the speed keys say why they do nothing on a 图文 post.
func TestAlbumKeysSayWhy(t *testing.T) {
	a, tt, _ := newAlbumApp(t, albumVideo("p", 2, ""))
	for key, want := range map[ui.Key]string{ui.KeyB: "图文不支持弹幕", ui.KeyBracketRight: "图文不能调倍速"} {
		dmOff, speed := a.dmOff, a.speed
		tt.Key(0, key)
		tt.Frame()
		if a.indicator.label != want || a.dmOff != dmOff || a.speed != speed {
			t.Fatalf("%v: indicator %q, danmaku off %v, speed %g", key, a.indicator.label, a.dmOff, a.speed)
		}
	}
}
