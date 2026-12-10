package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	igsvc "douyin/internal/ig"
)

// igApp is MyInstagram: Instagram's timeline, read through a signed-in
// WebView page, shown and played by MyDouyin's own pages.
type igApp struct {
	a      *app
	web    *igWeb
	svc    *igsvc.Client
	img    *images
	ctx    context.Context
	cancel context.CancelFunc

	grid   []igsvc.Reel
	cursor string
	more   bool
	loaded bool
	busy   bool
	err    string
	gen    int // counts feed requests: one answered after another is dropped
	list   ui.ListState

	player    *igPlayer
	comments  igCommentList
	login     bool
	loginBusy bool
	closed    bool

	search  igSearch
	profile igProfile
}

// igSearch is the search page: the field, and the accounts and posts it found.
type igSearch struct {
	open  bool
	query string
	box   ui.Handle
	focus bool
	busy  bool
	err   string
	users []igsvc.User
	posts []igsvc.Reel
	forQ  string
	list  ui.ListState
}

// igProfile is an account's page and its posts.
type igProfile struct {
	user      igsvc.User
	posts     int
	followers int
	following int
	items     []igsvc.Reel
	cursor    string
	more      bool
	busy      bool
	err       string
	gen       int
	list      ui.ListState
}

// igCommentList is the comments drawer, read only.
type igCommentList struct {
	open    bool
	mediaID string
	items   []igsvc.Comment
	cursor  string
	more    bool
	busy    bool
	err     string
	list    ui.ListState
}

// igDir returns the directory MyInstagram's settings and caches live in.
func (a *app) igDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

// ensureIG lazily creates MyInstagram's state, page and client.
func (a *app) ensureIG() *igApp {
	if a.ig != nil {
		return a.ig
	}
	ctx, cancel := context.WithCancel(context.Background())
	ig := &igApp{a: a, ctx: ctx, cancel: cancel}
	ig.svc = igsvc.New(igsvc.Config{
		ProfileDir: a.igDir(),
		ProxyURL:   strings.TrimSpace(a.proxyURL),
	})
	ig.web = &igWeb{a: a}
	ig.svc.SetWeb(ig.web)
	ig.img = newImages(func(rawURL string) ([]byte, error) {
		cctx, ccancel := context.WithTimeout(ig.baseCtx(), 20*time.Second)
		defer ccancel()
		return ig.svc.Image(cctx, rawURL)
	}, a.post)
	ig.img.cacheDir = a.coverCacheDir()
	if a.win != nil {
		ig.img.releasePixels = true
	}
	a.ig = ig
	return ig
}

func (ig *igApp) baseCtx() context.Context {
	if ig != nil && ig.ctx != nil {
		return ig.ctx
	}
	return context.Background()
}

func (a *app) igModalOpen() bool {
	return a.mode == modeInstagram && a.ig != nil && (a.ig.login || a.ig.comments.open)
}

func (a *app) igSweepImages() {
	if a.ig != nil && a.ig.img != nil {
		a.ig.img.sweep()
	}
}

// igResume brings MyInstagram back as its mode shows, loading its timeline if
// this is the first look. The hidden WebView is only created when a request or
// login needs it.
func (a *app) igResume() {
	a.ensureIG()
	a.igEnsureLoaded()
}

// igSuspend releases MyInstagram's playback, images, and idle WebView when
// another mode shows so leaving MyInstagram does not keep browser memory alive.
func (a *app) igSuspend() {
	if a.ig == nil {
		return
	}
	a.ig.login = false
	a.igReleasePlayer()
	if a.ig.web != nil {
		if a.ig.web.warmIdle() {
			a.ig.web.destroy()
		} else {
			if a.ig.web.v != nil {
				a.ig.web.v.Page().SetAudioMuted(true)
			}
			a.ig.web.touch()
		}
	}
	if a.ig.img != nil {
		a.ig.img.clear()
	}
}

