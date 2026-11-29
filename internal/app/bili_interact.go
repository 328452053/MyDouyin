package app

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

const biliProgressReportInterval = 15 * time.Second

func toMediaDASH(ds *bili.DASHStream) *media.DASHSource {
	if ds == nil || len(ds.Video.URLs) == 0 {
		return nil
	}
	src := &media.DASHSource{
		Video: media.DASHTrack{
			URLs:       append([]string(nil), ds.Video.URLs...),
			InitRange:  ds.Video.InitRange,
			IndexRange: ds.Video.IndexRange,
			Bandwidth:  ds.Video.Bandwidth,
			Codecs:     ds.Video.Codecs,
			Width:      ds.Video.Width,
			Height:     ds.Video.Height,
			FrameRate:  ds.Video.FrameRate,
		},
	}
	if ds.Audio != nil && len(ds.Audio.URLs) > 0 {
		src.Audio = &media.DASHTrack{
			URLs:       append([]string(nil), ds.Audio.URLs...),
			InitRange:  ds.Audio.InitRange,
			IndexRange: ds.Audio.IndexRange,
			Bandwidth:  ds.Audio.Bandwidth,
			Codecs:     ds.Audio.Codecs,
		}
	}
	return src
}

// --- Subtitles & Chapters (/x/player/wbi/v2) ---

func (a *app) biliLoadPlayerInfo(bp *biliPlayer, cid int64) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.video.BVID == "" || cid <= 0 || bp.infoLoading {
		return
	}
	bp.infoLoading = true
	bp.infoGen++
	gen, bvid, svc := bp.infoGen, bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		info, err := svc.PlayerInfo(ctx, bvid, cid)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || bp.infoGen != gen {
				return
			}
			bp.infoLoading = false
			bp.infoLoaded = true
			if err != nil {
				return
			}
			bp.subtitles = info.Subtitles
			bp.needLoginSubtitle = info.NeedLoginSubtitle
			bp.chapters = info.Chapters
			if bp.activeSubIdx >= len(bp.subtitles) {
				bp.activeSubIdx = -1
				bp.subCues = nil
			}
		})
	}()
}

func (a *app) biliSelectSubtitle(bp *biliPlayer, idx int) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil {
		return
	}
	if idx < 0 || idx >= len(bp.subtitles) {
		bp.activeSubIdx = -1
		bp.subCues = nil
		bp.subLoading = false
		bp.subGen++
		a.toast = "字幕已关闭"
		return
	}
	track := bp.subtitles[idx]
	bp.activeSubIdx = idx
	bp.subCues = nil
	bp.subLoading = true
	bp.subGen++
	gen, svc := bp.subGen, b.svc
	a.toast = "字幕：" + track.Label

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		cues, err := svc.FetchSubtitle(ctx, track.URL)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || bp.subGen != gen {
				return
			}
			bp.subLoading = false
			if err != nil {
				a.toast = "加载字幕失败：" + err.Error()
				return
			}
			bp.subCues = cues
		})
	}()
}

func (a *app) biliSubtitleMenu(c *ui.Context, bp *biliPlayer) {
	if len(bp.subtitles) == 0 && !bp.needLoginSubtitle {
		return
	}
	active := bp.activeSubIdx >= 0 && bp.activeSubIdx < len(bp.subtitles)
	label := "字幕"
	if active {
		label = "字幕 开"
	}
	btn := chip(c.Key("bili-subtitle"), label, active)
	btn.Label("字幕")
	if btn.Clicked() {
		bp.subtitleOpen = !bp.subtitleOpen
		if bp.subtitleOpen {
			bp.qualityOpen, bp.speedOpen, bp.volumeOpen, bp.dmSettingsOpen, bp.coinOpen = false, false, false, false, false
		}
	}
	barMenu(c, "bili-subtitle-menu", btn, &bp.subtitleOpen, 152, func() {
		if len(bp.subtitles) == 0 && bp.needLoginSubtitle {
			if choice(c, "扫码登录解锁 AI 字幕", false).Clicked() {
				bp.subtitleOpen = false
				a.biliOpenLogin()
			}
			return
		}
		if choice(c, "关闭字幕", bp.activeSubIdx < 0).Clicked() {
			bp.subtitleOpen = false
			a.biliSelectSubtitle(bp, -1)
		}
		for i, tr := range bp.subtitles {
			if choice(c, biliFirstNonEmpty(tr.Label, tr.Lang), bp.activeSubIdx == i).Clicked() {
				bp.subtitleOpen = false
				a.biliSelectSubtitle(bp, i)
			}
		}
	})
}

