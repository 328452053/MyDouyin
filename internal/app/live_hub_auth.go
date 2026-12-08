package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	livepkg "douyin/internal/live"
	"douyin/internal/tiktok"
)

const (
	huyaLoginURL  = "https://i.huya.com/"
	douyuLoginURL = "https://passport.douyu.com/"
)

type liveAuthUI struct {
	open        bool
	platform    livepkg.Platform
	wv          *mygo.WebView
	wvPlatform  livepkg.Platform
	pollGen     int
	pasteOpen   bool
	cookieDraft string
	cookieBox   ui.Handle
	errMsg      string
}

func (a *app) liveOpenAuthDialog(p livepkg.Platform) {
	l := a.ensureLive()
	if !livepkg.IsLivePlatform(p) {
		p = livepkg.PlatformHuya
	}
	l.auth.open = true
	l.auth.platform = p
	l.auth.errMsg = ""
}

func (a *app) liveCloseAuthDialog() {
	if a.ml == nil {
		return
	}
	a.liveDestroyAuthWebView()
	a.ml.auth.open = false
	a.ml.auth.pasteOpen = false
	a.ml.auth.errMsg = ""
}

func (a *app) liveDestroyAuthWebView() {
	if a.ml == nil {
		return
	}
	a.ml.auth.pollGen++
	if a.ml.auth.wv != nil {
		a.ml.auth.wv.Destroy()
		a.ml.auth.wv = nil
	}
	a.ml.auth.wvPlatform = ""
}

func liveAuthURLAndSite(p livepkg.Platform) (loginURL, domain string) {
	switch p {
	case livepkg.PlatformHuya:
		return huyaLoginURL, "huya.com"
	case livepkg.PlatformDouyu:
		return douyuLoginURL, "douyu.com"
	default:
		return "", ""
	}
}

func hasLiveAuthCookies(p livepkg.Platform, cs []dy.Cookie) bool {
	for _, ck := range cs {
		name := strings.ToLower(strings.TrimSpace(ck.Name))
		val := strings.TrimSpace(ck.Value)
		if val == "" {
			continue
		}
		switch p {
		case livepkg.PlatformHuya:
			if (name == "yyuid" && val != "0") || name == "udb_biztoken" || name == "udb_l" || name == "udb_n" {
				return true
			}
		case livepkg.PlatformDouyu:
			if name == "acf_auth" || (name == "acf_uid" && val != "0") || name == "wan_auth37wan" {
				return true
			}
		}
	}
	return false
}

func (a *app) liveStartWebLogin(p livepkg.Platform) {
	l := a.ensureLive()
	loginURL, domain := liveAuthURLAndSite(p)
	if loginURL == "" {
		return
	}
	l.auth.platform = p
	l.auth.pasteOpen = false
	l.auth.errMsg = ""
	if a.win == nil {
		l.auth.pasteOpen = true
		l.auth.errMsg = "当前无原生窗口环境，请粘贴浏览器 Cookie 完成登录"
		return
	}
	if l.auth.wv != nil && l.auth.wvPlatform == p {
		_ = l.auth.wv.Page().LoadURL(loginURL)
		return
	}
	a.liveDestroyAuthWebView()
	opts := mygo.PageOptions{}
	if runtime.GOOS == "darwin" {
		opts.UserAgentSuffix = safariUA
	}
	wv, err := a.win.NewWebView(mygo.WebViewOptions{
		URL:  loginURL,
		Page: opts,
	})
	if err != nil {
		l.auth.errMsg = "打开登录网页失败：" + err.Error()
		l.auth.pasteOpen = true
		return
	}
	wv.Page().SetAudioMuted(true)
	l.auth.wv = wv
	l.auth.wvPlatform = p
	l.auth.pollGen++
	gen := l.auth.pollGen

	go func() {
		ticker := time.NewTicker(1200 * time.Millisecond)
		defer ticker.Stop()
		for range ticker.C {
			stop := false
			var list []mygo.Cookie
			a.call(func() {
				if a.ml != l || !l.auth.open || l.auth.pollGen != gen || l.auth.wv == nil {
					stop = true
					return
				}
				cs, cerr := sessionCookies(mygo.DefaultSession(), domain)
				if cerr == nil {
					list = cs
				}
			})
			if stop {
				return
			}
			parsed := dyCookies(list)
			if hasLiveAuthCookies(p, parsed) {
				a.post(func() {
					if a.ml != l || l.auth.pollGen != gen {
						return
					}
					if err := a.liveSaveCookies(p, parsed); err == nil {
						a.liveDestroyAuthWebView()
						a.toast = livePlatformLabel(p) + " 登录成功，已解锁高码率原画"
						a.liveReloadPlatformCells(p)
					}
				})
				return
			}
		}
	}()
}

