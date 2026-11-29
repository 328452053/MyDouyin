package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/media"
	"douyin/internal/yt"
)

const (
	ytDrawerTabComments = 0
	ytDrawerTabChapters = 1
	ytDrawerTabRelated  = 2
)

type ytReplyThread struct {
	open    bool
	items   []yt.Comment
	seen    map[string]bool
	cont    string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
}

type ytCommentFeed struct {
	token   string
	items   []yt.Comment
	seen    map[string]bool
	total   string
	cont    string
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	threads map[string]*ytReplyThread
	list    ui.ListState
}

func newYTCommentFeed() *ytCommentFeed {
	return &ytCommentFeed{
		seen:    map[string]bool{},
		threads: map[string]*ytReplyThread{},
	}
}

func (f *ytCommentFeed) appendUnique(items []yt.Comment) int {
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	added := 0
	for _, it := range items {
		if it.ID != "" {
			if f.seen[it.ID] {
				continue
			}
			f.seen[it.ID] = true
		}
		f.items = append(f.items, it)
		added++
	}
	return added
}

type ytPlayer struct {
	video   yt.Video
	session *yt.WatchSession
	detail  yt.VideoDetail

	wantHeight int // 0 = auto
	curHeight  int
	curFPS     int
	heights    []int

	pl       players
	loading  bool
	status   string
	cancel   context.CancelFunc
	loadGen  int
	errMsg   string
	paused   bool
	resume   time.Duration
	lastAt   time.Duration
	seekTo   time.Duration
	seeking  bool
	finished bool
	dragging bool
	dragAt   float32

	hud          hgStageHUD
	qualityOpen  bool
	speedOpen    bool
	volumeOpen   bool
	subtitleOpen bool

	drawerOpen  bool
	drawerInit  bool
	drawerTab   int
	descOpen    bool
	belowScroll ui.ScrollState

	// Subtitles (original + Chinese translation)
	subtitles    []yt.SubtitleTrack
	activeSubIdx int
	subCues      []yt.SubtitleCue
	subBilingual bool
	subLoading   bool
	subGen       int

	// Interactions
	likeBusy  bool
	subBusy   bool
	laterBusy bool

	// Comments & related
	comments    *ytCommentFeed
	relatedList ui.ListState
	chapList    ui.ListState
}

func (yp *ytPlayer) stageKey() string {
	if yp == nil {
		return ""
	}
	return yp.video.ID
}

func (yp *ytPlayer) duration() time.Duration {
	if yp == nil {
		return 0
	}
	if yp.pl.vp != nil {
		if sp, ok := yp.pl.vp.(*streamPlayer); ok && sp.engine != nil && sp.engine.Duration() > 0 {
			return sp.engine.Duration()
		}
		if cp, ok := yp.pl.vp.(hgClockPlayer); ok && cp.Duration() > 0 {
			return cp.Duration()
		}
	}
	if yp.detail.DurationSec > 0 {
		return time.Duration(yp.detail.DurationSec) * time.Second
	}
	if yp.video.DurationSec > 0 {
		return time.Duration(yp.video.DurationSec) * time.Second
	}
	return 0
}

func (yp *ytPlayer) at() time.Duration {
	if yp == nil {
		return 0
	}
	if yp.pl.vp != nil {
		if yp.pl.live != nil {
			if sp, ok := yp.pl.vp.(*streamPlayer); ok {
				sp.update()
			}
			pos := yp.pl.live.Position()
			if yp.seeking {
				if !yp.pl.live.Seeking() && (pos-yp.seekTo).Abs() < 2*time.Second {
					yp.seeking = false
				} else {
					return yp.seekTo
				}
			}
			if pos > 0 {
				return pos
			}
		} else if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
			if pos := cp.Position(); pos > 0 {
				return pos
			}
		}
	}
	return yp.resume
}

func (yp *ytPlayer) releasePlayer() {
	if yp == nil {
		return
	}
	if yp.cancel != nil {
		yp.cancel()
		yp.cancel = nil
	}
	yp.pl.close()
	yp.pl = players{}
	yp.loading = false
	yp.seeking = false
}

func (yp *ytPlayer) applyVolume(gain float64, muted bool) {
	if yp == nil {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.SetMuted(muted)
		yp.pl.live.SetVolume(gain)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (yp *ytPlayer) applySpeed(speed float64) {
	if yp == nil || speed <= 0 {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.SetSpeed(speed)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.SetSpeed(speed)
	}
}

func (yp *ytPlayer) playMedia(gain float64, muted bool) {
	if yp == nil || yp.pl.vp == nil {
		return
	}
	yp.pl.vp.Play()
	yp.applyVolume(gain, muted)
	if yp.pl.live != nil {
		yp.pl.live.Play()
	}
}

func (yp *ytPlayer) pauseMedia() {
	if yp == nil || yp.pl.vp == nil {
		return
	}
	yp.pl.vp.Pause()
	if yp.pl.live != nil {
		yp.pl.live.Pause()
	}
}

func (yp *ytPlayer) seekMedia(t time.Duration) {
	if yp == nil {
		return
	}
	if yp.pl.live != nil {
		yp.pl.live.Seek(t)
	}
	if cp, ok := yp.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	yp.seekTo = t
	yp.seeking = true
	yp.lastAt = t
	yp.resume = t
	yp.finished = false
}

func (a *app) ytPlaying() bool {
	if a.mode != modeYouTube || a.yt == nil {
		return false
	}
	top := a.yt.top()
	return top != nil && top.kind == ytPagePlayer
}

func (a *app) ytApplyVolume(gain float64, muted bool) {
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.applyVolume(gain, muted)
	}
}

func (a *app) ytApplySpeed(speed float64) {
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.applySpeed(speed)
	}
}

func (a *app) ytStopPlayer() {
	if a.yt != nil && a.yt.player != nil {
		a.yt.player.releasePlayer()
		a.yt.player = nil
	}
	a.mainVideo.hide()
	a.mainVideo.player = nil
}

func (a *app) ytTogglePlay() {
	if a.yt == nil || a.yt.player == nil || a.yt.player.pl.vp == nil {
		return
	}
	yp := a.yt.player
	if yp.paused {
		if yp.finished {
			yp.seekMedia(0)
		}
		yp.paused = false
		yp.playMedia(a.loudness(), a.muted)
	} else {
		yp.paused = true
		yp.pauseMedia()
	}
}

func (a *app) ytSeekRelative(delta time.Duration) {
	if a.yt == nil || a.yt.player == nil || a.yt.player.pl.vp == nil {
		return
	}
	yp := a.yt.player
	dur := yp.duration()
	target := max(0, yp.at()+delta)
	if dur > 0 && target > dur {
		target = dur
	}
	yp.seekMedia(target)
}

func (a *app) ytOpenVideo(v yt.Video) {
	if strings.TrimSpace(v.ID) == "" {
		return
	}
	y := a.ensureYT()
	if y == nil {
		return
	}
	a.ytStopPlayer()

	yp := &ytPlayer{
		video:        v,
		detail:       yt.VideoDetail{Video: v},
		drawerTab:    ytDrawerTabRelated,
		activeSubIdx: -1,
		subBilingual: true,
		comments:     newYTCommentFeed(),
	}
	p := &ytPage{
		kind:  ytPagePlayer,
		title: ytFirstNonEmpty(v.Title, v.ID),
		video: v,
	}
	if top := y.top(); top != nil && top.kind == ytPagePlayer {
		y.stack[len(y.stack)-1] = p
	} else {
		y.stack = append(y.stack, p)
	}
	y.player = yp
	a.ytLoadWatchAndPlay(yp, 0)
}

