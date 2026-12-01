package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

// hgAccountCapsule is the top-right 登录 pill, or the signed-in account's.
func (a *app) hgAccountCapsule(c *ui.Context, nameW float32) {
	h := a.hg
	if a.hgAccount() == nil {
		return
	}
	au := &h.auth
	if au.signedIn {
		name := hgFirstNonEmpty(au.account.Name, "红果账号")
		btn := ui.ButtonBase(c.Key("hg-account")).Height(32).Padding(0, 11, 0, 5).Gap(7).Radius(16).
			AlignItems(ui.Center).FocusRing(false).Label(name)
		on := au.accountOpen
		btn.Background(onOff(on || btn.Hovered(), pal.pillHoverBg, pal.pillBg)).
			Border(1, onOff(on, pal.accent.Alpha(0.5), pal.pillBorder)).Children(func() {
			a.hgAvatar(c, h, au.account.AvatarURL, name, 22)
			ui.Text(c, name).FontSize(12.5).FontWeight(onOff(on, 600, 500)).TextColor(pal.text).SingleLine().MaxWidth(nameW)
		})
		if btn.Clicked() {
			au.accountOpen = !au.accountOpen
		}
		return
	}
	btn := ui.ButtonBase(c.Key("hg-login")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label("登录")
	btn.Background(onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
		ui.Icon(c, iconUser).Size(14, 14).TextColor(pal.text)
		ui.Text(c, "登录").FontSize(12.5).FontWeight(500).TextColor(pal.text)
	})
	if btn.Clicked() {
		a.hgOpenLogin()
	}
}

// hgLoginDialog is the official QR scan login.
func (a *app) hgLoginDialog(c *ui.Context) {
	h := a.hg
	if h == nil || !h.auth.loginOpen {
		return
	}
	au := &h.auth
	dlg := ui.DialogBase(c.Key("hg-login"), &au.loginOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.56))
		panel.Width(356).Padding(22, 24).Gap(14).Radius(18).
			AlignItems(ui.Center).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 20, 48, -12, pal.cardShadow).Label("扫码登录红果短剧")
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Grow(1).Children(func() {
				if hongguoLogo != nil {
					ui.Image(c, hongguoLogo).Size(22, 22).Radius(6).Fit(ui.Cover)
				}
				ui.Text(c, "扫码登录红果短剧").FontSize(15.5).FontWeight(700).TextColor(pal.strong)
			})
			if iconButton(c.Key("hg-login-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				a.hgCloseLogin()
			}
		})
		ui.Text(c, "登录后同步手机上的追剧、观看进度和预约").FontSize(12).TextColor(pal.muted).TextAlign(ui.Center)
		ui.Box(c.Key("hg-qr-frame")).Size(216, 216).Padding(12).Radius(14).
			Background(white).Border(1, pal.hairline).Center().Children(func() {
			switch {
			case au.qrLoading:
				ui.Text(c, "正在生成二维码…").FontSize(12.5).TextColor(ui.Hex("#555a66"))
			case au.qrErr != "" && au.qrBmp == nil:
				ui.Column(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, au.qrErr).FontSize(12).TextColor(pal.accent).TextAlign(ui.Center).MaxLines(3)
					if ui.Button(c.Key("hg-qr-retry"), "重新获取").Clicked() {
						a.hgStartQR()
					}
				})
			case au.qrBmp != nil:
				ui.Image(c, au.qrBmp).Size(192, 192).Fit(ui.Contain)
				if au.qrStatus == hg.QRExpired {
					ui.Column(c.Key("hg-qr-expired")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Background(ui.RGBA(0, 0, 0, 0.74)).Center().Gap(10).Padding(12).Children(func() {
						ui.Text(c, hgFirstNonEmpty(au.qrErr, "二维码已过期")).FontSize(13).FontWeight(600).TextColor(white).TextAlign(ui.Center).MaxLines(4)
						if ui.Button(c.Key("hg-qr-refresh"), "刷新二维码").Clicked() {
							a.hgStartQR()
						}
					})
				}
			}
		})
		if au.qrMsg != "" {
			col := pal.muted
			switch au.qrStatus {
			case hg.QRScanned, hg.QRConfirmed:
				col = pal.accent
			case hg.QRExpired:
				col = ui.Hex("#ff9f43")
			}
			ui.Text(c, au.qrMsg).FontSize(13).FontWeight(onOff(au.qrStatus == hg.QRScanned, 600, 500)).TextColor(col).TextAlign(ui.Center)
		}
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if ui.Button(c.Key("hg-qr-reload"), "刷新二维码").Disabled(au.qrLoading || au.qrStatus == hg.QRConfirmed).Clicked() {
				a.hgStartQR()
			}
			if ui.Button(c.Key("hg-qr-cancel"), "取消").Clicked() {
				a.hgCloseLogin()
			}
		})
	})
	if dlg.Dismissed() {
		a.hgCloseLogin()
	}
}