func (a *app) liveFinishWebLoginNow(p livepkg.Platform) {
	l := a.ensureLive()
	_, domain := liveAuthURLAndSite(p)
	if domain == "" {
		return
	}
	list, err := sessionCookies(mygo.DefaultSession(), domain)
	if err != nil {
		l.auth.errMsg = "读取网页 Cookie 失败：" + err.Error()
		return
	}
	parsed := dyCookies(list)
	if len(parsed) == 0 {
		l.auth.errMsg = "尚未检测到登录 Cookie，请先在网页内完成登录"
		return
	}
	if err := a.liveSaveCookies(p, parsed); err != nil {
		l.auth.errMsg = "保存 Cookie 失败：" + err.Error()
		return
	}
	a.liveDestroyAuthWebView()
	l.auth.errMsg = ""
	a.toast = "已保存 " + livePlatformLabel(p) + " 登录状态"
	a.liveReloadPlatformCells(p)
}

func (a *app) liveImportCookieText(p livepkg.Platform, raw string) {
	l := a.ensureLive()
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		l.auth.errMsg = "请先粘贴 Cookie 内容"
		return
	}
	_, domain := liveAuthURLAndSite(p)
	var list []dy.Cookie
	if json.Unmarshal([]byte(trimmed), &list) != nil || len(list) == 0 {
		if parsed, err := tiktok.ParseImportedCookies(trimmed); err == nil && len(parsed) > 0 {
			list = parsed
		} else {
			for _, part := range strings.Split(trimmed, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				if ok && k != "" && v != "" {
					list = append(list, dy.Cookie{Name: k, Value: v, Domain: "." + domain, Path: "/"})
				}
			}
		}
	}
	if len(list) == 0 {
		l.auth.errMsg = "无法识别粘贴的 Cookie 格式"
		return
	}
	if err := a.liveSaveCookies(p, list); err != nil {
		l.auth.errMsg = "保存 Cookie 失败：" + err.Error()
		return
	}
	l.auth.cookieDraft = ""
	l.auth.pasteOpen = false
	l.auth.errMsg = ""
	a.toast = "已导入 " + livePlatformLabel(p) + " Cookie"
	a.liveReloadPlatformCells(p)
}