func (a *app) ytLoadWatchAndPlay(yp *ytPlayer, resume time.Duration) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.video.ID == "" {
		return
	}
	yp.releasePlayer()
	ctx, cancel := context.WithCancel(context.Background())
	yp.cancel = cancel
	yp.loading = true
	yp.status = "正在获取视频信息…"
	yp.loadGen++
	yp.errMsg = ""
	yp.resume = max(0, resume)

	gen := yp.loadGen
	videoID := yp.video.ID
	wantH := yp.wantHeight
	svc := y.svc
	allowAV1 := y.cfg.AllowAV1
	preferH264 := y.cfg.PreferH264 || !allowAV1
	native := a.win != nil && media.NativeAvailable
	openFn := a.openYTStream
	if openFn == nil {
		openFn = a.openHGStreamDefault
	}
	prepFn := a.prepareYTSABR
	if prepFn == nil {
		prepFn = func(c context.Context, s yt.Service, ws *yt.WatchSession) (string, []byte, error) {
			a.ytWeb.a = a
			return a.ytWeb.PrepareSABR(c, s, ws)
		}
	}

	go func() {
		wctx, wcancel := context.WithTimeout(ctx, ytRequestTimeout)
		ws, err := svc.Watch(wctx, videoID)
		wcancel()
		if err != nil {
			a.post(func() {
				if a.yt != y || y.player != yp || yp.loadGen != gen {
					return
				}
				yp.loading = false
				yp.errMsg = "载入失败：" + err.Error()
			})
			return
		}

		// Publish detail, chapters, related videos, and subtitle list immediately while stream prepares.
		a.post(func() {
			if a.yt != y || y.player != yp || yp.loadGen != gen {
				return
			}
			yp.session = ws
			yp.detail = ws.Detail
			if ws.Detail.Title != "" {
				yp.video.Title = ws.Detail.Title
				if top := y.top(); top != nil && top.kind == ytPagePlayer {
					top.title = ws.Detail.Title
				}
			}
			if ws.Detail.Author != "" {
				yp.video.Author = ws.Detail.Author
				yp.video.ChannelID = ws.Detail.ChannelID
				yp.video.AuthorAvatar = ws.Detail.AuthorAvatar
			}
			if ws.Detail.DurationSec > 0 {
				yp.video.DurationSec = ws.Detail.DurationSec
				yp.video.DurationText = ws.Detail.DurationText
			}
			yp.heights = yt.AvailableHeights(ws.Formats, allowAV1)
			yp.subtitles = ws.Subtitles
			yp.status = "正在准备原生播放流…"
			if ws.Detail.CommentsToken != "" {
				yp.comments.token = ws.Detail.CommentsToken
				a.ytLoadComments(yp, true)
			}
			if !a.subtitlesOff && len(ws.Subtitles) > 0 && yp.activeSubIdx < 0 {
				idx := pickYTSubtitleTrack(ws.Subtitles)
				if idx >= 0 {
					a.ytSelectSubtitle(yp, idx)
				}
			}
		})

		if ws.PlayabilityErr != "" {
			a.post(func() {
				if a.yt != y || y.player != yp || yp.loadGen != gen {
					return
				}
				yp.loading = false
				yp.errMsg = "YouTube 提示：" + ws.PlayabilityErr
			})
			return
		}

		var (
			pl     players
			selH   int
			selFPS int
		)
		if ws.IsLive && ws.HLSManifestURL != "" {
			opts := media.StreamOptions{
				Headers: svc.MediaHeaders(),
				Client:  svc.MediaClient(),
			}
			pl, err = openFn(ctx, ws.HLSManifestURL, opts, native)
		} else {
			if ws.ServerABRURL == "" || len(ws.UstreamerConfig) == 0 {
				err = fmt.Errorf("未获取到 SABR 播放流（可能是受 DRM 保护或受限视频，可点击「浏览器打开」）")
			} else {
				vFmt, aFmt := yt.PickFormats(ws.Formats, wantH, preferH264, allowAV1)
				if vFmt == nil {
					err = fmt.Errorf("未找到可硬件解码的视频轨")
				} else {
					selH, selFPS = vFmt.Res(), vFmt.FPS
					var solvedURL string
					var poToken []byte
					solvedURL, poToken, err = prepFn(ctx, svc, ws)
					if err == nil {
						var jsMu sync.Mutex
						curJSURL := ws.PlayerJSURL
						sabrSrc := &media.SABRSource{
							VideoID:         ws.VideoID,
							StreamingURL:    solvedURL,
							UstreamerConfig: ws.UstreamerConfig,
							PoToken:         poToken,
							ClientNameID:    1,
							ClientVersion:   ws.ClientVersion,
							Video:           ytFormatToSABR(*vFmt),
							Duration:        time.Duration(ws.Detail.DurationSec) * time.Second,
							Live:            ws.IsLive,
							OnMintPo: func(mctx context.Context) ([]byte, error) {
								a.ytWeb.a = a
								return a.ytWeb.MintPoToken(mctx, svc, ws.VideoID)
							},
							OnSolveN: func(sctx context.Context, origN string) (string, error) {
								jsMu.Lock()
								jsURL := curJSURL
								jsMu.Unlock()
								if jsURL == "" {
									return origN, nil
								}
								a.ytWeb.a = a
								return a.ytWeb.SolveN(sctx, svc, jsURL, origN)
							},
							OnReload: func(rctx context.Context, _ string) (media.SABRReloadResult, error) {
								nws, rerr := svc.Watch(rctx, ws.VideoID)
								if rerr != nil {
									return media.SABRReloadResult{}, rerr
								}
								nu, np, perr := prepFn(rctx, svc, nws)
								if perr != nil {
									return media.SABRReloadResult{}, perr
								}
								if nws.PlayerJSURL != "" {
									jsMu.Lock()
									curJSURL = nws.PlayerJSURL
									jsMu.Unlock()
								}
								return media.SABRReloadResult{
									StreamingURL:    nu,
									UstreamerConfig: nws.UstreamerConfig,
									PoToken:         np,
								}, nil
							},
						}
						if aFmt != nil {
							at := ytFormatToSABR(*aFmt)
							sabrSrc.Audio = &at
						}
						opts := media.StreamOptions{
							Headers: svc.MediaHeaders(),
							Client:  svc.MediaClient(),
							SABR:    sabrSrc,
						}
						pl, err = openFn(ctx, "", opts, native)
						if errors.Is(err, media.ErrSABRLiveUnsupported) {
							err = errors.New("Windows 版暂不支持播放 YouTube 直播，可点击「浏览器打开」观看")
						}
					}
				}
			}
		}

		a.post(func() {
			if a.yt != y || y.player != yp || yp.loadGen != gen || ctx.Err() != nil {
				pl.close()
				cancel()
				return
			}
			yp.loading = false
			yp.cancel = nil
			cancel()
			if err != nil {
				pl.close()
				yp.errMsg = err.Error()
				return
			}
			yp.pl = pl
			yp.curHeight = selH
			yp.curFPS = selFPS
			yp.errMsg = ""
			yp.finished = false
			speed := a.speed
			if speed <= 0 {
				speed = 1
			}
			yp.applySpeed(speed)
			if resume > 0 {
				yp.seekMedia(resume)
			}
			volumeNow.Store(a.loudness())
			yp.paused = false
			yp.playMedia(a.loudness(), a.muted)
		})
	}()
}

