package app

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/media"

	igsvc "douyin/internal/ig"
)

// igPlayer is the reel MyInstagram plays, and the stream it plays it from.
type igPlayer struct {
	reel    igsvc.Reel
	idx     int
	pl      players
	loading bool
	paused  bool
	err     string
	gen     int
	cancel  context.CancelFunc
	lastAt  time.Duration
	advance bool // this reel already went on to the next
	wheelAt time.Time
}

// igPlayAt opens the playlist item at idx in the player page.
func (a *app) igPlayAt(idx int) {
	ig := a.ensureIG()
	list := ig.igPlaylist()
	if idx < 0 || idx >= len(list) {
		return
	}
	a.igReleasePlayer()
	ip := &igPlayer{reel: list[idx], idx: idx}
	ig.player = ip
	a.igLoadReel(ip)
}

// igStep plays the reel d before (or after) the one showing.
func (a *app) igStep(d int) {
	ig := a.ensureIG()
	if ig.player == nil {
		return
	}
	idx := ig.player.idx + d
	if idx < 0 {
		return
	}
	if idx >= len(ig.igPlaylist()) {
		if ig.profile.user.ID != "" {
			a.igLoadProfileMore()
		} else if ig.more && !ig.busy {
			a.igLoadMore()
		}
		a.indicate("Instagram", "已经是最后一条")
		return
	}
	a.igPlayAt(idx)
}

// igLoadReel opens reel's stream, replacing whatever the player had.
func (a *app) igLoadReel(ip *igPlayer) {
	ig := a.ensureIG()
	if ip.cancel != nil {
		ip.cancel()
		ip.cancel = nil
	}
	ip.loading = true
	ip.err = ""
	ip.paused = false
	ip.advance = false
	ip.lastAt = 0
	ip.pl.close()
	ip.pl = players{}
	if ip.reel.VideoURL == "" {
		// A photo post: there is no stream, the still is drawn by the view.
		ip.loading = false
		return
	}
	ip.gen++
	gen := ip.gen
	ctx, cancel := context.WithCancel(context.Background())
	ip.cancel = cancel
	svc := ig.svc
	native := a.win != nil && media.NativeAvailable
	reel := ip.reel
	opts := media.StreamOptions{Headers: svc.MediaHeaders(), Client: svc.MediaClient()}
	open := a.openHGStreamDefault

	go func() {
		pl, err := open(ctx, reel.VideoURL, opts, native)
		a.post(func() {
			if a.ig != ig || ig.player != ip || ip.gen != gen || ctx.Err() != nil {
				pl.close()
				return
			}
			ip.loading = false
			if err != nil {
				ip.err = "视频加载失败：" + err.Error()
				return
			}
			ip.pl = pl
			if a.pauseOnOpen()() {
				ip.paused = true
				ip.pauseMedia()
			} else {
				ip.playMedia(a.sound(modeInstagram))
			}
			a.redraw()
		})
	}()
}

func (ip *igPlayer) close() {
	if ip.cancel != nil {
		ip.cancel()
		ip.cancel = nil
	}
	ip.gen++
	ip.pl.close()
	ip.pl = players{}
}

func (ip *igPlayer) applyVolume(gain float64, muted bool) {
	if ip == nil {
		return
	}
	if ip.pl.live != nil {
		ip.pl.live.SetLoudnessNorm(loudnessNormNow.Load())
		ip.pl.live.SetMuted(muted)
		ip.pl.live.SetVolume(gain)
	}
	if cp, ok := ip.pl.vp.(hgClockPlayer); ok {
		cp.SetMuted(muted)
		cp.SetVolume(gain)
	}
}

func (ip *igPlayer) playMedia(gain float64, muted bool) {
	if ip == nil || ip.pl.vp == nil {
		return
	}
	ip.pl.vp.Play()
	ip.applyVolume(gain, muted)
	if ip.pl.live != nil {
		ip.pl.live.Play()
	}
}

func (ip *igPlayer) pauseMedia() {
	if ip == nil || ip.pl.vp == nil {
		return
	}
	ip.pl.vp.Pause()
	if ip.pl.live != nil {
		ip.pl.live.Pause()
	}
}