// igClose releases MyInstagram's page, in-flight tasks, and player on close.
func (a *app) igClose() {
	if a.ig == nil {
		return
	}
	a.ig.closed = true
	a.ig.login = false
	if a.ig.cancel != nil {
		a.ig.cancel()
	}
	a.igReleasePlayer()
	if a.ig.web != nil {
		a.ig.web.close()
	}
	if a.ig.img != nil {
		a.ig.img.clear()
	}
	a.ig = nil
}

// igEnsureLoaded asks for the timeline once per entry.
func (a *app) igEnsureLoaded() {
	ig := a.ensureIG()
	if ig.loaded || ig.busy || ig.err != "" {
		return
	}
	a.igRefresh()
}

// igRefresh asks for the timeline from its start.
func (a *app) igRefresh() {
	ig := a.ensureIG()
	if ig.busy {
		return
	}
	_ = ig.web.ensure()
	a.igReleasePlayer()
	ig.busy, ig.err = true, ""
	ig.gen++
	gen := ig.gen
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 75*time.Second)
		defer cancel()
		var page igsvc.Page
		var err error
		// The first replay can come back empty while the page warms up; a few
		// tries, each reading the page's latest request, usually get the timeline.
		for try := 0; try < 6; try++ {
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
			if try > 0 {
				svc.ResetTemplate()
				if !sleepCtx(ctx, 1200*time.Millisecond) {
					err = ctx.Err()
					break
				}
			}
			page, err = svc.Feed(ctx, "", 12)
			if err == nil && len(page.Items) > 0 {
				break
			}
			// An empty page or a stale captured request is worth another try;
			// a dead session is not.
			if err != nil && !errors.Is(err, igsvc.ErrNoFeed) && !errors.Is(err, igsvc.ErrUnavailable) {
				break
			}
		}
		a.post(func() {
			if ig.closed || ig.gen != gen {
				return
			}
			ig.busy = false
			if err != nil {
				ig.err = igErrText(err)
				return
			}
			ig.loaded = true
			ig.grid = page.Items
			ig.cursor = page.Cursor
			ig.more = page.More
			a.igPrefetchCovers(ig, page.Items)
			if a.ig == ig && a.mode == modeInstagram {
				a.redraw()
			}
		})
	}()
}

// igLoadMore appends the timeline's next page.
func (a *app) igLoadMore() {
	ig := a.ensureIG()
	if ig.busy || !ig.more {
		return
	}
	ig.busy = true
	gen := ig.gen
	svc, cursor := ig.svc, ig.cursor
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 75*time.Second)
		page, err := svc.Feed(ctx, cursor, 12)
		cancel()
		a.post(func() {
			if ig.closed || ig.gen != gen {
				return
			}
			ig.busy = false
			if err != nil {
				ig.err = igErrText(err)
				return
			}
			seen := make(map[string]bool, len(ig.grid))
			for _, r := range ig.grid {
				seen[r.ID] = true
			}
			for _, r := range page.Items {
				if !seen[r.ID] {
					ig.grid = append(ig.grid, r)
				}
			}
			ig.cursor, ig.more = page.Cursor, page.More
			a.igPrefetchCovers(ig, page.Items)
		})
	}()
}

// igPrefetchCovers starts the covers loading before their cards show.
func (a *app) igPrefetchCovers(ig *igApp, reels []igsvc.Reel) {
	if ig.img == nil {
		return
	}
	for _, r := range reels {
		if r.CoverURL != "" {
			ig.img.get(r.CoverURL)
		}
	}
}

// igErrText is why Instagram did not answer, as the page says it.
func igErrText(err error) string {
	switch {
	case errors.Is(err, igsvc.ErrNeedLogin):
		return "Instagram 需要登录，请点右上角「登录」"
	case errors.Is(err, igsvc.ErrVerify):
		return "Instagram 要求人机验证，请打开登录页完成验证"
	case errors.Is(err, igsvc.ErrRateLimit):
		return "Instagram 请求过于频繁，请稍后再试"
	case errors.Is(err, igsvc.ErrNoFeed):
		return "还没拿到 Instagram 信息流，请稍后重试"
	case errors.Is(err, igsvc.ErrUnavailable):
		return "Instagram 暂不接受这个操作，请稍后再试"
	}
	return err.Error()
}