// hgAccountDialog shows the signed-in account with refresh and logout.
func (a *app) hgAccountDialog(c *ui.Context) {
	h := a.hg
	if h == nil || !h.auth.accountOpen {
		return
	}
	au := &h.auth
	ui.DialogBase(c.Key("hg-acc"), &au.accountOpen, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.45))
		panel.Width(320).Padding(20, 22).Gap(14).Radius(16).
			AlignItems(ui.Stretch).Background(pal.popover).Border(1, pal.popoverBd).
			Shadow(0, 18, 44, -10, pal.cardShadow).Label("红果账号")
		name := hgFirstNonEmpty(au.account.Name, "红果用户")
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			a.hgAvatar(c, h, au.account.AvatarURL, name, 48)
			ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, name).FontSize(15.5).FontWeight(700).TextColor(pal.strong).SingleLine()
				ui.Text(c, hgCloudSummary(au)).FontSize(12).TextColor(pal.faint).SingleLine()
			})
			if iconButton(c.Key("hg-acc-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				au.accountOpen = false
			}
		})
		if msg := hgFirstNonEmpty(au.profileErr, au.histErr, au.favErr, au.resvErr); msg != "" {
			ui.Text(c, msg).FontSize(12).TextColor(ui.Hex("#ff9f43")).MaxLines(3)
		}
		ui.Box(c).Height(1).Background(pal.hairline)
		ui.Row(c).Gap(10).Justify(ui.End).AlignItems(ui.Center).Children(func() {
			busy := au.histLoading || au.favLoading || au.resvLoading || au.profileLoading
			if ui.Button(c.Key("hg-acc-refresh"), onOff(busy, "同步中…", "刷新云端数据")).Disabled(busy).Clicked() {
				a.hgRefreshCloud()
			}
			if ui.Button(c.Key("hg-acc-logout"), "退出登录").Clicked() {
				a.hgLogout()
			}
		})
	})
}

func hgCloudSummary(au *hgAuth) string {
	if !au.histLoaded && !au.favLoaded {
		return onOff(au.histLoading || au.favLoading, "正在同步云端数据…", "云端数据未同步")
	}
	return fmt.Sprintf("云端追剧 %d · 观看记录 %d", len(au.favs), len(au.hist))
}

// hgAccountSettingsRow is the 红果账号 row of the settings.
func (a *app) hgAccountSettingsRow(c *ui.Context, row func(label, note string, control func())) {
	if a.hg == nil {
		row("红果账号", "进入 MyHongguo 后可扫码登录", func() {})
		return
	}
	if a.hgAccount() == nil {
		row("红果账号", "需要可写的配置目录", func() {})
		return
	}
	au := &a.hg.auth
	who := "没登录，使用匿名设备"
	if au.signedIn {
		who = hgFirstNonEmpty(au.account.Name, "已登录")
	}
	row("红果账号", who, func() {
		if !au.signedIn {
			if ui.Button(c.Key("hg-settings-login"), "扫码登录").Clicked() {
				a.settingsOpen = false
				a.hgOpenLogin()
			}
		} else if ui.Button(c.Key("hg-settings-logout"), "退出登录").Clicked() {
			a.hgLogout()
		}
	})
}

// hgTrackSourceBar shows 本机 / 红果账号 above the Track page once signed in;
// it reports whether the account's lists should show.
func (a *app) hgTrackSourceBar(c *ui.Context, h *hgApp) bool {
	au := &h.auth
	if au.api == nil || !au.signedIn {
		return false
	}
	ui.Row(c.Key("hg-track-source")).Height(40).PaddingX(24).Gap(8).AlignItems(ui.Center).Children(func() {
		if a.hgPill(c, "track-src-local", "本机", !au.cloudView) {
			au.cloudView = false
			h.trackList = ui.ListState{}
		}
		if a.hgPill(c, "track-src-cloud", "红果账号", au.cloudView) {
			au.cloudView = true
			h.trackList = ui.ListState{}
		}
		ui.Spacer(c)
		busy := au.histLoading || au.favLoading || au.resvLoading
		if ui.Button(c.Key("hg-cloud-refresh"), onOff(busy, "同步中…", "刷新")).Disabled(busy).Clicked() {
			a.hgRefreshCloud()
		}
	})
	return au.cloudView
}