// at is how far the reel has played.
func (ip *igPlayer) at() time.Duration {
	if ip == nil || ip.pl.vp == nil {
		return ip.lastAt
	}
	if ip.pl.live != nil {
		ip.lastAt = ip.pl.live.Position()
		return ip.lastAt
	}
	if cp, ok := ip.pl.vp.(hgClockPlayer); ok {
		ip.lastAt = cp.Position()
	}
	return ip.lastAt
}

// duration is the reel's length: the stream's once known, else Instagram's.
func (ip *igPlayer) duration() time.Duration {
	if ip == nil {
		return 0
	}
	if ip.pl.live != nil {
		if d := ip.pl.live.Duration(); d > 0 {
			return d
		}
	}
	if cp, ok := ip.pl.vp.(hgClockPlayer); ok {
		if d := cp.Duration(); d > 0 {
			return d
		}
	}
	if ip.reel.Duration > 0 {
		return time.Duration(ip.reel.Duration * float64(time.Second))
	}
	return 0
}

// seekMedia moves the reel to t.
func (ip *igPlayer) seekMedia(t time.Duration) {
	if ip == nil {
		return
	}
	if t < 0 {
		t = 0
	}
	if d := ip.duration(); d > 0 && t > d {
		t = d
	}
	if ip.pl.live != nil {
		ip.pl.live.Seek(t)
	}
	if cp, ok := ip.pl.vp.(hgClockPlayer); ok {
		cp.Seek(t)
	}
	ip.lastAt = t
	ip.advance = false
}

// igPictureInput is the pointer over a reel: a click plays or pauses it, a
// double click goes full screen, and the wheel steps the timeline rather than
// turning the sound.
func (a *app) igPictureInput(ip *igPlayer) func(ui.InputEvent) bool {
	return func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputScroll {
			if ev.Momentum || ev.DY == 0 {
				return false
			}
			// A trackpad swipe is a stream of scrolls: closer than 200 ms is
			// the same swipe, one step.
			if ev.Precise {
				same := ev.Time.Sub(ip.wheelAt) < 200*time.Millisecond
				ip.wheelAt = ev.Time
				if same {
					return true
				}
			}
			if ev.DY > 0 {
				a.igStep(1)
			} else {
				a.igStep(-1)
			}
			return true
		}
		switch {
		case ev.Kind == ui.InputPointerDown && ev.Button == 0:
			return true
		case ev.Kind == ui.InputPointerUp && !ev.Canceled && ev.Button == 0:
			a.igTogglePlay()
			if ev.Clicks == 2 {
				a.toggleFullScreen()
			}
			return true
		}
		return false
	}
}

// igTogglePlay plays or pauses the reel showing.
func (a *app) igTogglePlay() {
	ig := a.ig
	if ig == nil || ig.player == nil {
		return
	}
	ip := ig.player
	if ip.paused {
		ip.paused = false
		ip.playMedia(a.sound(modeInstagram))
	} else {
		ip.paused = true
		ip.pauseMedia()
	}
	a.redraw()
}

// igApplyVolume sets the reel's sound.
func (a *app) igApplyVolume(gain float64, muted bool) {
	if a.ig != nil && a.ig.player != nil {
		a.ig.player.applyVolume(gain, muted)
	}
}

// igEscape leaves the comments, then the login, then the player, profile or
// search page, then the mode's overlays.
func (a *app) igEscape() {
	ig := a.ig
	if ig == nil {
		return
	}
	switch {
	case ig.login:
		a.igCloseLogin()
	case ig.comments.open:
		ig.comments = igCommentList{}
	case ig.player != nil:
		if a.theater || a.fullScreen() {
			a.setFullScreen(false)
			return
		}
		a.igReleasePlayer()
	case ig.search.open || ig.profile.user.ID != "":
		a.igBack()
	}
}

// igAdvanceIfEnded moves on to the next reel as one ends.
func (a *app) igAdvanceIfEnded(ip *igPlayer) {
	if ip == nil || ip.paused || ip.loading || ip.err != "" || ip.advance {
		return
	}
	dur := ip.duration()
	if dur <= 0 {
		return
	}
	if ip.at() < dur-350*time.Millisecond {
		return
	}
	ip.advance = true
	// Off the frame being built: the next reel's player replaces this one.
	a.post(func() {
		if a.ig != nil && a.ig.player == ip {
			a.igStep(1)
		}
	})
}