func ytFormatToSABR(f yt.Format) media.SABRTrack {
	return media.SABRTrack{
		Itag:          f.Itag,
		LastModified:  f.LastModified,
		Xtags:         f.Xtags,
		MimeType:      f.MimeType,
		Codecs:        f.Codecs,
		Width:         f.Width,
		Height:        f.Height,
		FPS:           f.FPS,
		Bitrate:       f.Bitrate,
		AudioChannels: f.AudioChannels,
		AudioTrackID:  f.AudioTrackID,
		IsHDR:         f.IsHDR,
		IsDRC:         f.IsDRC,
	}
}

func pickYTSubtitleTrack(tracks []yt.SubtitleTrack) int {
	if len(tracks) == 0 {
		return -1
	}
	// 1. Prefer official Chinese human captions.
	for i, tr := range tracks {
		if !tr.Auto && isChineseSubtitleLang(tr.Lang) {
			return i
		}
	}
	// 2. Prefer English human captions (cleanest to auto-translate).
	for i, tr := range tracks {
		if !tr.Auto && strings.HasPrefix(strings.ToLower(tr.Lang), "en") {
			return i
		}
	}
	// 3. Any human caption track.
	for i, tr := range tracks {
		if !tr.Auto {
			return i
		}
	}
	// 4. First auto-generated track.
	return 0
}

func (a *app) ytSelectSubtitle(yp *ytPlayer, idx int) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil {
		return
	}
	yp.subtitleOpen = false
	if idx < 0 || idx >= len(yp.subtitles) {
		yp.activeSubIdx = -1
		yp.subCues = nil
		yp.subLoading = false
		yp.subGen++
		return
	}
	yp.activeSubIdx = idx
	yp.subCues = nil
	yp.subLoading = true
	yp.subGen++
	gen := yp.subGen
	tr := yp.subtitles[idx]
	svc := y.svc
	wantTrans := !a.subTranslateOff && !isChineseSubtitleLang(tr.Lang)
	targetLang := a.subtitleTranslateTarget()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cues, err := svc.FetchSubtitles(ctx, tr)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || yp.subGen != gen {
				return
			}
			yp.subLoading = false
			if err != nil {
				return
			}
			yp.subCues = cues
		})
		if err != nil || !wantTrans || len(cues) == 0 {
			return
		}
		tctx, tcancel := context.WithTimeout(context.Background(), 45*time.Second)
		translated, terr := svc.TranslateSubtitles(tctx, cues, targetLang)
		tcancel()
		if terr != nil {
			return
		}
		a.post(func() {
			if a.yt != y || y.player != yp || yp.subGen != gen {
				return
			}
			yp.subCues = translated
		})
	}()
}

func (a *app) ytLoadComments(yp *ytPlayer, reset bool) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.comments == nil {
		return
	}
	cf := yp.comments
	tok := cf.cont
	if reset {
		tok = cf.token
		cf.gen++
		cf.items = nil
		cf.seen = map[string]bool{}
		cf.cont = ""
		cf.hasMore = true
		cf.err = ""
	}
	if tok == "" || cf.loading {
		return
	}
	cf.loading = true
	gen := cf.gen
	svc := y.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		page, err := svc.Comments(ctx, tok)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || cf.gen != gen {
				return
			}
			cf.loading = false
			cf.loaded = true
			if err != nil {
				cf.err = err.Error()
				return
			}
			if page.TotalText != "" {
				cf.total = page.TotalText
			}
			added := cf.appendUnique(page.Items)
			cf.cont = page.Continuation
			cf.hasMore = page.HasMore && page.Continuation != "" && added > 0
		})
	}()
}

func (a *app) ytToggleReplies(yp *ytPlayer, cm yt.Comment) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.comments == nil || cm.ReplyToken == "" {
		return
	}
	th := yp.comments.threads[cm.ID]
	if th == nil {
		th = &ytReplyThread{seen: map[string]bool{}, cont: cm.ReplyToken, hasMore: true}
		yp.comments.threads[cm.ID] = th
	}
	th.open = !th.open
	if !th.open || th.loaded || th.loading {
		return
	}
	th.loading = true
	th.gen++
	gen := th.gen
	tok := th.cont
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), ytRequestTimeout)
		page, err := svc.Comments(ctx, tok)
		cancel()
		a.post(func() {
			if a.yt != y || y.player != yp || th.gen != gen {
				return
			}
			th.loading = false
			th.loaded = true
			if err != nil {
				th.err = err.Error()
				return
			}
			for _, it := range page.Items {
				if !th.seen[it.ID] {
					th.seen[it.ID] = true
					th.items = append(th.items, it)
				}
			}
			th.cont = page.Continuation
			th.hasMore = page.HasMore
		})
	}()
}

func (a *app) ytToggleLike(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.likeBusy {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	want := !yp.detail.Liked
	yp.likeBusy = true
	vid := yp.video.ID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.SetLiked(ctx, vid, want)
		cancel()
		a.post(func() {
			yp.likeBusy = false
			if err != nil {
				a.toast = "操作失败：" + err.Error()
				return
			}
			yp.detail.Liked = want
			a.toast = onOff(want, "已点赞", "已取消点赞")
		})
	}()
}

func (a *app) ytToggleSubscribe(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.subBusy || yp.detail.ChannelID == "" {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	want := !yp.detail.Subscribed
	yp.subBusy = true
	cid := yp.detail.ChannelID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.SetSubscribed(ctx, cid, want)
		cancel()
		a.post(func() {
			yp.subBusy = false
			if err != nil {
				a.toast = "订阅操作失败：" + err.Error()
				return
			}
			yp.detail.Subscribed = want
			a.toast = onOff(want, "已订阅频道", "已取消订阅")
		})
	}()
}

func (a *app) ytAddToWatchLater(yp *ytPlayer) {
	y := a.yt
	if y == nil || y.svc == nil || yp == nil || yp.laterBusy {
		return
	}
	if !y.signedIn {
		a.ytOpenLogin()
		return
	}
	yp.laterBusy = true
	vid := yp.video.ID
	svc := y.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		err := svc.AddToWatchLater(ctx, vid)
		cancel()
		a.post(func() {
			yp.laterBusy = false
			if err != nil {
				a.toast = "加入稍后观看失败：" + err.Error()
				return
			}
			a.toast = "已加入稍后观看"
		})
	}()
}

func ytActiveCue(cues []yt.SubtitleCue, at time.Duration) (yt.SubtitleCue, bool) {
	if len(cues) == 0 {
		return yt.SubtitleCue{}, false
	}
	lo, hi := 0, len(cues)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		c := cues[mid]
		if at < c.Start {
			hi = mid - 1
		} else if at > c.End {
			lo = mid + 1
		} else {
			return c, true
		}
	}
	return yt.SubtitleCue{}, false
}