func (a *app) biliSubtitleOverlay(c *ui.Context, bp *biliPlayer, at time.Duration, controlsVisible bool) {
	if a.clear || bp == nil || bp.activeSubIdx < 0 || len(bp.subCues) == 0 {
		return
	}
	text := bili.ActiveSubtitle(bp.subCues, at)
	if text == "" {
		return
	}
	bottomInset := float32(28)
	if controlsVisible {
		bottomInset = 78
	}
	ui.Row(c.Key("bili-sub-overlay")).Absolute().Left(32).Right(32).Bottom(bottomInset).
		Justify(ui.Center).AlignItems(ui.End).PassThrough().ZIndex(18).Children(func() {
		ui.Box(c).Padding(6, 14).Radius(8).Background(ui.RGBA(0, 0, 0, 0.64)).PassThrough().Children(func() {
			ui.Text(c, text).FontSize(16).FontWeight(600).TextColor(white).TextAlign(ui.Center).MaxLines(3).PassThrough()
		})
	})
}

// --- Video & Author Relations + Interactive Writes ---

func (a *app) biliRequireLogin(hint string) bool {
	b := a.bili
	if b == nil || !b.signedIn {
		if hint != "" {
			a.toast = hint
		}
		a.biliOpenLogin()
		return false
	}
	return true
}

func (a *app) biliLoadRelations(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || !b.signedIn || bp.video.BVID == "" {
		return
	}
	bp.relGen++
	gen, bvid, mid, svc := bp.relGen, bp.video.BVID, bp.video.Owner.MID, b.svc
	bp.relLoaded = true

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		rel, rerr := svc.VideoRelation(ctx, bvid)
		var following bool
		var ferr error
		if mid > 0 {
			following, ferr = svc.AuthorRelation(ctx, mid)
		}
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || bp.relGen != gen {
				return
			}
			if rerr == nil {
				bp.rel = rel
			}
			if mid > 0 && ferr == nil {
				bp.following = following
			}
		})
	}()
}

func (a *app) biliToggleLike(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.likeBusy {
		return
	}
	b := a.bili
	target := !bp.rel.Liked
	bp.likeBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.LikeVideo(ctx, bvid, target)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.likeBusy = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			bp.rel.Liked = target
			if target {
				bp.video.Stat.Like++
				a.toast = "已点赞"
			} else {
				if bp.video.Stat.Like > 0 {
					bp.video.Stat.Like--
				}
				a.toast = "已取消点赞"
			}
		})
	}()
}

func (a *app) biliCoinVideo(bp *biliPlayer, count int) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.coinBusy {
		return
	}
	b := a.bili
	bp.coinOpen = false
	bp.coinBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.CoinVideo(ctx, bvid, count, false)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.coinBusy = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			bp.rel.Coins = min(2, bp.rel.Coins+count)
			bp.video.Stat.Coin += int64(count)
			a.toast = fmt.Sprintf("已投 %d 枚硬币", count)
		})
	}()
}

func (a *app) biliTripleVideo(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.tripleBusy {
		return
	}
	b := a.bili
	bp.tripleBusy = true
	bvid, svc := bp.video.BVID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		rel, err := svc.TripleVideo(ctx, bvid)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.tripleBusy = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			if !bp.rel.Liked && rel.Liked {
				bp.video.Stat.Like++
			}
			if rel.Coins > bp.rel.Coins {
				bp.video.Stat.Coin += int64(rel.Coins - bp.rel.Coins)
			}
			if !bp.rel.Favorited && rel.Favorited {
				bp.video.Stat.Favorite++
			}
			bp.rel = rel
			a.toast = "一键三连成功！"
		})
	}()
}