// igPlayerView is the reel playing: the picture, the rail of actions, and the
// comments drawer beside them.
func (a *app) igPlayerView(c *ui.Context, ig *igApp) {
	ip := ig.player
	if ip == nil {
		return
	}
	r := ip.reel
	ui.Row(c.Key("ig-player")).Fill().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		stage := ui.Box(c.Key("ig-stage")).Grow(1).MinHeight(240).Clip().Background(ui.RGB(0, 0, 0))
		stage.Children(func() {
			a.mainVideo.background(c, ui.RGB(0, 0, 0))
			var still *ui.Bitmap
			if r.VideoURL == "" && r.ImageURL != "" && ig.img != nil {
				still = ig.img.get(r.ImageURL)
			}
			// The picture takes the pointer below the controls: the bars and the
			// rail are siblings after it, so their buttons win the hit.
			picture := ui.Box(c.Key("ig-picture")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
				HandleInput(a.igPictureInput(ip))
			picture.Children(func() {
				if ip.pl.vp != nil {
					a.mainVideo.video(c, ip.pl.vp, false, ui.Element{}, 0).Fill().Fit(ui.Contain)
				}
				if still != nil {
					ui.Image(c, still).Fill().Fit(ui.Contain)
				}
				if ip.pl.vp == nil && still == nil && ig.img != nil && r.CoverURL != "" {
					if bmp := ig.img.get(r.CoverURL); bmp != nil {
						ui.Image(c, bmp).Fill().Fit(ui.Contain).Opacity(0.9)
					}
				}
				if ip.loading || r.VideoURL == "" && still == nil && r.ImageURL != "" {
					ui.Column(c.Key("ig-loading")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
						ui.Text(c, tl("载入中…")).FontSize(13).TextColor(white)
					})
				}
				if ip.err != "" {
					ui.Column(c.Key("ig-video-err")).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(10).Children(func() {
						ui.Text(c, tl(ip.err)).FontSize(13).TextColor(white).MaxWidth(440).TextAlign(ui.Center)
						if ui.Button(c.Key("ig-video-retry"), tl("重试")).Clicked() {
							a.igLoadReel(ip)
						}
					})
				}
				if ip.paused && !ip.loading && ip.err == "" && ip.pl.vp != nil {
					ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
						ui.Icon(c, iconPlay).Size(56, 56).TextColor(white).Opacity(0.85)
					})
				}
			})

			a.igStageOps(c, ig, ip)
			a.igRail(c, ig, ip)

			if ip.pl.vp != nil && !ip.paused || r.VideoURL == "" && still == nil {
				c.After(400 * time.Millisecond)
			}
			a.igAdvanceIfEnded(ip)
		})
		if ig.comments.open {
			a.igCommentsDrawer(c, ig)
		}
	})

	// The player's keys: ←/→ seek, while no drawer takes them. ↑/↓ step the
	// timeline, registered in the window's keys before the view builds.
	if ig.comments.open || ig.login {
		return
	}
	c.OnShortcut(0, ui.KeyLeft, func() { ip.seekMedia(ip.at() - 5*time.Second) })
	c.OnShortcut(0, ui.KeyRight, func() { ip.seekMedia(ip.at() + 5*time.Second) })
}

