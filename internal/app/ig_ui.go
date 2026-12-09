package app

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	igsvc "douyin/internal/ig"
)

const (
	igMaxContentW = 1440
	igCardMinW    = 176
	igCardGap     = 14
)

// iconIGSave is the rail's 收藏: a bookmark.
var iconIGSave = strokeIcon(`<path d="M6 3.5h12v17l-6-4.2-6 4.2z"/>`)

// igView is MyInstagram: the timeline of covers, or the reel playing, read from
// the hidden signed-in page and drawn by MyDouyin's own pages.
func (a *app) igView(c *ui.Context) {
	ig := a.ensureIG()
	_ = ig.web.ensure()
	a.igEnsureLoaded()

	_, winH := a.roomSize(c)
	ui.Box(c.Key("ig-root")).Fill().Background(pal.bg).Children(func() {
		a.mainVideo.background(c, pal.bg)
		a.igDock(c, ig, winH)
		a.topRight(c)
		ui.Column(c.Key("ig-shell")).Fill().Children(func() {
			a.igTopBar(c, ig)
			ui.Box(c).Height(1).Background(pal.hairline)
			if ig.login {
				a.igLoginView(c, ig)
				return
			}
			ui.Column(c.Key("ig-main")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).PaddingStart(a.pageLeft()).Children(func() {
				switch {
				case ig.player != nil:
					a.igPlayerView(c, ig)
				case ig.search.open:
					a.igSearchView(c, ig)
				case ig.profile.user.ID != "":
					a.igProfileView(c, ig)
				default:
					a.igTimeline(c, ig)
				}
			})
		})
		// The page is never the interface: it keeps the sign-in and asks
		// Instagram from inside the origin, drawn here in a corner, out of the way.
		if ig.web.v != nil && !ig.login {
			ui.WebView(c.Key("ig-web"), ig.web.v).Absolute().Top(0).Left(0).Size(480, 800).ZIndex(-3).Opacity(0)
		}
	})
}

// igDock is MyInstagram's share of the left dock, the same glass rail the
// other modes carry: history and downloads, then the feed and the search.
func (a *app) igDock(c *ui.Context, ig *igApp, winH float32) {
	dock, look := a.dockFrame(c, "ig-dock", winH, 4, 1)
	dock.Children(func() {
		if dockRow(c, "ig-dock:hist", iconHistory, "历史", a.hubUI.open, pal.accent, look, "") {
			a.openHubHistory()
		}
		if dockRow(c, "ig-dock:downloads", iconDownload, "下载列表", a.dl.open, pal.accent, look, "") {
			a.dl.open = true
		}
		ui.Box(c.Key("ig-div-hist")).Height(1).Margin(2, 10).Background(pal.hairline)
		home := ig.player == nil && !ig.search.open && ig.profile.user.ID == ""
		if dockRow(c, "ig-dock:feed", iconSpark, "推荐", home, pal.accent, look, "") {
			a.igReleasePlayer()
			ig.search = igSearch{}
			ig.profile = igProfile{}
		}
		if dockRow(c, "ig-dock:search", iconSearch, "搜索", ig.search.open && ig.player == nil, pal.accent, look, "") {
			a.igOpenSearch()
		}
	})
}

// igTopBar is MyInstagram's bar: the mode's brand, the way back from a reel,
// the refresh, and Instagram's own sign-in.
func (a *app) igTopBar(c *ui.Context, ig *igApp) {
	ui.Row(c.Key("ig-topbar")).Height(topBarHeight).Padding(0, 8, 0, brandBarLeft()).Gap(4).
		AlignItems(ui.Center).DragWindow().Children(func() {
		a.topLeft(c, "ig-top-left", func() {
			if ig.player != nil || ig.search.open || ig.profile.user.ID != "" {
				if b := iconButton(c.Key("ig-back"), iconBack, 18, pal.muted, "返回"); b.Clicked() {
					a.igBack()
				}
				title := "Instagram"
				if ig.profile.user.ID != "" && ig.profile.user.Username != "" {
					title = "@" + ig.profile.user.Username
				}
				ui.Text(c, rawStr(title)).FontSize(15).FontWeight(600).TextColor(pal.text).SingleLine()
				return
			}
			a.brandSwitcher(c)
			ui.Text(c, tl("Instagram")).FontSize(13).TextColor(pal.faint).SingleLine()
		})

		if ig.player == nil {
			if !ig.search.open && ig.profile.user.ID == "" {
				if b := iconButton(c.Key("ig-search-open"), iconSearch, 15, pal.muted, "搜索"); b.Clicked() {
					a.igOpenSearch()
				}
			}
			if b := refreshIconButton(c.Key("ig-refresh"), 15, onOff(ig.busy, pal.accent, pal.muted), "刷新"); b.Clicked() {
				a.igRefresh()
			}
		}
		if ig.login {
			if b := a.igPill(c, "ig-login-close", "取消"); b.Clicked() {
				a.igCloseLogin()
			}
		} else if ig.player == nil && !ig.search.open && ig.profile.user.ID == "" {
			if b := a.igPill(c, "ig-login", "登录 Instagram"); b.Clicked() {
				a.igOpenLogin()
			}
		}
		ui.Spacer(c)
	})
}