// igPlaylist is the posts the player steps through: the open profile's, the
// search results', or the timeline's.
func (ig *igApp) igPlaylist() []igsvc.Reel {
	if ig.profile.user.ID != "" {
		return ig.profile.items
	}
	if ig.search.open && len(ig.search.posts) > 0 {
		return ig.search.posts
	}
	return ig.grid
}

// igFindReel is the post with id, wherever it shows.
func (ig *igApp) igFindReel(id string) (igsvc.Reel, int, bool) {
	for i := range ig.grid {
		if ig.grid[i].ID == id {
			return ig.grid[i], i, true
		}
	}
	for i := range ig.profile.items {
		if ig.profile.items[i].ID == id {
			return ig.profile.items[i], i, true
		}
	}
	for i := range ig.search.posts {
		if ig.search.posts[i].ID == id {
			return ig.search.posts[i], i, true
		}
	}
	return igsvc.Reel{}, -1, false
}

// igEachReel writes fn's copy of the post with id back, wherever it shows.
func (ig *igApp) igEachReel(id string, fn func(*igsvc.Reel)) {
	for i := range ig.grid {
		if ig.grid[i].ID == id {
			fn(&ig.grid[i])
		}
	}
	for i := range ig.profile.items {
		if ig.profile.items[i].ID == id {
			fn(&ig.profile.items[i])
		}
	}
	for i := range ig.search.posts {
		if ig.search.posts[i].ID == id {
			fn(&ig.search.posts[i])
		}
	}
	if ig.player != nil && ig.player.reel.ID == id {
		fn(&ig.player.reel)
	}
}

// igEachAuthor writes fn's copy of the account with id back, wherever it shows.
func (ig *igApp) igEachAuthor(id string, fn func(*igsvc.Author)) {
	for i := range ig.grid {
		if ig.grid[i].Author.ID == id {
			fn(&ig.grid[i].Author)
		}
	}
	for i := range ig.profile.items {
		if ig.profile.items[i].Author.ID == id {
			fn(&ig.profile.items[i].Author)
		}
	}
	if ig.player != nil && ig.player.reel.Author.ID == id {
		fn(&ig.player.reel.Author)
	}
	if ig.profile.user.ID == id {
		// The profile's own header follows the same account.
		u := &ig.profile.user
		a := igsvc.Author{ID: u.ID, Username: u.Username, FullName: u.FullName, Avatar: u.Avatar, Verified: u.Verified, Followed: u.Followed}
		fn(&a)
		u.Followed = a.Followed
	}
}

// igToggleLike likes or unlikes a reel, put back if Instagram refused.
func (a *app) igToggleLike(id string) {
	ig := a.ensureIG()
	reel, _, ok := ig.igFindReel(id)
	if !ok {
		return
	}
	on := !reel.Liked
	ig.igEachReel(id, func(r *igsvc.Reel) {
		r.Liked = on
		if on {
			r.LikeCount++
		} else if r.LikeCount > 0 {
			r.LikeCount--
		}
	})
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 40*time.Second)
		err := svc.SetLiked(ctx, id, reel.Token, on)
		cancel()
		if err != nil {
			a.post(func() {
				if ig.closed {
					return
				}
				ig.igEachReel(id, func(r *igsvc.Reel) {
					r.Liked = !on
					if on {
						if r.LikeCount > 0 {
							r.LikeCount--
						}
					} else {
						r.LikeCount++
					}
				})
				a.toast = "点赞失败：" + igErrText(err)
			})
		}
	}()
}