// --- 16:9 YouTube Watch Page UI ---

func (a *app) ytPlayerView(c *ui.Context, y *ytApp, p *ytPage) {
	yp := y.player
	if yp == nil {
		return
	}
	winW, winH := c.Size()
	if !yp.drawerInit {
		yp.drawerOpen = winW >= biliDrawerDefaultMinW
		yp.drawerInit = true
	}

	if a.theater {
		ui.Row(c.Key("yt-player-row")).Grow(1).AlignItems(ui.Stretch).Children(func() {
			a.ytStage(c, y, yp)
			if yp.drawerOpen {
				a.theaterSide(c, "yt-theater-drawer", 360, func() { a.ytDrawer(c, y, yp, 360) })
			}
		})
		return
	}

	inset := biliPageInset(winW)
	sideW := float32(360)
	if winW > 0 && winW < 1200 {
		sideW = 330
	}

	ui.Row(c.Key("yt-player-row")).Grow(1).MinHeight(0).Padding(6, inset, 16, inset).Gap(18).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c.Key("yt-watch-main")).Grow(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			a.ytStage(c, y, yp)
			a.ytWatchBelowStage(c, y, yp, winH)
		})
		if yp.drawerOpen {
			a.ytDrawer(c, y, yp, sideW)
		}
	})
}

func (a *app) ytStage(c *ui.Context, y *ytApp, yp *ytPlayer) {
	radius := float32(10)
	if a.theater && !yp.drawerOpen {
		radius = 0
	}
	box := ui.Box(c.Key("yt-stage")).Grow(1).MinHeight(280).Radius(radius).Clip().Background(ui.RGB(0, 0, 0))
	if nativePlayer(yp.pl.vp) {
		box.Background(ui.Color{})
	}

	box.Children(func() {
		picture := ui.Box(c.Key("yt-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).HandleInput(func(ev ui.InputEvent) bool {
			switch {
			case ev.Kind == ui.InputPointerDown && ev.Button == 0:
				return true
			case ev.Kind == ui.InputPointerUp && !ev.Canceled && ev.Button == 0:
				a.ytTogglePlay()
				return true
			}
			return false
		})

		bounds := box.Bounds()
		now := c.Now()
		px, py, over := box.PointerPosition()
		overBar := over && bounds.H > 0 && py >= bounds.H-72
		overOverlay := over && !a.clear && yp.hud.overlayHovered
		pinned := yp.paused || yp.dragging || yp.loading || yp.errMsg != "" ||
			yp.qualityOpen || yp.speedOpen || yp.volumeOpen || yp.subtitleOpen || overBar || overOverlay
		wantControls, hideIn := yp.hud.want(yp.stageKey(), now, px, py, over, pinned)
		if hideIn > 0 {
			c.After(hideIn)
		}
		alpha := box.AnimateTo("yt-controls-alpha", onOff(wantControls, float32(1), float32(0)), ui.Animation{Duration: 200 * time.Millisecond})
		if !wantControls {
			box.Cursor(ui.CursorNone)
			picture.Cursor(ui.CursorNone)
		}

		picture.Children(func() {
			if yp.pl.vp != nil {
				a.mainVideo.video(c, yp.pl.vp, false, ui.Element{}, radius).Fill().Fit(ui.Contain)
			}
			if !videoPictureReady(yp.pl.vp) && y != nil && y.img != nil && yp.video.Cover != "" {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Background(ui.RGB(0, 0, 0)).PassThrough().Children(func() {
					if bmp := y.img.get(yp.video.Cover); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Contain).PassThrough()
					}
				})
			}
			if yp.paused && yp.pl.vp != nil && yp.errMsg == "" {
				ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
					ui.Icon(c, iconPlay).Size(60, 60).TextColor(white).Opacity(0.85)
				})
			}
		})

		at := yp.at()
		dur := yp.duration()
		if yp.pl.vp != nil && !yp.paused {
			yp.lastAt = at
			yp.resume = at
			if dur > 0 && at >= dur-500*time.Millisecond && !yp.seeking {
				yp.finished = true
				yp.paused = true
				yp.pauseMedia()
			}
		}

		// Native bilingual / Chinese subtitle overlay above HUD.
		if !a.clear && !a.subtitlesOff && yp.activeSubIdx >= 0 && len(yp.subCues) > 0 {
			if cue, ok := ytActiveCue(yp.subCues, at); ok {
				bottomOffset := float32(20)
				if alpha > 0.05 {
					bottomOffset = 74
				}
				ui.Column(c.Key("yt-sub-overlay")).Absolute().Left(32).Right(32).Bottom(bottomOffset).
					AlignItems(ui.Center).PassThrough().ZIndex(12).Children(func() {
					ui.Column(c).Padding(6, 14).Gap(3).Radius(8).AlignItems(ui.Center).
						Background(ui.RGBA(0, 0, 0, 0.72)).PassThrough().Children(func() {
						if cue.Translated != "" && cue.Translated != cue.Text {
							ui.Text(c, cue.Translated).FontSize(16).FontWeight(600).TextColor(white)
							if yp.subBilingual {
								ui.Text(c, cue.Text).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.78))
							}
						} else {
							ui.Text(c, cue.Text).FontSize(15.5).FontWeight(500).TextColor(white)
						}
					})
				})
			}
		}

		// Loading / Error overlay.
		if yp.loading {
			ui.Column(c.Key("yt-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).
				Background(ui.RGBA(0, 0, 0, 0.45)).ZIndex(14).Children(func() {
				ui.Text(c, ytFirstNonEmpty(yp.status, "正在载入…")).FontSize(13.5).FontWeight(500).TextColor(white)
			})
		} else if yp.errMsg != "" {
			ui.Column(c.Key("yt-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(12).PaddingX(24).
				Background(ui.RGBA(0, 0, 0, 0.72)).ZIndex(14).Children(func() {
				ui.Text(c, yp.errMsg).FontSize(13.5).TextColor(white).MaxLines(4)
				ui.Row(c).Gap(10).Children(func() {
					if ui.Button(c.Key("yt-retry"), "重试").Clicked() {
						a.ytLoadWatchAndPlay(yp, yp.resume)
					}
					if ui.Button(c.Key("yt-open-ext"), "在浏览器打开").Clicked() {
						u := "https://www.youtube.com/watch?v=" + yp.video.ID
						go func() { _ = openExternalBrowser(u) }()
					}
				})
			})
		}

		// Bottom playback HUD + Popovers.
		if alpha > 0.01 && !a.clear {
			if a.theater {
				padL, padR := a.windowButtonsInset(c, 12)
				ui.Row(c.Key("yt-theater-top")).Absolute().Top(12).Left(padL).Right(padR).Gap(8).AlignItems(ui.Center).
					Opacity(alpha).ZIndex(16).Children(func() {
					if iconButton(c.Key("yt-theater-back"), iconBack, 18, white, "退出剧场模式").Clicked() {
						a.toggleTheater()
					}
					ui.Text(c, ytFirstNonEmpty(yp.detail.Title, yp.video.Title)).FontSize(14).FontWeight(600).TextColor(white).SingleLine().MaxWidth(480).Shrink(1).MinWidth(0)
				})
			}
			a.ytControlsBar(c, yp, at, dur, alpha)
		}
		yp.hud.overlayHovered = a.ytStagePopovers(c, yp)
	})
}

func (a *app) ytControlsBar(c *ui.Context, yp *ytPlayer, at, dur time.Duration, alpha float32) {
	ui.Column(c.Key("yt-hud")).Absolute().Left(0).Right(0).Bottom(0).Padding(22, 14, 10, 14).Gap(6).
		Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.82), 180).Opacity(alpha).ZIndex(16).Children(func() {
		// Scrubber bar with chapter markers.
		frac := float32(0)
		if yp.dragging {
			frac = yp.dragAt
		} else if dur > 0 {
			frac = float32(min(1, max(0, float64(at)/float64(dur))))
		}
		bar := ui.Box(c.Key("yt-scrub")).FillWidth().Height(14).Cursor(ui.CursorPointer)
		bar.HandleInput(func(ev ui.InputEvent) bool {
			r := bar.Bounds()
			if r.W <= 0 || dur <= 0 {
				return false
			}
			f := min(1, max(0, ev.X/r.W))
			switch ev.Kind {
			case ui.InputPointerDown:
				if ev.Button == 0 {
					yp.dragging = true
					yp.dragAt = f
					return true
				}
			case ui.InputPointerMove:
				if yp.dragging {
					yp.dragAt = f
					return true
				}
			case ui.InputPointerUp:
				if yp.dragging {
					yp.dragging = false
					if !ev.Canceled {
						yp.seekMedia(time.Duration(float64(dur) * float64(f)))
					}
					return true
				}
			}
			return false
		})
		bar.Children(func() {
			ui.Box(c).Absolute().Left(0).Right(0).Top(5).Height(4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.25))
			w := bar.Bounds().W
			if w > 0 {
				fillW := w * frac
				ui.Box(c).Absolute().Left(0).Top(5).Width(fillW).Height(4).Radius(2).Background(pal.accent)
				// Chapter divider ticks.
				if dur > 0 && len(yp.detail.Chapters) > 1 {
					totalSec := dur.Seconds()
					for _, ch := range yp.detail.Chapters {
						if ch.StartSec <= 0 || float64(ch.StartSec) >= totalSec {
							continue
						}
						tx := float32(float64(ch.StartSec)/totalSec) * w
						ui.Box(c).Absolute().Left(tx).Top(4).Width(2).Height(6).Background(ui.RGBA(0, 0, 0, 0.65))
					}
				}
				ui.Box(c).Absolute().Left(max(0, fillW-6)).Top(1).Size(12, 12).Radius(6).Background(white)
			}
		})

		// Controls row.
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			playIcon := onOff(yp.paused, iconPlay, iconPause)
			if iconButton(c.Key("yt-play-btn"), playIcon, 18, white, "播放/暂停").Clicked() {
				a.ytTogglePlay()
			}
			ui.Text(c, fmt.Sprintf("%s / %s", formatClock(at), formatClock(dur))).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.9)).SingleLine()
			if len(yp.detail.Chapters) > 0 {
				if curCh := ytCurrentChapter(yp.detail.Chapters, int(at.Seconds())); curCh != "" {
					ui.Text(c, "· "+curCh).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine().MaxWidth(240)
				}
			}
			ui.Spacer(c)

			// Subtitles button.
			if len(yp.subtitles) > 0 {
				subLbl := "字幕"
				if yp.activeSubIdx >= 0 && yp.activeSubIdx < len(yp.subtitles) {
					subLbl = "CC " + yp.subtitles[yp.activeSubIdx].Lang
				}
				if ytHudPill(c, "yt-sub-btn", subLbl, yp.activeSubIdx >= 0 && !a.subtitlesOff) {
					yp.subtitleOpen = !yp.subtitleOpen
					yp.qualityOpen, yp.speedOpen, yp.volumeOpen = false, false, false
				}
			}

			// Quality button.
			qLbl := yt.QualityLabel(yp.curHeight, yp.curFPS)
			if ytHudPill(c, "yt-q-btn", qLbl, yp.qualityOpen) {
				yp.qualityOpen = !yp.qualityOpen
				yp.speedOpen, yp.volumeOpen, yp.subtitleOpen = false, false, false
			}

			// Speed button.
			sp := a.playSpeed()
			sLbl := "倍速"
			if math.Abs(sp-1) > 0.01 {
				sLbl = fmt.Sprintf("%.2gx", sp)
			}
			if ytHudPill(c, "yt-sp-btn", sLbl, yp.speedOpen) {
				yp.speedOpen = !yp.speedOpen
				yp.qualityOpen, yp.volumeOpen, yp.subtitleOpen = false, false, false
			}

			// Volume button.
			volIcon := onOff(a.muted || a.volume <= 0.01, iconMuted, iconVolume)
			if iconButton(c.Key("yt-vol-btn"), volIcon, 17, white, "音量").Clicked() {
				yp.volumeOpen = !yp.volumeOpen
				yp.qualityOpen, yp.speedOpen, yp.subtitleOpen = false, false, false
			}

			// Theater / Fullscreen buttons.
			if ytHudPill(c, "yt-theater-btn", onOff(a.theater, "退出剧场", "剧场"), a.theater) {
				a.toggleTheater()
			}
			if iconButton(c.Key("yt-fs-btn"), onOff(a.fullScreen(), iconShrink, iconExpand), 16, white, "全屏").Clicked() {
				a.setFullScreen(!a.fullScreen())
			}
		})
	})
}

func ytHudPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(26).PaddingX(9).Radius(6).Center().FocusRing(false).Label(label)
	bg := ui.RGBA(255, 255, 255, 0.12)
	if active {
		bg = pal.accent.Alpha(0.85)
	} else if btn.Hovered() {
		bg = ui.RGBA(255, 255, 255, 0.22)
	}
	btn.Background(bg).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(white).SingleLine()
	})
	return btn.Clicked()
}

func ytCurrentChapter(chaps []yt.Chapter, sec int) string {
	cur := ""
	for _, ch := range chaps {
		if ch.StartSec <= sec {
			cur = ch.Title
		} else {
			break
		}
	}
	return cur
}

func (a *app) ytStagePopovers(c *ui.Context, yp *ytPlayer) bool {
	hovered := false
	if yp.qualityOpen {
		pop := ui.Column(c.Key("yt-q-pop")).Absolute().Right(120).Bottom(62).Width(120).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			addOpt := func(h int, lbl string) {
				on := (h == 0 && yp.wantHeight == 0) || (h > 0 && yp.wantHeight == h)
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("ytq:%d", h))).Height(28).PaddingX(10).Radius(6).
					Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(lbl)
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, lbl).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, white)).SingleLine()
				})
				if btn.Clicked() {
					yp.qualityOpen = false
					if yp.wantHeight != h {
						yp.wantHeight = h
						a.ytLoadWatchAndPlay(yp, yp.at())
					}
				}
			}
			addOpt(0, "自动")
			for _, h := range yp.heights {
				addOpt(h, yt.QualityLabel(h, 0))
			}
		})
	}
	if yp.speedOpen {
		pop := ui.Column(c.Key("yt-sp-pop")).Absolute().Right(80).Bottom(62).Width(92).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			for _, sp := range speeds {
				on := math.Abs(a.playSpeed()-sp) < 0.01
				lbl := fmt.Sprintf("%.2gx", sp)
				btn := ui.ButtonBase(c.Key("ytsp:"+lbl)).Height(28).PaddingX(10).Radius(6).Center().FocusRing(false).Label(lbl)
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, lbl).FontSize(12.5).FontWeight(onOff(on, 600, 400)).TextColor(onOff(on, pal.accent, white))
				})
				if btn.Clicked() {
					yp.speedOpen = false
					a.setSpeed(sp)
				}
			}
		})
	}
	if yp.subtitleOpen {
		pop := ui.Column(c.Key("yt-sub-pop")).Absolute().Right(170).Bottom(62).Width(210).Padding(6).Gap(3).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			// Off option + bilingual toggle
			offBtn := ui.ButtonBase(c.Key("ytsub:off")).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label("关闭字幕")
			if yp.activeSubIdx < 0 {
				offBtn.Background(pal.accent.Alpha(0.25))
			} else if offBtn.Hovered() {
				offBtn.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			offBtn.Children(func() {
				ui.Text(c, "关闭字幕").FontSize(12.5).TextColor(onOff(yp.activeSubIdx < 0, pal.accent, white))
			})
			if offBtn.Clicked() {
				a.ytSelectSubtitle(yp, -1)
			}

			biBtn := ui.ButtonBase(c.Key("ytsub:bi")).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label("双语显示")
			if biBtn.Hovered() {
				biBtn.Background(ui.RGBA(255, 255, 255, 0.10))
			}
			biBtn.Children(func() {
				ui.Text(c, onOff(yp.subBilingual, "✓ 中英双语字幕", "  仅显示译文")).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.85))
			})
			if biBtn.Clicked() {
				yp.subBilingual = !yp.subBilingual
			}

			ui.Box(c).FillWidth().Height(1).Background(ui.RGBA(255, 255, 255, 0.12))
			for i, tr := range yp.subtitles[:min(10, len(yp.subtitles))] {
				on := yp.activeSubIdx == i
				lbl := tr.Name
				if tr.Auto {
					lbl += " (自动)"
				}
				btn := ui.ButtonBase(c.Key(fmt.Sprintf("ytsub:%d", i))).Height(28).PaddingX(10).Radius(6).Justify(ui.Start).AlignItems(ui.Center).FocusRing(false).Label(lbl)
				if on {
					btn.Background(pal.accent.Alpha(0.25))
				} else if btn.Hovered() {
					btn.Background(ui.RGBA(255, 255, 255, 0.10))
				}
				btn.Children(func() {
					ui.Text(c, lbl).FontSize(12).TextColor(onOff(on, pal.accent, white)).SingleLine()
				})
				if btn.Clicked() {
					a.ytSelectSubtitle(yp, i)
				}
			}
		})
	}
	if yp.volumeOpen {
		pop := ui.Column(c.Key("yt-vol-pop")).Absolute().Right(52).Bottom(62).Width(144).Padding(10).Gap(8).Radius(10).
			Background(ui.RGBA(20, 22, 28, 0.94)).Border(1, ui.RGBA(255, 255, 255, 0.12)).ZIndex(24)
		if pop.Hovered() {
			hovered = true
		}
		pop.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("音量 %d%%", int(math.Round(a.loudness()*100)))).FontSize(12).TextColor(white).Grow(1)
				if ui.Button(c.Key("yt-mute-toggle"), onOff(a.muted, "取消静音", "静音")).Clicked() {
					if a.volume == 0 && a.muted {
						a.volume = 0.5
					}
					a.setVolume(a.volume, !a.muted)
				}
			})
			vol := a.volume
			if a.muted {
				vol = 0
			}
			const knob, track = 12, 4
			sl := ui.SliderBase(c.Key("yt-vol-slider"), &vol, 0, 1).FillWidth().Height(knob+8).PaddingX(knob/2).Step(0.01).
				FocusRing(false).Label("音量大小")
			if sl.Changed() {
				a.setVolume(vol, vol <= 0.001)
			}
			sl.Draw(func(p *ui.Painter, r ui.Rect) {
				left, right := r.X+knob/2, r.X+r.W-knob/2
				y := r.Y + (r.H-track)/2
				x := left + (right-left)*float32(vol)
				p.Fill(ui.Rect{X: left - track/2, Y: y, W: right - left + track, H: track}, ui.RGBA(255, 255, 255, 0.22), track/2)
				p.Fill(ui.Rect{X: left - track/2, Y: y, W: x - left + track/2, H: track}, pal.accent, track/2)
				p.Fill(ui.Rect{X: x - knob/2, Y: r.Y + (r.H-knob)/2, W: knob, H: knob}, white, knob/2)
			})
		})
	}
	return hovered
}