// igPill is a small outlined button for the top bar, kept beside the brand so
// it clears the window's own buttons at the right edge.
func (a *app) igPill(c *ui.Context, key, label string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(28).PaddingX(12).Radius(8).AlignItems(ui.Center).
		FocusRing(false).Label(tl(label)).Border(1, pal.cardBorder)
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
	})
	return b
}

// igTimeline is the timeline's covers: a grid of reels, with its loading and
// error states under it.
func (a *app) igTimeline(c *ui.Context, ig *igApp) {
	winW, _ := a.roomSize(c)
	inner := max(320, winW-a.pageLeft()-64)
	cols := max(2, min(6, int((inner+igCardGap)/(igCardMinW+igCardGap))))

	ui.Row(c.Key("ig-head")).Padding(0, barGutter+16, 10, 24).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tl("推荐")).FontSize(20).FontWeight(700).TextColor(pal.text).SingleLine()
		ui.Text(c, "Instagram").FontSize(12.5).TextColor(pal.faint).SingleLine()
		ui.Spacer(c)
	})

	switch {
	case ig.err != "":
		ui.Column(c.Key("ig-err")).Grow(1).Center().Gap(12).Padding(20).Children(func() {
			ui.Text(c, tl(ig.err)).FontSize(13.5).TextColor(pal.text).TextAlign(ui.Center).MaxWidth(520)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("ig-retry"), tl("重试")).Clicked() {
					a.igRefresh()
				}
				if ui.Button(c.Key("ig-err-login"), tl("登录 Instagram")).Clicked() {
					a.igOpenLogin()
				}
			})
		})
	case !ig.loaded && ig.busy:
		ui.Column(c.Key("ig-loading")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("载入中…")).FontSize(13).TextColor(pal.faint)
		})
	case len(ig.grid) == 0:
		ui.Column(c.Key("ig-empty")).Grow(1).Center().Gap(12).Children(func() {
			ui.Text(c, tl("还没有内容")).FontSize(13.5).TextColor(pal.muted)
			if ui.Button(c.Key("ig-empty-refresh"), tl("刷新")).Clicked() {
				a.igRefresh()
			}
		})
	default:
		nCardRows := (len(ig.grid) + cols - 1) / cols
		rows := nCardRows + 1
		ig.list.KeepOffset = true
		ig.list.Key = func(row int) any {
			if row >= nCardRows {
				return "foot"
			}
			return row
		}
		ui.List(c.Key("ig-grid"), &ig.list, rows, func(row int) {
			if row >= nCardRows {
				ui.Column(c.Key("ig-grid-foot")).Padding(16, 24, 32, 24).AlignItems(ui.Center).Children(func() {
					switch {
					case ig.busy:
						ui.Text(c, tl("载入中…")).FontSize(12.5).TextColor(pal.faint)
					case !ig.more:
						ui.Text(c, tl("没有更多了")).FontSize(12.5).TextColor(pal.faint)
					}
				})
				return
			}
			start := row * cols
			ui.Row(c).Padding(0, barGutter+16, igCardGap, 24).Gap(igCardGap).AlignItems(ui.Start).Children(func() {
				for j := range cols {
					idx := start + j
					if idx < len(ig.grid) {
						a.igCard(c, ig, ig.grid[idx], idx).Grow(1).Basis(0).MinWidth(0)
					} else {
						ui.Box(c).Grow(1).Basis(0).MinWidth(0)
					}
				}
			})
			if row >= nCardRows-2 && ig.more && !ig.busy {
				a.igLoadMore()
			}
		}).Grow(1).MinHeight(0)
	}
}