func (a *app) biliToggleFollow(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.followBusy || bp.video.Owner.MID <= 0 {
		return
	}
	b := a.bili
	target := !bp.following
	bp.followBusy = true
	mid, svc := bp.video.Owner.MID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FollowAuthor(ctx, mid, target)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.followBusy = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			bp.following = target
			if target {
				a.toast = "已关注 " + bp.video.Owner.Name
			} else {
				a.toast = "已取消关注"
			}
		})
	}()
}

func (a *app) biliOpenFavDialog(bp *biliPlayer) {
	if !a.biliRequireLogin("请先扫码登录 B 站账号") || bp == nil || bp.video.AID <= 0 {
		return
	}
	b := a.bili
	bp.favOpen = true
	bp.favLoading = true
	bp.favErr = ""
	bp.favFolders = nil
	bp.favSelected = map[int64]bool{}
	bp.favOrig = map[int64]bool{}
	aid, svc := bp.video.AID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		folders, err := svc.FavFolders(ctx, aid)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || !bp.favOpen {
				return
			}
			bp.favLoading = false
			if err != nil {
				bp.favErr = err.Error()
				return
			}
			bp.favFolders = folders
			for _, f := range folders {
				if f.Contains {
					bp.favSelected[f.ID] = true
					bp.favOrig[f.ID] = true
				}
			}
		})
	}()
}

func (a *app) biliSaveFavFolders(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil || bp.favSaving || bp.video.AID <= 0 {
		return
	}
	var addIDs, delIDs []int64
	for _, f := range bp.favFolders {
		nowSel := bp.favSelected[f.ID]
		wasSel := bp.favOrig[f.ID]
		if nowSel && !wasSel {
			addIDs = append(addIDs, f.ID)
		} else if !nowSel && wasSel {
			delIDs = append(delIDs, f.ID)
		}
	}
	if len(addIDs) == 0 && len(delIDs) == 0 {
		bp.favOpen = false
		return
	}
	bp.favSaving = true
	aid, svc := bp.video.AID, b.svc
	anySelected := false
	for _, v := range bp.favSelected {
		if v {
			anySelected = true
			break
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.FavoriteVideo(ctx, aid, addIDs, delIDs)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.favSaving = false
			if err != nil {
				bp.favErr = err.Error()
				return
			}
			wasFav := bp.rel.Favorited
			bp.rel.Favorited = anySelected
			if b.mine != nil {
				b.mine.foldersLoaded = false
				for _, id := range addIDs {
					delete(b.mine.favLists, id)
				}
				for _, id := range delIDs {
					delete(b.mine.favLists, id)
				}
			}
			if !wasFav && anySelected {
				bp.video.Stat.Favorite++
				a.toast = "已添加到收藏夹"
			} else if wasFav && !anySelected {
				if bp.video.Stat.Favorite > 0 {
					bp.video.Stat.Favorite--
				}
				a.toast = "已取消收藏"
			} else {
				a.toast = "收藏夹已更新"
			}
			bp.favOpen = false
		})
	}()
}

func (a *app) biliFollowButton(c *ui.Context, bp *biliPlayer) {
	if bp == nil || bp.video.Owner.MID <= 0 {
		return
	}
	label := "+ 关注"
	if bp.following {
		label = "已关注"
	}
	btn := ui.ButtonBase(c.Key("bili-follow-up")).Height(26).PaddingX(10).Radius(13).
		Center().FocusRing(false).Disabled(bp.followBusy).Label(label)
	if bp.following {
		btn.Background(onOff(btn.Hovered(), pal.hover, pal.pillBg)).Border(1, pal.hairline)
	} else {
		btn.Background(onOff(btn.Hovered(), pal.accent.Alpha(0.9), pal.accent))
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).
			TextColor(onOff(bp.following, pal.muted, white)).SingleLine()
	})
	if btn.Clicked() {
		a.biliToggleFollow(bp)
	}
}