func ytBelowStageMaxHeight(winH float32, descOpen bool) float32 {
	if winH <= 0 {
		if descOpen {
			return 320
		}
		return 220
	}
	avail := max(float32(360), winH-76)
	if descOpen {
		return min(float32(400), max(float32(220), avail*0.45))
	}
	return min(float32(260), max(float32(170), avail*0.34))
}

func (a *app) ytWatchBelowStage(c *ui.Context, y *ytApp, yp *ytPlayer, winH float32) {
	maxH := ytBelowStageMaxHeight(winH, yp.descOpen)
	ui.Scroll(c.Key("yt-below-stage:"+yp.video.ID)).MaxHeight(maxH).Shrink(0).FillWidth().
		AlignItems(ui.Stretch).Padding(12, barGutter+2, 8, 2).Gap(10).TrackScroll(&yp.belowScroll).Children(func() {
		ui.Text(c, ytFirstNonEmpty(yp.detail.Title, yp.video.Title, yp.video.ID)).FontSize(18).FontWeight(700).TextColor(pal.strong).MaxLines(2)

		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			// Channel button
			chBtn := ui.ButtonBase(c.Key("yt-watch-ch")).Row().Gap(8).AlignItems(ui.Center).FocusRing(false).Label("频道主页")
			chBtn.Children(func() {
				a.ytAvatar(c, y, yp.detail.AuthorAvatar, yp.detail.Author, 34)
				ui.Column(c).Gap(1).Children(func() {
					ui.Text(c, ytFirstNonEmpty(yp.detail.Author, "YouTube 频道")).FontSize(13.5).FontWeight(600).
						TextColor(onOff(chBtn.Hovered(), pal.accent, pal.strong)).SingleLine()
					if yp.detail.SubCountText != "" {
						ui.Text(c, yp.detail.SubCountText).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
				})
			})
			if chBtn.Clicked() && yp.detail.ChannelID != "" {
				a.ytOpenChannel(yp.detail.ChannelID, yp.detail.Author, yp.detail.AuthorAvatar)
			}

			// Subscribe pill
			if yp.detail.ChannelID != "" {
				subLbl := onOff(yp.detail.Subscribed, "已订阅", "订阅")
				subBtn := ui.ButtonBase(c.Key("yt-sub-action")).Height(32).PaddingX(14).Radius(16).Center().FocusRing(false).Label(subLbl)
				if yp.detail.Subscribed {
					subBtn.Background(pal.pillBg).Border(1, pal.pillBorder)
				} else {
					subBtn.Background(onOff(subBtn.Hovered(), pal.accent.Alpha(0.88), pal.accent))
				}
				subBtn.Children(func() {
					ui.Text(c, subLbl).FontSize(12.5).FontWeight(600).TextColor(onOff(yp.detail.Subscribed, pal.text, white)).SingleLine()
				})
				if subBtn.Clicked() {
					a.ytToggleSubscribe(yp)
				}
			}

			ui.Spacer(c)

			// Like / Watch Later / Browser / Sidebar buttons
			likeLbl := "赞"
			if yp.detail.LikesText != "" {
				likeLbl = "赞 " + yp.detail.LikesText
			}
			if a.ytActionPill(c, "yt-like-btn", likeLbl, yp.detail.Liked) {
				a.ytToggleLike(yp)
			}
			if a.ytActionPill(c, "yt-wl-btn", "稍后观看", false) {
				a.ytAddToWatchLater(yp)
			}
			if a.ytActionPill(c, "yt-ext-btn", "浏览器打开", false) {
				u := "https://www.youtube.com/watch?v=" + yp.video.ID
				go func() { _ = openExternalBrowser(u) }()
			}
			if !yp.drawerOpen {
				if a.ytActionPill(c, "yt-open-drawer", "展开侧栏", false) {
					yp.drawerOpen = true
				}
			}
		})

		// Collapsible description card (scrollable within yt-below-stage when expanded)
		metaParts := []string{}
		if yp.detail.ViewText != "" {
			metaParts = append(metaParts, yp.detail.ViewText)
		}
		if yp.detail.PublishText != "" {
			metaParts = append(metaParts, yp.detail.PublishText)
		}
		desc := strings.TrimSpace(yp.detail.FullDescription)
		if len(metaParts) > 0 || desc != "" {
			hasMoreDesc := strings.Count(desc, "\n") >= 2 || len([]rune(desc)) > 90
			if !yp.descOpen {
				btn := ui.ButtonBase(c.Key("yt-desc-card")).Column().FillWidth().Padding(10, 12).Gap(4).Radius(10).
					AlignItems(ui.Stretch).FocusRing(false).Background(pal.pillBg).Label("视频简介")
				btn.Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if len(metaParts) > 0 {
							ui.Text(c, strings.Join(metaParts, " · ")).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						} else {
							ui.Spacer(c)
						}
						if hasMoreDesc {
							ui.Text(c, "展开全部").FontSize(11.5).FontWeight(500).TextColor(onOff(btn.Hovered(), pal.accent, pal.muted)).SingleLine()
						}
					})
					if desc != "" {
						ui.Text(c, desc).FontSize(12.5).TextColor(pal.muted).MaxLines(2)
					}
				})
				if btn.Clicked() {
					yp.descOpen = true
				}
			} else {
				ui.Column(c.Key("yt-desc-card-open")).FillWidth().Padding(10, 12).Gap(6).Radius(10).
					AlignItems(ui.Stretch).Background(pal.pillBg).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if len(metaParts) > 0 {
							ui.Text(c, strings.Join(metaParts, " · ")).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
						} else {
							ui.Spacer(c)
						}
						collapseTop := ui.ButtonBase(c.Key("yt-desc-collapse-top")).Padding(2, 8).Radius(6).FocusRing(false).Label("收起简介")
						collapseTop.Background(onOff(collapseTop.Hovered(), pal.pillHoverBg, ui.Transparent)).Children(func() {
							ui.Text(c, "收起").FontSize(12).FontWeight(600).TextColor(pal.accent).SingleLine()
						})
						if collapseTop.Clicked() {
							yp.descOpen = false
							yp.belowScroll.Y = 0
						}
					})
					if desc != "" {
						ui.Text(c, desc).FontSize(12.5).TextColor(pal.muted)
					}
					if hasMoreDesc {
						ui.Row(c).Justify(ui.End).Padding(2, 0, 0, 0).Children(func() {
							collapseBot := ui.ButtonBase(c.Key("yt-desc-collapse-bottom")).Padding(3, 10).Radius(6).FocusRing(false).Label("收起简介")
							collapseBot.Background(onOff(collapseBot.Hovered(), pal.pillHoverBg, pal.hover)).Children(func() {
								ui.Text(c, "收起简介").FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
							})
							if collapseBot.Clicked() {
								yp.descOpen = false
								yp.belowScroll.Y = 0
							}
						})
					}
				})
			}
		}
	})
}