// igToggleSave saves or unsaves a reel, put back if Instagram refused.
func (a *app) igToggleSave(id string) {
	ig := a.ensureIG()
	reel, _, ok := ig.igFindReel(id)
	if !ok {
		return
	}
	on := !reel.Saved
	ig.igEachReel(id, func(r *igsvc.Reel) { r.Saved = on })
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 40*time.Second)
		err := svc.SetSaved(ctx, id, reel.Token, on)
		cancel()
		if err != nil {
			a.post(func() {
				if ig.closed {
					return
				}
				ig.igEachReel(id, func(r *igsvc.Reel) { r.Saved = !on })
				a.toast = "收藏失败：" + igErrText(err)
			})
		}
	}()
}

// igToggleFollow follows or unfollows a reel's author, put back if refused.
func (a *app) igToggleFollow(reel igsvc.Reel) {
	a.igSetFollowed(reel.Author.ID, !reel.Author.Followed)
}

// igToggleFollowUser follows or unfollows the open profile's account.
func (a *app) igToggleFollowUser() {
	ig := a.ensureIG()
	if ig.profile.user.ID == "" {
		return
	}
	a.igSetFollowed(ig.profile.user.ID, !ig.profile.user.Followed)
}

// igSetFollowed follows or unfollows an account, put back if refused.
func (a *app) igSetFollowed(userID string, on bool) {
	ig := a.ensureIG()
	if userID == "" {
		return
	}
	ig.igEachAuthor(userID, func(u *igsvc.Author) { u.Followed = on })
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 20*time.Second)
		err := svc.SetFollowed(ctx, userID, on)
		cancel()
		if err != nil {
			a.post(func() {
				if ig.closed {
					return
				}
				ig.igEachAuthor(userID, func(u *igsvc.Author) { u.Followed = !on })
				a.toast = "关注失败：" + igErrText(err)
			})
		}
	}()
}

// igOpenSearch shows the search page.
func (a *app) igOpenSearch() {
	ig := a.ensureIG()
	a.igReleasePlayer()
	ig.comments = igCommentList{}
	ig.profile = igProfile{}
	ig.search = igSearch{open: true, focus: true}
}

// igRunSearch asks Instagram which accounts match q.
func (a *app) igRunSearch(q string) {
	ig := a.ensureIG()
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	ig.search.query = q
	ig.search.busy, ig.search.err, ig.search.forQ = true, "", q
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 75*time.Second)
		found, err := svc.SearchKeyword(ctx, q)
		cancel()
		a.post(func() {
			if ig.closed || !ig.search.open || ig.search.forQ != q {
				return
			}
			ig.search.busy = false
			if err != nil {
				ig.search.err = igErrText(err)
				return
			}
			ig.search.users = found.Users
			ig.search.posts = found.Posts
			a.igPrefetchCovers(ig, found.Posts)
		})
	}()
}

// igOpenProfile shows an account's page.
func (a *app) igOpenProfile(u igsvc.User) {
	ig := a.ensureIG()
	if u.ID == "" && u.Username == "" {
		return
	}
	a.igReleasePlayer()
	ig.comments = igCommentList{}
	if u.Username == "" {
		return
	}
	ig.search.open = false
	ig.profile.gen++
	gen := ig.profile.gen
	ig.profile = igProfile{user: u, busy: true, gen: gen}
	a.igLoadProfile(gen, u)
}

// igLoadProfile asks for the account's first page of posts.
func (a *app) igLoadProfile(gen int, u igsvc.User) {
	ig := a.ensureIG()
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 60*time.Second)
		p, err := svc.UserProfile(ctx, u.Username)
		cancel()
		a.post(func() {
			if ig.closed || ig.profile.gen != gen {
				return
			}
			ig.profile.busy = false
			if err != nil {
				ig.profile.err = igErrText(err)
				return
			}
			if p.User.ID == "" {
				p.User = u
			}
			ig.profile.user = p.User
			ig.profile.posts = p.Posts
			ig.profile.followers = p.Followers
			ig.profile.following = p.Following
			ig.profile.items, ig.profile.cursor, ig.profile.more = p.Items, p.Cursor, p.More
			a.igPrefetchCovers(ig, p.Items)
			if a.ig == ig && a.mode == modeInstagram {
				a.redraw()
			}
		})
	}()
}