func (a *app) biliDrawerActionBar(c *ui.Context, bp *biliPlayer) {
	ui.Row(c.Key("bili-action-bar")).Gap(10).AlignItems(ui.Center).Children(func() {
		actionPill := func(key string, icon *ui.SVG, label string, active, busy bool) ui.Element {
			btn := ui.ButtonBase(c.Key(key)).Height(34).PaddingX(13).Gap(6).Radius(8).
				AlignItems(ui.Center).FocusRing(false).Disabled(busy).Label(label)
			switch {
			case active:
				btn.Background(pal.accent.Alpha(0.14)).Border(1, pal.accent.Alpha(0.42))
			case btn.Hovered():
				btn.Background(pal.pillHoverBg).Border(1, pal.cardHoverBd)
			default:
				btn.Background(pal.pillBg).Border(1, pal.cardBorder)
			}
			tc := onOff(active, pal.accent, pal.text)
			if !active && btn.Hovered() {
				tc = pal.accent
			}
			btn.Children(func() {
				if icon != nil {
					ui.Icon(c, icon).Size(15, 15).TextColor(tc)
				}
				ui.Text(c, label).FontSize(13).FontWeight(onOff(active, 600, 500)).TextColor(tc).SingleLine()
			})
			return btn
		}

		// Like
		likeLabel := "点赞"
		if bp.video.Stat.Like > 0 {
			likeLabel = biliCount(bp.video.Stat.Like)
		}
		likeBtn := actionPill("bili-act-like", onOff(bp.rel.Liked, iconHeartFill, iconHeart), likeLabel, bp.rel.Liked, bp.likeBusy)
		if likeBtn.Clicked() {
			a.biliToggleLike(bp)
		}

		// Coin (opens 1/2 coin picker when logged in and <2 coins given)
		coinLabel := "投币"
		if bp.video.Stat.Coin > 0 {
			coinLabel = "投币 " + biliCount(bp.video.Stat.Coin)
		}
		coinBtn := actionPill("bili-act-coin", nil, coinLabel, bp.rel.Coins > 0, bp.coinBusy)
		if coinBtn.Clicked() {
			if !a.biliRequireLogin("请先扫码登录 B 站账号") {
				return
			}
			if bp.rel.Coins >= 2 {
				a.toast = "已达到本视频投币上限（2 币）"
			} else {
				bp.coinOpen = !bp.coinOpen
			}
		}
		barMenu(c, "bili-coin-menu", coinBtn, &bp.coinOpen, 112, func() {
			if choice(c, "投 1 枚硬币", false).Clicked() {
				a.biliCoinVideo(bp, 1)
			}
			if bp.rel.Coins == 0 {
				if choice(c, "投 2 枚硬币", false).Clicked() {
					a.biliCoinVideo(bp, 2)
				}
			}
		})

		// Favorite (opens folder picker dialog)
		favLabel := "收藏"
		if bp.video.Stat.Favorite > 0 {
			favLabel = biliCount(bp.video.Stat.Favorite)
		}
		favBtn := actionPill("bili-act-fav", iconStar, favLabel, bp.rel.Favorited, false)
		if favBtn.Clicked() {
			a.biliOpenFavDialog(bp)
		}

		// One-click Triple
		allDone := bp.rel.Liked && bp.rel.Coins >= 2 && bp.rel.Favorited
		tripleBtn := actionPill("bili-act-triple", iconSpark, onOff(allDone, "已三连", "一键三连"), allDone, bp.tripleBusy)
		if tripleBtn.Clicked() && !allDone {
			a.biliTripleVideo(bp)
		}

		// Watch Later quick add
		laterBtn := actionPill("bili-act-later", iconLater, "稍后再看", false, false)
		if laterBtn.Clicked() {
			a.biliAddWatchLater(bp.video.BVID)
		}
	})
}