func (a *app) ytActionPill(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(32).PaddingX(12).Radius(16).Center().FocusRing(false).Label(label)
	if active {
		btn.Background(pal.accent.Alpha(0.16)).Border(1, pal.accent.Alpha(0.45))
	} else {
		btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(12.5).FontWeight(500).TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
	})
	return btn.Clicked()
}

func (a *app) ytDrawer(c *ui.Context, y *ytApp, yp *ytPlayer, width float32) {
	ui.Column(c.Key("yt-drawer")).Width(width).MinHeight(0).Radius(10).Clip().
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		// Tabs header
		ui.Row(c.Key("yt-drawer-tabs")).Height(42).PaddingX(12).Gap(14).AlignItems(ui.Center).
			Border(0, pal.hairline).Children(func() {
			if a.ytDrawerTabBtn(c, "yt-tab-rel", "推荐", yp.drawerTab == ytDrawerTabRelated) {
				yp.drawerTab = ytDrawerTabRelated
			}
			cmLbl := "评论"
			if yp.comments != nil && yp.comments.total != "" {
				cmLbl = "评论 " + yp.comments.total
			}
			if a.ytDrawerTabBtn(c, "yt-tab-cm", cmLbl, yp.drawerTab == ytDrawerTabComments) {
				yp.drawerTab = ytDrawerTabComments
				if yp.comments != nil && !yp.comments.loaded && !yp.comments.loading && yp.comments.token != "" {
					a.ytLoadComments(yp, true)
				}
			}
			if len(yp.detail.Chapters) > 0 {
				if a.ytDrawerTabBtn(c, "yt-tab-ch", fmt.Sprintf("章节 %d", len(yp.detail.Chapters)), yp.drawerTab == ytDrawerTabChapters) {
					yp.drawerTab = ytDrawerTabChapters
				}
			}
			ui.Spacer(c)
			if iconButton(c.Key("yt-close-drawer"), iconClose, 13, pal.muted, "收起侧栏").Clicked() {
				yp.drawerOpen = false
			}
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)

		switch yp.drawerTab {
		case ytDrawerTabComments:
			a.ytDrawerComments(c, y, yp)
		case ytDrawerTabChapters:
			a.ytDrawerChapters(c, yp)
		default:
			a.ytDrawerRelated(c, y, yp)
		}
	})
}

func (a *app) ytDrawerTabBtn(c *ui.Context, key, label string, active bool) bool {
	btn := ui.ButtonBase(c.Key(key)).Height(36).PaddingX(4).Center().FocusRing(false).Label(label)
	btn.Children(func() {
		ui.Text(c, label).FontSize(13).FontWeight(onOff(active, 700, 500)).
			TextColor(onOff(active, pal.accent, pal.muted)).SingleLine()
	})
	return btn.Clicked()
}