func (a *app) liveSaveCookies(p livepkg.Platform, list []dy.Cookie) error {
	l := a.ensureLive()
	header, ok := formatCookiePairs(list)
	if !ok {
		return errors.New("空 Cookie")
	}
	path := a.liveCookiePath(p)
	if path != "" {
		data, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	l.cookieMu.Lock()
	switch p {
	case livepkg.PlatformHuya:
		l.huyaCookieStr, l.huyaLoggedIn = header, true
	case livepkg.PlatformDouyu:
		l.douyuCookieStr, l.douyuLoggedIn = header, true
	}
	l.cookieMu.Unlock()
	return nil
}

func (a *app) liveLogoutPlatform(p livepkg.Platform) {
	l := a.ensureLive()
	a.liveDestroyAuthWebView()
	if path := a.liveCookiePath(p); path != "" {
		_ = os.Remove(path)
	}
	if a.win != nil {
		_, domain := liveAuthURLAndSite(p)
		if domain != "" {
			if sess := mygo.DefaultSession(); sess != nil {
				if cs, err := sessionCookies(sess, domain); err == nil {
					for _, ck := range cs {
						_ = mygo.Cookies.Delete(ck)
					}
				}
			}
		}
	}
	l.cookieMu.Lock()
	switch p {
	case livepkg.PlatformHuya:
		l.huyaCookieStr, l.huyaLoggedIn = "", false
	case livepkg.PlatformDouyu:
		l.douyuCookieStr, l.douyuLoggedIn = "", false
	}
	l.cookieMu.Unlock()
	a.toast = "已退出 " + livePlatformLabel(p) + " 账号"
	a.liveReloadPlatformCells(p)
}

func (a *app) liveReloadPlatformCells(p livepkg.Platform) {
	l := a.ml
	if l == nil {
		return
	}
	for i := range l.cells {
		if l.cells[i].hasRoom() && l.cells[i].platform == p && !l.cells[i].paused && !l.cells[i].occludedSuspended {
			a.liveLoadCellStream(i, true)
		}
	}
}

func (a *app) liveDialogs(c *ui.Context) {
	l := a.ml
	if l == nil || !l.auth.open {
		return
	}
	w, h := c.Size()
	hasWV := l.auth.wv != nil
	panelW := min(float32(onOff(hasWV, 780, 560)), w-48)
	panelH := min(float32(onOff(hasWV, 640, 440)), h-48)

	open := l.auth.open
	ui.DialogBase(c.Key("live-auth-dlg"), &open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(panelW).Height(panelH).Radius(14).Clip().Background(pal.popover).
			Border(1, pal.popoverBd).Shadow(0, 20, 52, -10, pal.cardShadow).Label(tl("直播平台账号管理"))
		dlgTheme := *c.Theme()
		dlgTheme.Background = pal.popover
		ui.Themed(c, &dlgTheme).Fill().Background(ui.Transparent).Children(func() {
			ui.Column(c).Fill().Children(func() {
				ui.Row(c.Key("live-auth-head")).Height(48).PaddingX(18).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tl("直播平台账号登录")).FontSize(15).FontWeight(700).TextColor(pal.strong)
					ui.Text(c, tl("登录后可解锁虎牙、斗鱼、B站原画蓝光码率与弹幕发送")).FontSize(12).TextColor(pal.muted).Grow(1).SingleLine()
					if iconButton(c.Key("live-auth-close"), iconClose, 15, pal.muted, "关闭").Clicked() {
						a.liveCloseAuthDialog()
					}
				})
				ui.Box(c).Height(1).Background(pal.hairline)

				// 4-platform status cards
				ui.Column(c.Key("live-auth-cards")).Padding(12, 18).Gap(8).Children(func() {
					for _, p := range livePlatforms {
						plat := p
						logged := a.livePlatformLoggedIn(l, plat)
						pCol := livePlatformColor(plat)
						ui.Row(c.Key("auth-row:"+string(plat))).Height(46).PaddingX(12).Gap(10).Radius(10).
							AlignItems(ui.Center).Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
							ui.Box(c).Height(24).PaddingX(8).Radius(6).Center().Background(pCol.Alpha(0.16)).Children(func() {
								ui.Text(c, tl(livePlatformLabel(plat))).FontSize(12).FontWeight(700).TextColor(pCol).SingleLine()
							})
							statusTxt := onOff(logged, "已登录", "未登录")
							ui.Text(c, tl(statusTxt)).FontSize(12.5).FontWeight(onOff(logged, 600, 400)).
								TextColor(onOff(logged, ui.Hex("#10b981"), pal.muted)).SingleLine()

							if plat == livepkg.PlatformBili {
								ui.Text(c, tl("复用 MyBili 账号会话")).FontSize(11.5).TextColor(pal.faint).SingleLine()
							} else if plat == livepkg.PlatformDouyin {
								ui.Text(c, tl("复用 MyDouyin 账号会话")).FontSize(11.5).TextColor(pal.faint).SingleLine()
							}
							ui.Spacer(c)

							switch plat {
							case livepkg.PlatformHuya, livepkg.PlatformDouyu:
								if ui.Button(c.Key("auth-web:"+string(plat)), tl("网页登录")).Clicked() {
									a.liveStartWebLogin(plat)
								}
								if ui.Button(c.Key("auth-paste:"+string(plat)), tl("粘贴 Cookie")).Clicked() {
									a.liveDestroyAuthWebView()
									l.auth.platform = plat
									l.auth.pasteOpen = !(l.auth.pasteOpen && l.auth.platform == plat)
									l.auth.errMsg = ""
								}
								if logged {
									if ui.Button(c.Key("auth-out:"+string(plat)), tl("退出登录")).Clicked() {
										a.liveLogoutPlatform(plat)
									}
								}
							case livepkg.PlatformBili:
								lbl := onOff(logged, "前往 MyBili 管理", "前往 MyBili 登录")
								if ui.Button(c.Key("auth-bili-jump"), tl(lbl)).Clicked() {
									a.liveCloseAuthDialog()
									a.switchMode(modeBili)
									if !logged {
										a.biliOpenLogin()
									}
								}
							case livepkg.PlatformDouyin:
								lbl := onOff(logged, "前往 MyDouyin 管理", "前往 MyDouyin 登录")
								if ui.Button(c.Key("auth-dy-jump"), tl(lbl)).Clicked() {
									a.liveCloseAuthDialog()
									a.switchMode(modeDouyin)
									if !logged {
										a.openLogin()
									}
								}
							}
						})
					}
				})

				if l.auth.pasteOpen && (l.auth.platform == livepkg.PlatformHuya || l.auth.platform == livepkg.PlatformDouyu) {
					plat := l.auth.platform
					ui.Column(c.Key("live-auth-paste-panel")).Padding(0, 18, 12, 18).Gap(8).Children(func() {
						ui.Text(c, tl("粘贴 "+livePlatformLabel(plat)+" 浏览器 Cookie、Copy as cURL 或 Cookie-Editor JSON：")).
							FontSize(12).TextColor(pal.muted)
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Row(c).Grow(1).MinWidth(0).Height(32).PaddingX(10).Radius(8).AlignItems(ui.Center).
								Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
								in := ui.TextInputBase(c.Key("live-auth-cookie-in"), &l.auth.cookieDraft).Bind(&l.auth.cookieBox).
									Grow(1).MinWidth(0).Placeholder(tl("name=value; ...")).FontSize(12).Label(tl("Cookie 输入框"))
								if in.Submitted() {
									a.liveImportCookieText(plat, l.auth.cookieDraft)
								}
							})
							if ui.Button(c.Key("live-auth-clip"), tl("从剪贴板导入")).Clicked() {
								clip := mygo.Clipboard.ReadText()
								l.auth.cookieDraft = clip
								a.liveImportCookieText(plat, clip)
							}
							if ui.Button(c.Key("live-auth-save-paste"), tl("确认保存")).Clicked() {
								a.liveImportCookieText(plat, l.auth.cookieDraft)
							}
						})
					})
				}

				if l.auth.errMsg != "" {
					ui.Row(c).Padding(0, 18, 8, 18).Children(func() {
						ui.Text(c, tl(l.auth.errMsg)).FontSize(12).TextColor(pal.accent)
					})
				}

				if l.auth.wv != nil {
					plat := l.auth.wvPlatform
					ui.Box(c).Height(1).Background(pal.hairline)
					ui.Row(c.Key("live-auth-wv-bar")).Height(38).PaddingX(18).Gap(8).AlignItems(ui.Center).Background(pal.raised).Children(func() {
						ui.Text(c, tl("正在网页登录 "+livePlatformLabel(plat)+"（扫码或密码登录后会自动识别，也可手动点击右侧保存）")).
							FontSize(12).TextColor(pal.muted).Grow(1).SingleLine()
						if ui.Button(c.Key("live-auth-wv-done"), tl("完成登录并保存")).Clicked() {
							a.liveFinishWebLoginNow(plat)
						}
						if ui.Button(c.Key("live-auth-wv-close"), tl("收起网页")).Clicked() {
							a.liveDestroyAuthWebView()
						}
					})
					ui.WebView(c.Key("live-auth-wv"), l.auth.wv).Grow(1)
				}
			})
		})
	})
	if !open && l.auth.open {
		a.liveCloseAuthDialog()
	}
}