func (a *app) biliFavDialog(c *ui.Context) {
	b := a.bili
	if a.mode != modeBili || b == nil || b.player == nil || !b.player.favOpen {
		return
	}
	bp := b.player
	ui.Box(c.Key("bili-fav-backdrop")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
		Background(ui.RGBA(0, 0, 0, 0.5)).Center().ZIndex(90).
		HandleInput(func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				bp.favOpen = false
				return true
			}
			return false
		}).Children(func() {
		card := ui.Column(c.Key("bili-fav-card")).Width(340).MaxHeight(440).Padding(18, 20).Gap(12).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).
			HandleInput(func(ev ui.InputEvent) bool { return ev.Kind == ui.InputPointerDown })
		card.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "添加到收藏夹").FontSize(15).FontWeight(700).TextColor(pal.strong).Grow(1)
				if iconButton(c.Key("bili-fav-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
					bp.favOpen = false
				}
			})
			ui.Box(c).Height(1).Background(pal.hairline)

			switch {
			case bp.favLoading:
				ui.Column(c).Height(120).Center().Children(func() {
					ui.Text(c, "正在加载收藏夹…").FontSize(12.5).TextColor(pal.faint)
				})
			case bp.favErr != "":
				ui.Text(c, bp.favErr).FontSize(12.5).TextColor(pal.accent)
			case len(bp.favFolders) == 0:
				ui.Column(c).Height(100).Center().Children(func() {
					ui.Text(c, "暂无可用收藏夹").FontSize(12.5).TextColor(pal.faint)
				})
			default:
				ui.Scroll(c.Key("bili-fav-list")).MaxHeight(260).Gap(6).Children(func() {
					for _, f := range bp.favFolders {
						sel := bp.favSelected[f.ID]
						row := ui.ButtonBase(c.Key(fmt.Sprintf("bfav:%d", f.ID))).Row().FillWidth().Padding(9, 10).Gap(10).Radius(8).
							AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(f.Title)
						if sel {
							row.Background(pal.accent.Alpha(0.12)).Border(1, pal.accent.Alpha(0.4))
						} else if row.Hovered() {
							row.Background(pal.hover).Border(1, pal.hairline)
						} else {
							row.Background(pal.pillBg).Border(1, pal.hairline)
						}
						row.Children(func() {
							ui.Box(c).Size(16, 16).Radius(4).Center().
								Background(onOff(sel, pal.accent, ui.Transparent)).
								Border(1, onOff(sel, pal.accent, pal.faint)).Children(func() {
								if sel {
									ui.Icon(c, iconCheck).Size(11, 11).TextColor(white)
								}
							})
							ui.Text(c, f.Title).FontSize(13).FontWeight(onOff(sel, 600, 400)).TextColor(pal.text).SingleLine().Grow(1).Shrink(1).MinWidth(0)
							ui.Text(c, fmt.Sprintf("%d", f.Count)).FontSize(11.5).TextColor(pal.faint).SingleLine()
						})
						if row.Clicked() {
							bp.favSelected[f.ID] = !sel
						}
					}
				})
			}

			ui.Row(c).Gap(8).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if ui.Button(c.Key("bili-fav-cancel"), "取消").Clicked() {
					bp.favOpen = false
				}
				if ui.Button(c.Key("bili-fav-save"), onOff(bp.favSaving, "保存中…", "确认")).Disabled(bp.favLoading || bp.favSaving).Clicked() {
					a.biliSaveFavFolders(bp)
				}
			})
		})
	})
}

// --- Danmaku & Comment Composers + Comment Like ---

func (a *app) biliSendDanmaku(bp *biliPlayer) {
	if !a.biliRequireLogin("登录后可发送弹幕") || bp == nil || bp.dmSending {
		return
	}
	text := strings.TrimSpace(bp.dmDraft)
	if text == "" {
		return
	}
	b := a.bili
	cid := bp.currentCID()
	if cid <= 0 {
		return
	}
	at := bp.currentPos()
	bp.dmSending = true
	aid, svc := bp.video.AID, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		dmid, err := svc.SendDanmaku(ctx, aid, cid, at, text, 0xFFFFFF, 1)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.dmSending = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			bp.dmDraft = ""
			dm := bili.Danmaku{
				ID:    dmid,
				At:    at + 200*time.Millisecond,
				Mode:  1,
				Color: 0xFFFFFF,
				Text:  text,
			}
			idx := sort.Search(len(bp.danmaku), func(i int) bool { return bp.danmaku[i].At > dm.At })
			bp.danmaku = append(bp.danmaku, bili.Danmaku{})
			copy(bp.danmaku[idx+1:], bp.danmaku[idx:])
			bp.danmaku[idx] = dm
			a.toast = "弹幕已发送"
		})
	}()
}