func (a *app) ytDrawerRelated(c *ui.Context, y *ytApp, yp *ytPlayer) {
	items := yp.detail.Related
	if len(items) == 0 {
		ui.Column(c).Grow(1).Center().Children(func() {
			ui.Text(c, "暂无相关推荐").FontSize(12.5).TextColor(pal.faint)
		})
		return
	}
	yp.relatedList.KeepOffset = true
	ui.List(c.Key("yt-rel-list"), &yp.relatedList, len(items), func(i int) {
		v := items[i]
		row := ui.ButtonBase(c.Key("ytrel:"+v.ID)).Row().FillWidth().Padding(8, 10).Gap(10).
			AlignItems(ui.Start).FocusRing(false).Label(v.Title)
		if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			ui.Box(c).Size(128, 72).Radius(6).Clip().Background(pal.well).Shrink(0).Children(func() {
				if y.img != nil && v.Cover != "" {
					if bmp := y.img.getSized(v.Cover, 256); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					}
				}
				if v.DurationText != "" {
					ui.Box(c).Absolute().Right(4).Bottom(4).Padding(1, 4).Radius(4).Background(ui.RGBA(0, 0, 0, 0.78)).Children(func() {
						ui.Text(c, v.DurationText).FontSize(10).FontWeight(600).TextColor(white)
					})
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
				ui.Text(c, v.Title).FontSize(12.5).FontWeight(500).TextColor(pal.text).MaxLines(2)
				ui.Text(c, v.Author).FontSize(11.5).TextColor(pal.faint).SingleLine()
				if v.ViewText != "" {
					ui.Text(c, v.ViewText).FontSize(11).TextColor(pal.faint).SingleLine()
				}
			})
		})
		if row.Clicked() {
			a.ytOpenVideo(v)
		}
	}).Grow(1)
}

func (a *app) ytDrawerChapters(c *ui.Context, yp *ytPlayer) {
	chaps := yp.detail.Chapters
	curSec := int(yp.at().Seconds())
	yp.chapList.KeepOffset = true
	ui.List(c.Key("yt-chap-list"), &yp.chapList, len(chaps), func(i int) {
		ch := chaps[i]
		nextStart := math.MaxInt
		if i+1 < len(chaps) {
			nextStart = chaps[i+1].StartSec
		}
		active := curSec >= ch.StartSec && curSec < nextStart
		row := ui.ButtonBase(c.Key(fmt.Sprintf("ytch:%d", i))).Row().FillWidth().Padding(9, 12).Gap(10).
			AlignItems(ui.Center).FocusRing(false).Label(ch.Title)
		if active {
			row.Background(pal.accent.Alpha(0.14))
		} else if row.Hovered() {
			row.Background(pal.hover)
		}
		row.Children(func() {
			ui.Text(c, formatClock(time.Duration(ch.StartSec)*time.Second)).FontSize(12).FontWeight(600).
				TextColor(onOff(active, pal.accent, pal.muted)).Width(50).SingleLine()
			ui.Text(c, ch.Title).FontSize(12.5).FontWeight(onOff(active, 600, 400)).
				TextColor(onOff(active, pal.accent, pal.text)).Grow(1).MaxLines(2)
		})
		if row.Clicked() {
			yp.seekMedia(time.Duration(ch.StartSec) * time.Second)
		}
	}).Grow(1)
}

func (a *app) ytDrawerComments(c *ui.Context, y *ytApp, yp *ytPlayer) {
	cf := yp.comments
	if cf == nil {
		return
	}
	n := len(cf.items)
	cf.list.KeepOffset = true
	ui.List(c.Key("yt-cm-list"), &cf.list, n+1, func(i int) {
		if i >= n-2 && cf.hasMore && !cf.loading && cf.err == "" && cf.cont != "" {
			a.ytLoadComments(yp, false)
		}
		if i == n {
			ui.Column(c.Key("yt-cm-foot")).Padding(14, 12).AlignItems(ui.Center).Children(func() {
				switch {
				case cf.err != "":
					ui.Text(c, cf.err).FontSize(12).TextColor(pal.faint)
				case cf.loading:
					ui.Text(c, "载入评论中…").FontSize(12).TextColor(pal.faint)
				case n == 0:
					ui.Text(c, "暂无评论").FontSize(12).TextColor(pal.faint)
				case !cf.hasMore:
					ui.Text(c, "没有更多评论了").FontSize(11.5).TextColor(pal.faint)
				}
			})
			return
		}
		cm := cf.items[i]
		ui.Column(c.Key("ytcm:"+cm.ID)).Padding(10, 12).Gap(6).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Start).Children(func() {
				a.ytAvatar(c, y, cm.Avatar, cm.Author, 28)
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, cm.Author).FontSize(12).FontWeight(600).TextColor(pal.text).SingleLine()
						if cm.TimeText != "" {
							ui.Text(c, cm.TimeText).FontSize(11).TextColor(pal.faint).SingleLine()
						}
					})
					ui.Text(c, cm.Text).FontSize(12.5).TextColor(pal.text)
					ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
						if cm.Likes != "" && cm.Likes != "0" {
							ui.Text(c, "👍 "+cm.Likes).FontSize(11).TextColor(pal.faint)
						}
						if cm.ReplyToken != "" {
							th := cf.threads[cm.ID]
							open := th != nil && th.open
							lbl := fmt.Sprintf("查看回复 (%d)", max(1, cm.ReplyCount))
							if open {
								lbl = "收起回复"
							}
							rbtn := ui.ButtonBase(c.Key("ytrep:"+cm.ID)).Padding(2, 6).Radius(4).FocusRing(false).Label(lbl)
							rbtn.Children(func() {
								ui.Text(c, lbl).FontSize(11.5).FontWeight(500).TextColor(pal.accent)
							})
							if rbtn.Clicked() {
								a.ytToggleReplies(yp, cm)
							}
						}
					})
					if th := cf.threads[cm.ID]; th != nil && th.open {
						ui.Column(c).Padding(6, 0, 2, 10).Gap(6).Children(func() {
							if th.loading {
								ui.Text(c, "载入回复中…").FontSize(11.5).TextColor(pal.faint)
							}
							for _, rep := range th.items {
								ui.Column(c.Key("ytri:"+rep.ID)).Gap(2).Children(func() {
									ui.Row(c).Gap(6).Children(func() {
										ui.Text(c, rep.Author).FontSize(11.5).FontWeight(600).TextColor(pal.muted).SingleLine()
										ui.Text(c, rep.TimeText).FontSize(10.5).TextColor(pal.faint).SingleLine()
									})
									ui.Text(c, rep.Text).FontSize(12).TextColor(pal.text)
								})
							}
						})
					}
				})
			})
			ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
		})
	}).Grow(1)
}

func formatClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

func ytSupportsAV1Hardware() bool {
	// Conservative default: keep H.264/AVC baseline across platforms; future
	// enhancement can probe VTIsHardwareDecodeSupported('av01') on M3+ macOS.
	return runtime.GOOS == ""
}