// igLoadProfileMore appends the profile's next page of posts.
func (a *app) igLoadProfileMore() {
	ig := a.ensureIG()
	p := &ig.profile
	if p.user.ID == "" || p.busy || !p.more || p.err != "" {
		return
	}
	p.busy = true
	gen := p.gen
	svc, cursor := ig.svc, p.cursor
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 45*time.Second)
		page, err := svc.ProfileMore(ctx, cursor)
		cancel()
		a.post(func() {
			if ig.closed || ig.profile.gen != gen {
				return
			}
			p := &ig.profile
			p.busy = false
			if err != nil {
				// The mobile feed endpoint may not answer a web session: show
				// what the profile gave and stop asking.
				p.more = false
				a.toast = "加载更多帖子失败：" + igErrText(err)
				return
			}
			seen := make(map[string]bool, len(p.items))
			for _, r := range p.items {
				seen[r.ID] = true
			}
			for _, r := range page.Items {
				if !seen[r.ID] {
					p.items = append(p.items, r)
				}
			}
			p.cursor, p.more = page.Cursor, page.More
			a.igPrefetchCovers(ig, page.Items)
		})
	}()
}

// igBack leaves the player, then the profile, then the search page.
func (a *app) igBack() {
	ig := a.ig
	if ig == nil {
		return
	}
	switch {
	case ig.player != nil:
		a.igReleasePlayer()
	case ig.search.open:
		ig.search = igSearch{}
	case ig.profile.user.ID != "":
		ig.profile = igProfile{}
	}
}

// igOpenComments loads the comments of a reel into the drawer.
func (a *app) igOpenComments(id string) {
	ig := a.ensureIG()
	if ig.comments.open && ig.comments.mediaID == id {
		ig.comments.open = false
		return
	}
	ig.comments = igCommentList{open: true, mediaID: id, busy: true}
	svc := ig.svc
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 45*time.Second)
		page, err := svc.Comments(ctx, id, "")
		cancel()
		a.post(func() {
			c := &ig.comments
			if ig.closed || !c.open || c.mediaID != id {
				return
			}
			c.busy = false
			if err != nil {
				c.err = igErrText(err)
				return
			}
			c.items, c.cursor, c.more = page.Items, page.Cursor, page.More
		})
	}()
}

// igLoadComments appends the drawer's next page.
func (a *app) igLoadComments() {
	ig := a.ensureIG()
	c := &ig.comments
	if !c.open || c.busy || !c.more || c.err != "" {
		return
	}
	c.busy = true
	svc, id, cursor := ig.svc, c.mediaID, c.cursor
	go func() {
		ctx, cancel := context.WithTimeout(ig.baseCtx(), 45*time.Second)
		page, err := svc.Comments(ctx, id, cursor)
		cancel()
		a.post(func() {
			if ig.closed || !c.open || c.mediaID != id {
				return
			}
			c.busy = false
			if err != nil {
				c.err = igErrText(err)
				return
			}
			c.items = append(c.items, page.Items...)
			c.cursor, c.more = page.Cursor, page.More
		})
	}()
}

// igReleasePlayer stops and forgets the reel playing.
func (a *app) igReleasePlayer() {
	if a.ig == nil || a.ig.player == nil {
		return
	}
	ip := a.ig.player
	a.ig.player = nil
	a.ig.comments = igCommentList{}
	ip.close()
}

// igPlaying reports whether a reel is playing in the player page.
func (a *app) igPlaying() bool {
	return a.ig != nil && a.ig.player != nil
}

// igCurrentReel is the reel the player shows.
func (a *app) igCurrentReel() (igsvc.Reel, bool) {
	if a.ig == nil || a.ig.player == nil {
		return igsvc.Reel{}, false
	}
	ip := a.ig.player
	if ip.reel.ID != "" {
		return ip.reel, true
	}
	return igsvc.Reel{}, false
}

// igNote is the player's line about what Instagram is doing.
func igNote(format string, args ...any) string { return fmt.Sprintf(format, args...) }