// igCard is one cover of the timeline: its picture, its author, and its likes.
func (a *app) igCard(c *ui.Context, ig *igApp, r igsvc.Reel, idx int) ui.Element {
	name := r.Author.Username
	if name == "" {
		name = r.Author.FullName
	}
	b := ui.ButtonBase(c.Key(fmt.Sprintf("ig-card-%d-%s", idx, r.ID))).Column().Gap(6).
		AlignItems(ui.Stretch).FocusRing(false).Label(rawStr(name))
	b.Children(func() {
		cover := ui.Box(c).AspectRatio(9.0/16.0).Radius(10).Clip().Background(pal.well).
			Border(1, onOff(b.Hovered(), pal.cardHoverBd, pal.cardBorder))
		cover.Children(func() {
			if ig.img != nil && r.CoverURL != "" {
				if bmp := ig.img.get(r.CoverURL); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(20, 8, 7, 8).Gap(5).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.66), 180).Children(func() {
				ui.Icon(c, iconHeart).Size(12, 12).TextColor(white)
				ui.Text(c, tl(count(r.LikeCount))).FontSize(11.5).FontWeight(600).TextColor(white).SingleLine()
			})
			if r.VideoURL == "" {
				ui.Icon(c, iconImage).Size(14, 14).TextColor(white).Absolute().Top(8).Right(8)
			}
			if b.Hovered() {
				ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().
					Background(ui.RGBA(0, 0, 0, 0.2)).Children(func() {
					if r.VideoURL != "" {
						ui.Icon(c, iconPlay).Size(34, 34).TextColor(white)
					} else {
						ui.Icon(c, iconImage).Size(30, 30).TextColor(white)
					}
				})
			}
		})
		if name != "" {
			ui.Text(c, rawStr("@"+name)).FontSize(12.5).FontWeight(600).TextColor(pal.text).SingleLine()
		}
		if r.Caption != "" {
			ui.Text(c, rawStr(r.Caption)).FontSize(11.5).TextColor(pal.faint).SingleLine()
		}
	})
	if b.Clicked() {
		a.igPlayAt(idx)
	}
	return b
}

// igLoginView is Instagram's own sign-in, in the app, over the timeline.
func (a *app) igLoginView(c *ui.Context, ig *igApp) {
	if ig.web.v == nil {
		ui.Column(c.Key("ig-login-missing")).Grow(1).Center().Children(func() {
			ui.Text(c, tl("Instagram 页面还没打开")).FontSize(13).TextColor(pal.muted)
		})
		return
	}
	ui.Column(c.Key("ig-login-body")).Grow(1).MinHeight(0).Padding(12).Children(func() {
		ui.Box(c.Key("ig-login-card")).Grow(1).MinHeight(0).Clip().Radius(12).
			Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
			ui.WebView(c.Key("ig-web"), ig.web.v).Fill()
		})
	})
}