// igStageOps is the picture's top and bottom bars: back, the reel's place in
// the timeline, its author and caption, and its play and seek controls.
func (a *app) igStageOps(c *ui.Context, ig *igApp, ip *igPlayer) {
	r := ip.reel
	ui.Row(c.Key("ig-stage-top")).Absolute().Top(14).Left(16).Right(16).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, fmt.Sprintf("%d / %d", ip.idx+1, len(ig.igPlaylist()))).FontSize(12).TextColor(ui.RGBA(255, 255, 255, 0.7))
		ui.Spacer(c)
		if !r.Author.Followed {
			if ui.Button(c.Key("ig-stage-follow"), tl("关注")).Clicked() {
				a.igToggleFollow(r)
			}
		} else {
			ui.Text(c, tl("已关注")).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.7))
		}
	})

	ui.Column(c.Key("ig-stage-bottom")).Absolute().Left(0).Right(0).Bottom(0).Padding(40, 16, 12, 16).
		Gap(8).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.72), 180).Children(func() {
		if name := r.Author.Username; name != "" {
			b := ui.ButtonBase(c.Key("ig-stage-user")).Row().FocusRing(false).Label(rawStr("@" + name))
			b.Children(func() {
				ui.Text(c, rawStr("@"+name)).FontSize(13.5).FontWeight(700).TextColor(white).SingleLine()
			})
			if b.Clicked() {
				a.igOpenProfile(igsvc.User(r.Author))
			}
		}
		if r.Caption != "" {
			ui.Text(c, rawStr(r.Caption)).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.86)).MaxLines(3).LineHeight(1.35)
		}
		ui.Row(c.Key("ig-stage-controls")).Gap(12).AlignItems(ui.Center).Children(func() {
			if r.VideoURL != "" {
				icon := onOff(ip.paused, iconPlay, iconPause)
				if b := iconButton(c.Key("ig-stage-play"), icon, 18, white, "播放/暂停"); b.Clicked() {
					a.igTogglePlay()
				}
				at, dur := ip.at(), ip.duration()
				ui.Text(c, tl(clock(at))).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.8)).SingleLine()
				a.igProgressBar(c, ip, at, dur)
				ui.Text(c, tl(clock(dur))).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.8)).SingleLine()
			} else {
				ui.Icon(c, iconImage).Size(13, 13).TextColor(ui.RGBA(255, 255, 255, 0.8))
				ui.Text(c, tl("图片")).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.8)).SingleLine()
			}
			ui.Spacer(c)
			if b := iconButton(c.Key("ig-stage-prev"), iconBack, 16, white, "上一条"); b.Clicked() {
				a.igStep(-1)
			}
			if b := iconButton(c.Key("ig-stage-next"), iconNext, 16, white, "下一条"); b.Clicked() {
				a.igStep(1)
			}
		})
	})
}

// igProgressBar is the reel's seek bar: clicked, it goes there.
func (a *app) igProgressBar(c *ui.Context, ip *igPlayer, at, dur time.Duration) {
	bar := ui.Box(c.Key("ig-progress")).Grow(1).Height(16)
	var frac float32
	if dur > 0 {
		frac = float32(min(1, max(0, float64(at)/float64(dur))))
	}
	bar.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			if w := bar.Bounds().W; w > 0 {
				a.igSeekFrac(ip, ev.X/w)
			}
			return true
		}
		return false
	})
	bar.Children(func() {
		ui.Box(c).Absolute().Left(0).Right(0).Top(6).Height(4).Radius(2).Background(ui.RGBA(255, 255, 255, 0.24))
		ui.Box(c).Absolute().Left(0).Top(6).Width(bar.Bounds().W * frac).Height(4).Radius(2).Background(white)
	})
}

func (a *app) igSeekFrac(ip *igPlayer, frac float32) {
	frac = min(1, max(0, frac))
	ip.seekMedia(time.Duration(float64(ip.duration()) * float64(frac)))
	a.redraw()
}

// igRail is the column of actions over the picture: like, comments, save.
func (a *app) igRail(c *ui.Context, ig *igApp, ip *igPlayer) {
	r := ip.reel
	ui.Column(c.Key("ig-rail")).Absolute().Right(16).Bottom(130).Gap(16).AlignItems(ui.Center).Children(func() {
		a.igRailAction(c, "like", iconHeart, count(r.LikeCount), r.Liked, ui.Hex("#ff4d67"), func() {
			a.igToggleLike(r.ID)
		})
		a.igRailAction(c, "comment", iconComment, count(r.CommentCount), false, white, func() {
			a.igOpenComments(r.ID)
		})
		a.igRailAction(c, "save", iconIGSave, "收藏", r.Saved, white, func() {
			a.igToggleSave(r.ID)
		})
	})
}

// igRailAction is one button of the rail: an icon with its count under it.
func (a *app) igRailAction(c *ui.Context, key string, icon *ui.SVG, label string, on bool, tint ui.Color, run func()) {
	b := ui.ButtonBase(c.Key("ig-rail-" + key)).Column().Gap(3).AlignItems(ui.Center).FocusRing(false).Label(tl(label))
	b.Children(func() {
		color := tint
		if !on {
			color = white
		}
		ui.Icon(c, icon).Size(24, 24).TextColor(color)
		ui.Text(c, tl(label)).FontSize(11).FontWeight(600).TextColor(color).SingleLine()
	})
	if b.Clicked() {
		run()
	}
}