// hgCloudRow is one line of the account's lists: a section header or a card.
type hgCloudRow struct {
	header   string
	series   hg.Series
	note     string
	when     time.Time
	progress *hg.CloudProgress
	resv     *hg.CloudReservation
	fav      bool
}

func hgCloudRows(au *hgAuth, tab int) (rows []hgCloudRow, empty string, loading bool, errMsg string) {
	switch tab {
	case 0:
		for _, f := range au.favs {
			note := ""
			if f.Series.EpisodeCount > 0 {
				note = fmt.Sprintf("共%d集", f.Series.EpisodeCount)
			}
			rows = append(rows, hgCloudRow{series: f.Series, note: note, when: f.CollectedAt, fav: true})
		}
		return rows, "红果账号里还没有追剧", au.favLoading && !au.favLoaded, au.favErr
	case 1:
		for i := range au.hist {
			p := &au.hist[i]
			note := fmt.Sprintf("看到第 %d 集", p.EpisodeIndex)
			if p.Position > 0 {
				note += " · " + clock(p.Position)
			}
			rows = append(rows, hgCloudRow{series: p.Series, note: note, when: p.UpdatedAt, progress: p})
		}
		return rows, "红果账号里还没有观看记录", au.histLoading && !au.histLoaded, au.histErr
	default:
		section := func(title string, items []hg.CloudReservation) {
			if len(items) == 0 {
				return
			}
			rows = append(rows, hgCloudRow{header: fmt.Sprintf("%s (%d)", title, len(items))})
			for i := range items {
				r := &items[i]
				note := r.PublishText
				if note == "" && !r.PublishAt.IsZero() {
					note = r.PublishAt.Format("1月2日") + " 上线"
				}
				if note == "" {
					note = r.Series.DisplayStatus()
				}
				rows = append(rows, hgCloudRow{series: r.Series, note: note, resv: r})
			}
		}
		section("待上线", au.resvUpcoming)
		section("已上线", au.resvOnline)
		return rows, "红果账号里还没有预约", au.resvLoading && !au.resvLoaded, au.resvErr
	}
}

// hgCloudTrackView lists the account's 追剧, history and reservations.
func (a *app) hgCloudTrackView(c *ui.Context, h *hgApp) {
	au := &h.auth
	labels := []string{"云端追剧", "云端历史", "账户预约"}
	counts := []int{len(au.favs), len(au.hist), len(au.resvUpcoming) + len(au.resvOnline)}
	ui.Row(c.Key("hg-cloud-tabs")).Height(42).PaddingX(24).Gap(24).AlignItems(ui.Center).Children(func() {
		for i, label := range labels {
			if counts[i] > 0 {
				label = fmt.Sprintf("%s (%d)", label, counts[i])
			}
			if a.hgUnderlineTab(c, fmt.Sprint("cloud-tab-", i), label, au.cloudTab == i) {
				au.cloudTab = i
				h.trackList = ui.ListState{}
			}
		}
	})
	rows, emptyText, loading, errMsg := hgCloudRows(au, au.cloudTab)
	if len(rows) == 0 {
		ui.Column(c.Key("hg-cloud-empty")).Grow(1).Center().Padding(24).Gap(8).Children(func() {
			ui.Icon(c, iconDrama).Size(36, 36).TextColor(pal.faint)
			switch {
			case loading:
				ui.Text(c, "正在同步红果账号…").FontSize(13.5).TextColor(pal.muted)
			case errMsg != "":
				ui.Text(c, errMsg).FontSize(13.5).TextColor(pal.muted).TextAlign(ui.Center).MaxLines(3)
			default:
				ui.Text(c, emptyText).FontSize(13.5).TextColor(pal.muted)
			}
		})
		return
	}
	tab := au.cloudTab
	h.trackList.Key = func(row int) any {
		if row < len(rows) {
			return fmt.Sprintf("cloud:%d:%s:%s", tab, rows[row].header, rows[row].series.ID)
		}
		return row
	}
	ui.List(c.Key(fmt.Sprintf("hg-cloud-list:%d", tab)), &h.trackList, len(rows), func(i int) {
		r := rows[i]
		if r.header != "" {
			ui.Text(c, r.header).FontSize(13).FontWeight(700).TextColor(pal.muted).Padding(12, 24, 4, 24)
			return
		}
		a.hgCloudCard(c, h, r)
	}).Grow(1).Padding(4, 0, 12, 0)
}