// igSearchView is the search page: the field, and the accounts it found.
func (a *app) igSearchView(c *ui.Context, ig *igApp) {
	s := &ig.search
	if s.focus {
		s.box.RequestFocus(c)
		s.focus = false
	}
	ui.Column(c.Key("ig-search")).Grow(1).MinHeight(0).Padding(28, 0).Children(func() {
		ui.Row(c.Key("ig-search-bar")).MaxWidth(560).Height(42).Radius(10).Padding(0, 8, 0, 12).
			Gap(8).AlignItems(ui.Center).Background(pal.well).Border(1, pal.cardBorder).Children(func() {
			ui.Icon(c, iconSearch).Size(16, 16).TextColor(pal.muted)
			in := ui.TextInputBase(c.Key("ig-search-input"), &s.query).Bind(&s.box).Grow(1).MinWidth(0).
				Placeholder(tl("搜索帖子、视频或用户")).FontSize(14).Label(tl("搜索"))
			if in.Submitted() {
				a.igRunSearch(s.query)
			}
			if s.query != "" {
				if iconButton(c.Key("ig-search-clear"), iconClose, 13, pal.muted, "清空搜索").Clicked() {
					s.query = ""
					s.users, s.posts = nil, nil
					s.forQ = ""
					s.list = ui.ListState{}
				}
			}
		})
		ui.Column(c.Key("ig-search-results")).Grow(1).MinHeight(0).Margin(18, 0, 0, 0).Children(func() {
			switch {
			case s.err != "":
				ui.Column(c.Key("ig-search-err")).Grow(1).Center().Gap(12).Children(func() {
					ui.Text(c, tl(s.err)).FontSize(13).TextColor(pal.muted).TextAlign(ui.Center).MaxWidth(480)
					if ui.Button(c.Key("ig-search-retry"), tl("重试")).Clicked() {
						a.igRunSearch(s.query)
					}
				})
			case s.busy:
				ui.Column(c.Key("ig-search-loading")).Grow(1).Center().Children(func() {
					ui.Text(c, tl("载入中…")).FontSize(12.5).TextColor(pal.faint)
				})
			case s.forQ == "":
				ui.Column(c.Key("ig-search-hint")).Grow(1).Center().Children(func() {
					ui.Text(c, tl("搜索 Instagram 的帖子、视频和用户")).FontSize(13).TextColor(pal.faint)
				})
			case len(s.users) == 0 && len(s.posts) == 0:
				ui.Column(c.Key("ig-search-empty")).Grow(1).Center().Children(func() {
					ui.Text(c, tl("没有找到相关内容")).FontSize(13).TextColor(pal.faint)
				})
			default:
				winW, _ := a.roomSize(c)
				inner := max(320, winW-a.pageLeft()-64)
				cols := max(2, min(6, int((inner+igCardGap)/(igCardMinW+igCardGap))))
				nUsers := len(s.users)
				head := 0
				if len(s.posts) > 0 {
					head = 1
				}
				nCardRows := (len(s.posts) + cols - 1) / cols
				s.list.KeepOffset = true
				s.list.Key = func(row int) any {
					if row < nUsers {
						return "u" + s.users[row].ID + s.users[row].Username
					}
					if head == 1 && row == nUsers {
						return "posts-head"
					}
					return "p" + fmt.Sprint(row)
				}
				ui.List(c.Key("ig-search-list"), &s.list, nUsers+head+nCardRows, func(row int) {
					if row < nUsers {
						ui.Column(c).Padding(0, barGutter+16, 0, 24).Children(func() {
							a.igUserRow(c, ig, s.users[row])
						})
						return
					}
					if head == 1 && row == nUsers {
						ui.Row(c).Padding(6, barGutter+16, 8, 24).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tl("帖子")).FontSize(14).FontWeight(600).TextColor(pal.muted).SingleLine()
						})
						return
					}
					start := (row - nUsers - head) * cols
					ui.Row(c).Padding(0, barGutter+16, igCardGap, 24).Gap(igCardGap).AlignItems(ui.Start).Children(func() {
						for j := range cols {
							idx := start + j
							if idx < len(s.posts) {
								a.igCard(c, ig, s.posts[idx], idx).Grow(1).Basis(0).MinWidth(0)
							} else {
								ui.Box(c).Grow(1).Basis(0).MinWidth(0)
							}
						}
					})
				}).Grow(1).MinHeight(0)
			}
		})
	})
}

// igUserRow is one account in the search results.
func (a *app) igUserRow(c *ui.Context, ig *igApp, u igsvc.User) {
	b := ui.ButtonBase(c.Key("ig-user-"+u.ID+u.Username)).Row().Gap(12).Padding(10, 12).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(rawStr(u.Username))
	if b.Hovered() {
		b.Background(pal.hover)
	}
	b.Children(func() {
		ui.Box(c).Size(42, 42).Radius(21).Clip().Background(pal.press).Center().Children(func() {
			if ig.img != nil && u.Avatar != "" {
				if bmp := ig.img.getSized(u.Avatar, avatarEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					return
				}
			}
			ch := "?"
			if r := []rune(u.Username); len(r) > 0 {
				ch = string(r[0])
			}
			ui.Text(c, rawStr(ch)).FontSize(14).FontWeight(600).TextColor(pal.muted)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, rawStr(u.Username)).FontSize(13.5).FontWeight(600).TextColor(pal.text).SingleLine()
				if u.Verified {
					ui.Icon(c, iconCheck).Size(12, 12).TextColor(ui.Hex("#3897f0"))
				}
			})
			if u.FullName != "" {
				ui.Text(c, rawStr(u.FullName)).FontSize(12).TextColor(pal.faint).SingleLine()
			}
		})
		ui.Icon(c, iconNext).Size(14, 14).TextColor(pal.faint)
	})
	if b.Clicked() {
		a.igOpenProfile(u)
	}
}