func (a *app) biliPostComment(bp *biliPlayer) {
	if !a.biliRequireLogin("登录后可发表评论") || bp == nil || bp.comments == nil || bp.cmSending {
		return
	}
	msg := strings.TrimSpace(bp.cmDraft)
	if msg == "" || bp.comments.aid <= 0 {
		return
	}
	b := a.bili
	bp.cmSending = true
	aid := bp.comments.aid
	rootRPID, parentRPID := bp.cmReplyRoot, bp.cmReplyParent
	f, svc := bp.comments, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		cm, err := svc.PostComment(ctx, aid, rootRPID, parentRPID, msg)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp {
				return
			}
			bp.cmSending = false
			if err != nil {
				a.toast = err.Error()
				return
			}
			bp.cmDraft = ""
			bp.cmReplyRoot = 0
			bp.cmReplyParent = 0
			bp.cmReplyToName = ""
			if rootRPID > 0 {
				th := f.threads[rootRPID]
				if th == nil {
					th = &biliReplyThread{seen: map[int64]bool{}, page: 1}
					f.threads[rootRPID] = th
				}
				th.open = true
				th.loaded = true
				th.appendUnique([]bili.Comment{cm})
				for i := range f.items {
					if f.items[i].RPID == rootRPID {
						f.items[i].ReplyCount++
						break
					}
				}
			} else {
				if cm.RPID > 0 {
					if f.seen == nil {
						f.seen = map[int64]bool{}
					}
					f.seen[cm.RPID] = true
				}
				f.items = append([]bili.Comment{cm}, f.items...)
				f.total++
			}
			a.toast = "评论已发布"
		})
	}()
}

func (a *app) biliToggleCommentLike(f *biliCommentFeed, rpid int64) {
	if !a.biliRequireLogin("登录后可点赞评论") || f == nil || f.aid <= 0 || rpid <= 0 {
		return
	}
	b := a.bili
	idx := -1
	for i := range f.items {
		if f.items[i].RPID == rpid {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	target := !f.items[idx].Liked
	f.items[idx].Liked = target
	if target {
		f.items[idx].Likes++
	} else if f.items[idx].Likes > 0 {
		f.items[idx].Likes--
	}
	aid, svc := f.aid, b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		err := svc.LikeComment(ctx, aid, rpid, target)
		cancel()
		if err == nil {
			return
		}
		a.post(func() {
			if a.bili != b {
				return
			}
			// Roll back optimistic toggle on failure.
			for i := range f.items {
				if f.items[i].RPID == rpid {
					f.items[i].Liked = !target
					if target && f.items[i].Likes > 0 {
						f.items[i].Likes--
					} else if !target {
						f.items[i].Likes++
					}
					break
				}
			}
			a.toast = err.Error()
		})
	}()
}

// --- Cloud Watch Progress Sync (/x/v2/history/report) ---

func (a *app) biliReportProgress(bp *biliPlayer, pos time.Duration, force bool) {
	b := a.bili
	if b == nil || b.svc == nil || !b.signedIn || bp == nil {
		return
	}
	aid, cid := bp.video.AID, bp.currentCID()
	if aid <= 0 || cid <= 0 {
		return
	}
	sec := int64(pos / time.Second)
	if sec <= 0 {
		return
	}
	now := time.Now()
	if !force {
		if !bp.lastReportWall.IsZero() && now.Sub(bp.lastReportWall) < biliProgressReportInterval {
			return
		}
		diff := sec - bp.lastReportSec
		if diff < 0 {
			diff = -diff
		}
		if bp.lastReportSec > 0 && diff < 5 {
			return
		}
	} else if bp.lastReportSec == sec {
		return
	}

	bp.lastReportWall = now
	bp.lastReportSec = sec
	svc := b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = svc.ReportProgress(ctx, aid, cid, pos)
		cancel()
	}()
}