// igCommentsDrawer is the reel's comments, read only, beside the picture.
func (a *app) igCommentsDrawer(c *ui.Context, ig *igApp) {
	d := &ig.comments
	ui.Column(c.Key("ig-comments")).Width(330).Shrink(0).FillHeight().Background(pal.popover).
		Border(1, pal.cardBorder).Children(func() {
		ui.Row(c.Key("ig-comments-head")).Height(48).Padding(0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tl("评论")).FontSize(14).FontWeight(700).TextColor(pal.text).Grow(1).SingleLine()
			if b := iconButton(c.Key("ig-comments-close"), iconClose, 14, pal.muted, "关闭"); b.Clicked() {
				ig.comments = igCommentList{}
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)
		switch {
		case d.err != "":
			ui.Column(c.Key("ig-comments-err")).Grow(1).Center().Gap(10).Padding(16).Children(func() {
				ui.Text(c, tl(d.err)).FontSize(12.5).TextColor(pal.muted).TextAlign(ui.Center)
				if ui.Button(c.Key("ig-comments-retry"), tl("重试")).Clicked() {
					a.igOpenComments(d.mediaID)
				}
			})
		case len(d.items) == 0 && d.busy:
			ui.Column(c.Key("ig-comments-loading")).Grow(1).Center().Children(func() {
				ui.Text(c, tl("载入中…")).FontSize(12.5).TextColor(pal.faint)
			})
		case len(d.items) == 0:
			ui.Column(c.Key("ig-comments-empty")).Grow(1).Center().Children(func() {
				ui.Text(c, tl("还没有评论")).FontSize(12.5).TextColor(pal.faint)
			})
		default:
			rows := len(d.items) + 1
			d.list.Key = func(row int) any {
				if row >= len(d.items) {
					return "foot"
				}
				return d.items[row].ID
			}
			d.list.KeepOffset = true
			ui.List(c.Key("ig-comments-list"), &d.list, rows, func(row int) {
				if row >= len(d.items) {
					ui.Column(c.Key("ig-comments-foot")).Padding(12, 16).AlignItems(ui.Center).Children(func() {
						if d.more && !d.busy {
							if ui.Button(c.Key("ig-comments-more"), tl("查看更多")).Clicked() {
								a.igLoadComments()
							}
						} else if d.busy {
							ui.Text(c, tl("载入中…")).FontSize(12).TextColor(pal.faint)
						}
					})
					if row >= len(d.items)-2 && d.more && !d.busy {
						a.igLoadComments()
					}
					return
				}
				a.igCommentRow(c, ig, d.items[row])
			}).Grow(1).MinHeight(0).Padding(0, 0, 0, 0)
		}
	})
}

func (a *app) igCommentRow(c *ui.Context, ig *igApp, cm igsvc.Comment) {
	name := cm.User.Username
	if name == "" {
		name = cm.User.FullName
	}
	ui.Row(c.Key("ig-comment-"+cm.ID)).Padding(12, 14).Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Box(c).Size(28, 28).Radius(14).Clip().Background(pal.press).Center().Children(func() {
			if ig.img != nil && cm.User.Avatar != "" {
				if bmp := ig.img.getSized(cm.User.Avatar, 96); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					return
				}
			}
			ch := "?"
			if r := []rune(name); len(r) > 0 {
				ch = string(r[0])
			}
			ui.Text(c, rawStr(ch)).FontSize(12).FontWeight(600).TextColor(pal.muted)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, rawStr(name)).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
			if cm.Text != "" {
				ui.Text(c, rawStr(cm.Text)).FontSize(12.5).TextColor(pal.text).MaxLines(5).LineHeight(1.35)
			}
			if cm.CreatedAt > 0 {
				ui.Text(c, tl(ago(time.Unix(cm.CreatedAt, 0), time.Now()))).FontSize(11).TextColor(pal.faint).SingleLine()
			}
		})
	})
}