// igProfileView is an account's page: who they are, and their posts.
func (a *app) igProfileView(c *ui.Context, ig *igApp) {
	p := &ig.profile
	winW, _ := a.roomSize(c)
	inner := max(320, winW-a.pageLeft()-64)
	cols := max(2, min(6, int((inner+igCardGap)/(igCardMinW+igCardGap))))

	ui.Column(c.Key("ig-profile")).Grow(1).MinHeight(0).Children(func() {
		ui.Row(c.Key("ig-profile-head")).Padding(24, 20, 16, 20).Gap(18).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(72, 72).Radius(36).Clip().Background(pal.press).Center().Children(func() {
				if ig.img != nil && p.user.Avatar != "" {
					if bmp := ig.img.getSized(p.user.Avatar, avatarEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
						return
					}
				}
				ui.Icon(c, iconUser).Size(30, 30).TextColor(pal.muted)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, rawStr(p.user.Username)).FontSize(19).FontWeight(700).TextColor(pal.text).SingleLine()
					if p.user.Verified {
						ui.Icon(c, iconCheck).Size(14, 14).TextColor(ui.Hex("#3897f0"))
					}
				})
				if p.user.FullName != "" {
					ui.Text(c, rawStr(p.user.FullName)).FontSize(13).TextColor(pal.muted).SingleLine()
				}
				if !p.busy || len(p.items) > 0 {
					ui.Text(c, tl(fmt.Sprintf("%s 帖子 · %s 关注者 · %s 关注", count(p.posts), count(p.followers), count(p.following)))).
						FontSize(12).TextColor(pal.faint).SingleLine()
				}
			})
			if p.user.ID != "" {
				if p.user.Followed {
					if b := a.igPill(c, "ig-profile-follow", "已关注"); b.Clicked() {
						a.igToggleFollowUser()
					}
				} else if b := a.igPill(c, "ig-profile-follow", "关注"); b.Clicked() {
					a.igToggleFollowUser()
				}
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)
		ui.Column(c.Key("ig-profile-body")).Grow(1).MinHeight(0).Children(func() {
			switch {
			case p.err != "":
				ui.Column(c.Key("ig-profile-err")).Grow(1).Center().Gap(12).Padding(20).Children(func() {
					ui.Text(c, tl(p.err)).FontSize(13.5).TextColor(pal.text).TextAlign(ui.Center).MaxWidth(520)
					if ui.Button(c.Key("ig-profile-retry"), tl("重试")).Clicked() {
						p.err = ""
						p.busy = true
						a.igLoadProfile(p.gen, p.user)
					}
				})
			case len(p.items) == 0 && p.busy:
				ui.Column(c.Key("ig-profile-loading")).Grow(1).Center().Children(func() {
					ui.Text(c, tl("载入中…")).FontSize(13).TextColor(pal.faint)
				})
			case len(p.items) == 0:
				ui.Column(c.Key("ig-profile-empty")).Grow(1).Center().Children(func() {
					ui.Text(c, tl("还没有内容")).FontSize(13.5).TextColor(pal.muted)
				})
			default:
				nCardRows := (len(p.items) + cols - 1) / cols
				rows := nCardRows + 1
				p.list.KeepOffset = true
				p.list.Key = func(row int) any {
					if row >= nCardRows {
						return "foot"
					}
					return row
				}
				ui.List(c.Key("ig-profile-grid"), &p.list, rows, func(row int) {
					if row >= nCardRows {
						ui.Column(c.Key("ig-profile-foot")).Padding(16, 24, 32, 24).AlignItems(ui.Center).Children(func() {
							switch {
							case p.busy:
								ui.Text(c, tl("载入中…")).FontSize(12.5).TextColor(pal.faint)
							case !p.more:
								ui.Text(c, tl("没有更多了")).FontSize(12.5).TextColor(pal.faint)
							}
						})
						return
					}
					start := row * cols
					ui.Row(c).Padding(0, barGutter+16, igCardGap, 24).Gap(igCardGap).AlignItems(ui.Start).Children(func() {
						for j := range cols {
							idx := start + j
							if idx < len(p.items) {
								a.igCard(c, ig, p.items[idx], idx).Grow(1).Basis(0).MinWidth(0)
							} else {
								ui.Box(c).Grow(1).Basis(0).MinWidth(0)
							}
						}
					})
					if row >= nCardRows-2 && p.more && !p.busy {
						a.igLoadProfileMore()
					}
				}).Grow(1).MinHeight(0)
			}
		})
	})
}