func (a *app) hgCloudCard(c *ui.Context, h *hgApp, r hgCloudRow) {
	s := r.series
	openable := r.resv == nil || r.resv.Playable
	ui.Box(c).Padding(5, 24+barGutter, 5, 24).Children(func() {
		ui.Row(c.Key("cloud-item:"+s.ID)).FillWidth().Padding(12, 14).Gap(14).Radius(12).
			AlignItems(ui.Center).Background(pal.raised).Border(1, pal.hairline).Children(func() {
			openBtn := ui.ButtonBase(c.Key("cloud-open:" + s.ID)).Row().Grow(1).Shrink(1).MinWidth(0).Gap(14).
				AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(hgFirstNonEmpty(s.Title, "未命名剧集")).Disabled(!openable)
			openBtn.Children(func() {
				ui.Box(c).Size(56, 76).Radius(8).Clip().Background(pal.well).Children(func() {
					if bmp := h.img.getSized(s.CoverURL, thumbEdge); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
					}
				})
				ui.Column(c).Gap(6).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, hgFirstNonEmpty(s.Title, "未命名剧集")).FontSize(14.5).FontWeight(600).
						TextColor(onOff(openable && openBtn.Hovered(), pal.strong, pal.text)).SingleLine()
					if r.note != "" {
						ui.Row(c).Height(22).PaddingX(8).Radius(11).AlignItems(ui.Center).Background(pal.accent.Alpha(0.12)).Children(func() {
							ui.Text(c, r.note).FontSize(11.5).FontWeight(600).TextColor(pal.accent).SingleLine()
						})
					}
					if when := ago(r.when, time.Now()); when != "" {
						ui.Text(c, when).FontSize(11.5).TextColor(pal.faint).SingleLine()
					}
				})
			})
			if openable && openBtn.Clicked() {
				a.hgOpenDetail(s)
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				switch {
				case r.progress != nil:
					if ui.Button(c.Key("cloud-watch:"+s.ID), "继续观看").Clicked() {
						a.hgOpenPlayer(s, nil, 0)
					}
				case r.fav:
					if ui.Button(c.Key("cloud-unfav:"+s.ID), "取消追剧").Clicked() {
						a.hgSyncFavorite(s, false)
					}
				case r.resv != nil && !r.resv.Playable:
					ui.Text(c, "待上线").FontSize(12.5).TextColor(pal.faint)
				}
			})
		})
	})
}

// hgReserveButton offers 预约 on an upcoming series' detail page.
func (a *app) hgReserveButton(c *ui.Context, h *hgApp, s hg.Series) {
	au := &h.auth
	if au.api == nil || !au.signedIn || !s.IsUpcoming() || s.ID == "" || strings.HasPrefix(s.ID, "reservation:") {
		return
	}
	done := hgReserved(au, s.ID)
	label := onOff(done, "已预约", "预约")
	if au.reserveBusy[s.ID] {
		label = "预约中…"
	}
	btn := ui.ButtonBase(c.Key("hg-detail-reserve")).Height(38).PaddingX(16).Gap(6).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(label).Disabled(done || au.reserveBusy[s.ID])
	btn.Background(onOff(done, pal.accent.Alpha(0.12), onOff(btn.Hovered(), pal.pillHoverBg, pal.pillBg))).
		Border(1, onOff(done, pal.accent.Alpha(0.4), pal.pillBorder)).Children(func() {
		ui.Icon(c, iconBell).Size(15, 15).TextColor(onOff(done, pal.accent, pal.text))
		ui.Text(c, label).FontSize(13.5).FontWeight(600).TextColor(onOff(done, pal.accent, pal.text)).SingleLine()
	})
	if btn.Clicked() {
		a.hgReserve(s)
	}
}
