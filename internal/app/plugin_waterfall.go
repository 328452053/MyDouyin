package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

// plugin_waterfall.go is the desktop for a plugin whose manifest says
// "layout": "waterfall" (MyXHS), laid out as xiaohongshu.com: the plugin's
// channels in the sidebar (发现, 视频, and 我 once signed in), a row of tabs
// over each channel (its first filter's options), and the notes as a
// masonry of covers that keep their shape, each with its title, author and
// likes. A channel's notes come from BrowseCatalog with Kind set to the
// channel's id and the tab as that filter's value.

const (
	pluginWaterfallMinW   = 250 // 5 columns at a full-width window, as the site has
	pluginWaterfallMaxCol = 5
	pluginWaterfallGap    = 20
	pluginWaterfallFooter = 64 // title and author line under a cover, for balancing the columns
)

// pluginWaterfall holds a waterfall plugin's channels and their lists.
type pluginWaterfall struct {
	chans       []plugin.ChannelSpec
	chansAuth   int8 // the sign-in state chans were read for: 1 signed out, 2 signed in
	chansBusy   bool
	chanID      string
	tab         map[string]string
	lists       map[string]*pluginCardList
	scroll      ui.ScrollState
	scrollOwner string
	notes       map[string]*pluginNoteState // by work id (plugin_note.go)
}

func pluginIsWaterfall(p *pluginApp) bool {
	return p != nil && p.manifest.Layout == plugin.LayoutWaterfall
}

func pluginAuthState(p *pluginApp) int8 {
	return onOff(p.authInfo.SignedIn, int8(2), 1)
}

// waterfallChannels are the channels as last read from the plugin,
// or its manifest's before that.
func (p *pluginApp) waterfallChannels() []plugin.ChannelSpec {
	if len(p.wf.chans) > 0 {
		return p.wf.chans
	}
	return p.manifest.Channels
}

func (p *pluginApp) waterfallChannel() (plugin.ChannelSpec, bool) {
	chans := p.waterfallChannels()
	for _, ch := range chans {
		if ch.ID == p.wf.chanID {
			return ch, true
		}
	}
	if len(chans) > 0 {
		return chans[0], true
	}
	return plugin.ChannelSpec{}, false
}

// waterfallTabs is the channel's row of tabs: its first filter's key and options.
func waterfallTabs(ch plugin.ChannelSpec) (string, []plugin.FilterOption) {
	if len(ch.Filters) == 0 {
		return "", nil
	}
	return ch.Filters[0].Key, ch.Filters[0].Options
}

func (p *pluginApp) waterfallTab(ch plugin.ChannelSpec) string {
	if v, ok := p.wf.tab[ch.ID]; ok {
		return v
	}
	if _, opts := waterfallTabs(ch); len(opts) > 0 {
		return opts[0].Value
	}
	return ""
}

func (p *pluginApp) waterfallList(ch plugin.ChannelSpec) *pluginCardList {
	key := ch.ID + "\x00" + p.waterfallTab(ch)
	if p.wf.lists == nil {
		p.wf.lists = map[string]*pluginCardList{}
	}
	l := p.wf.lists[key]
	if l == nil {
		l = newPluginCardList()
		p.wf.lists[key] = l
	}
	return l
}

// pluginWaterfallEnsure reads the channels again when signing in or out
// changed them, and loads the shown list's first page.
func (a *app) pluginWaterfallEnsure(p *pluginApp) {
	if p.hasCap(plugin.CapCookieAuth) && !p.authChecked {
		return // the channels depend on it: 我 is there only signed in
	}
	if st := pluginAuthState(p); p.wf.chansAuth != st && !p.wf.chansBusy {
		a.pluginWaterfallLoadChannels(p, st)
	}
	ch, ok := p.waterfallChannel()
	if !ok {
		return
	}
	if l := p.waterfallList(ch); !l.loaded && !l.loading && l.err == "" {
		a.pluginWaterfallLoad(p, ch, false)
	}
}

func (a *app) pluginWaterfallLoadChannels(p *pluginApp, st int8) {
	p.wf.chansBusy = true
	inst := p.inst
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		specs, err := inst.Channels(ctx)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) {
				return
			}
			p.wf.chansBusy = false
			p.wf.chansAuth = st
			if err == nil && len(specs) > 0 {
				p.wf.chans = specs
			}
		})
	}()
}

func (a *app) pluginWaterfallLoad(p *pluginApp, ch plugin.ChannelSpec, more bool) {
	l := p.waterfallList(ch)
	if l.loading || p.inst == nil {
		return
	}
	reqPage := 1
	if more {
		if !l.hasMore {
			return
		}
		reqPage = max(1, l.page)
	} else {
		l.reset()
	}
	l.loading = true
	l.err = ""
	gen := l.gen
	q := plugin.BrowseQuery{Kind: ch.ID, Page: reqPage, Limit: pluginCatalogPageLimit}
	if key, _ := waterfallTabs(ch); key != "" {
		q.Filters = map[string]string{key: p.waterfallTab(ch)}
	}
	inst := p.inst
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		res, err := inst.BrowseCatalog(ctx, q)
		cancel()
		a.post(func() {
			if !a.pluginAlive(p) || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			added := l.appendUnique(res.Cards)
			l.page = reqPage + 1
			l.hasMore = res.HasMore && added > 0
		})
	}()
}

// pluginWaterfallSelect shows a channel, from the sidebar.
func (a *app) pluginWaterfallSelect(p *pluginApp, id string) {
	for len(p.stack) > 0 {
		a.pluginPopFor(p)
	}
	p.root = pluginRootWaterfall
	p.wf.chanID = id
	a.pluginEnsureLoadedFor(p)
}

// pluginWaterfallDockIcon picks a sidebar icon for a channel by its id.
func pluginWaterfallDockIcon(id string) *ui.SVG {
	switch id {
	case "explore", "home":
		return iconCompass
	case "video":
		return iconFilm
	case "me":
		return iconUser
	}
	return iconGrid
}

func (a *app) pluginWaterfallView(c *ui.Context, p *pluginApp) {
	ch, ok := p.waterfallChannel()
	if !ok {
		return
	}
	inset, innerW := a.pluginWaterfallInner(c, p)
	prefix := "pl-" + p.id + "-wf"
	l := p.waterfallList(ch)
	_, tabs := waterfallTabs(ch)
	cur := p.waterfallTab(ch)
	owner := ch.ID + "\x00" + cur
	if p.wf.scrollOwner != owner {
		p.wf.scrollOwner = owner
		p.wf.scroll = ui.ScrollState{}
	}

	a.registerBackToTopScroll(&p.wf.scroll)
	ui.Scroll(c.Key(prefix+"-scroll:"+owner)).Grow(1).Padding(8, inset+barGutter, 28, inset).Gap(18).
		TrackScroll(&p.wf.scroll).Children(func() {
		if len(tabs) > 0 {
			ui.Row(c.Key(prefix + "-tabs")).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
				for _, opt := range tabs {
					on := opt.Value == cur
					label := pluginFirstNonEmpty(opt.Label, opt.Value)
					b := ui.ButtonBase(c.Key(prefix + "-tab:" + ch.ID + ":" + opt.Value)).Height(36).PaddingX(16).Radius(18).
						AlignItems(ui.Center).FocusRing(false).Label(rawStr(label))
					hovered := b.Hovered()
					b.Background(onOff(on, pal.well, onOff(hovered, pal.hover, ui.Transparent))).Children(func() {
						rawText(c, label).FontSize(15).FontWeight(onOff(on, 600, 400)).
							TextColor(onOff(on, pal.strong, pal.muted)).SingleLine()
					})
					if b.Clicked() && !on {
						if p.wf.tab == nil {
							p.wf.tab = map[string]string{}
						}
						p.wf.tab[ch.ID] = opt.Value
						a.pluginEnsureLoadedFor(p)
					}
				}
			})
		}

		if len(l.items) == 0 {
			if pluginGuestRefused(p, l) {
				a.pluginWaterfallFoot(c, p, prefix+":"+owner, l, nil)
				return
			}
			a.pluginErrorBanner(c, prefix+":"+owner, l.err, func() { a.pluginWaterfallLoad(p, ch, false) })
			switch {
			case l.loading || !l.loaded && l.err == "":
				ui.Text(c, tl("正在加载笔记…")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
			case l.loaded:
				ui.Text(c, tl("这里还没有笔记")).FontSize(13.5).TextColor(pal.muted).Padding(20, 0)
			}
			return
		}
		a.pluginWaterfall(c, p, prefix+"-grid:"+owner, l.items, innerW)
		a.pluginWaterfallFoot(c, p, prefix+":"+owner, l, func() { a.pluginWaterfallLoad(p, ch, true) })
	})
}

// pluginWaterfallFoot ends a waterfall: the next page loads as it shows. A
// page the site refuses to a guest (its captcha after the first page) asks
// to sign in instead of showing the error.
func (a *app) pluginWaterfallFoot(c *ui.Context, p *pluginApp, key string, l *pluginCardList, onMore func()) {
	if pluginGuestRefused(p, l) {
		ui.Row(c.Key(key+":login")).Justify(ui.Center).Gap(12).AlignItems(ui.Center).Padding(12, 0).Children(func() {
			ui.Text(c, tl("登录后继续浏览更多笔记")).FontSize(13).TextColor(pal.muted)
			if ui.Button(c.Key(key+":login-btn"), tl("登录")).Clicked() {
				a.pluginOpenAuth(p)
			}
		})
		return
	}
	a.pluginErrorBanner(c, key+":more", l.err, onMore)
	a.pluginLoadMoreBtn(c, key, &l.auto, len(l.items), l.loading, l.hasMore, l.err, onMore)
}

// pluginGuestRefused: the list failed for a guest of a plugin one can sign
// in to, which on xiaohongshu.com is its captcha; signing in is the way on.
func pluginGuestRefused(p *pluginApp, l *pluginCardList) bool {
	return l.err != "" && !p.authInfo.SignedIn && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth))
}

// pluginWaterfallAspect is a cover's width over height as the waterfall
// draws it: the card's own shape, no taller than 3:4 nor wider than 4:3
// (as on the site), 3:4 when unknown.
func pluginWaterfallAspect(card plugin.CatalogCard) float32 {
	r := float32(card.PosterAspect)
	if r <= 0 {
		return 0.75
	}
	return max(0.75, min(4.0/3, r))
}

// pluginWaterfall lays cards out in columns, each card going to the column
// that is shortest so far, so the columns end about level.
func (a *app) pluginWaterfall(c *ui.Context, p *pluginApp, key string, cards []plugin.CatalogCard, innerW float32) {
	gap := float32(pluginWaterfallGap)
	cols := max(2, min(pluginWaterfallMaxCol, int((innerW+gap)/(pluginWaterfallMinW+gap))))
	colW := (innerW - gap*float32(cols-1)) / float32(cols)
	columns := make([][]int, cols)
	heights := make([]float32, cols)
	for i, card := range cards {
		shortest := 0
		for j := range heights {
			if heights[j] < heights[shortest] {
				shortest = j
			}
		}
		columns[shortest] = append(columns[shortest], i)
		heights[shortest] += colW/pluginWaterfallAspect(card) + pluginWaterfallFooter + gap
	}
	ui.Row(c.Key(key)).Gap(gap).AlignItems(ui.Start).Children(func() {
		for j, idx := range columns {
			ui.Column(c.Key(fmt.Sprintf("%s:col:%d", key, j))).Width(colW).Gap(gap + 4).Children(func() {
				for _, i := range idx {
					a.pluginNoteCard(c, p, fmt.Sprintf("%s:%d:%s", key, i, cards[i].ID), cards[i], colW)
				}
			})
		}
	})
}

// pluginNoteCard is one note in the waterfall: its cover (▶ on a video), a
// title of up to two lines, the author's avatar and name, and the likes.
func (a *app) pluginNoteCard(c *ui.Context, p *pluginApp, key string, card plugin.CatalogCard, w float32) {
	title := pluginFirstNonEmpty(card.Title, card.ID)
	btn := ui.ButtonBase(c.Key(key)).Column().Width(w).Gap(8).AlignItems(ui.Stretch).FocusRing(false).Label(rawStr(title))
	a.coverMenu(btn, p.img, card.PosterURL, p.id, title, card.ID)
	hovered := btn.Hovered()
	btn.Children(func() {
		cover := ui.Box(c.Key(key + ":cover")).Width(w).Height(w / pluginWaterfallAspect(card)).Radius(14).Clip().Background(pal.well)
		if hovered {
			cover.Shadow(0, 10, 24, -8, pal.cardShadow)
		}
		cover.Children(func() {
			if p.img != nil && card.PosterURL != "" {
				if bmp := p.img.getSized(card.PosterURL, coverEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
			if card.ContentKind != plugin.ContentKindGallery {
				ui.Box(c).Absolute().Top(10).Right(10).Size(24, 24).Radius(12).Center().Background(ui.RGBA(0, 0, 0, 0.42)).Children(func() {
					ui.Icon(c, iconPlay).Size(11, 11).TextColor(white)
				})
			}
		})
		rawText(c, title).FontSize(14).FontWeight(500).LineHeight(1.4).MaxLines(2).Padding(0, 4).
			TextColor(onOff(hovered, pal.accent, pal.strong))
		ui.Row(c).Gap(6).AlignItems(ui.Center).Padding(0, 4).Children(func() {
			ui.Box(c).Size(20, 20).Radius(10).Clip().Background(pal.well).Children(func() {
				if p.img != nil && card.AvatarURL != "" {
					if bmp := p.img.getSized(card.AvatarURL, 64); bmp != nil {
						ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover)
					}
				}
			})
			author := ""
			if len(card.Actors) > 0 {
				author = strings.TrimSpace(card.Actors[0])
			}
			rawText(c, author).FontSize(12.5).TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
			ui.Icon(c, iconHeart).Size(14, 14).TextColor(pal.muted)
			rawText(c, fqFormatCompactCount(int64(card.HeatValue))).FontSize(12.5).TextColor(pal.muted).SingleLine()
		})
	})
	if btn.Clicked() {
		a.pluginOpenCardFor(p, card)
	}
}

// pluginSideW is a waterfall plugin's sidebar, kept open down the left as on
// xiaohongshu.com, rather than the floating dock of the other modes.
const pluginSideW = 200

// pluginContentLeft is where a plugin's pages start: past the waterfall
// sidebar, or the dock's.
func (a *app) pluginContentLeft(p *pluginApp) float32 {
	if pluginIsWaterfall(p) {
		return pluginSideW
	}
	return a.pageLeft()
}

// pluginWaterfallSidebar is the site's sidebar: the plugin's channels, 历史,
// and at the foot a 登录 button until one signs in.
func (a *app) pluginWaterfallSidebar(c *ui.Context, p *pluginApp, winH float32) {
	prefix := "pl-" + p.id + "-side"
	chans := p.waterfallChannels()
	cur, _ := p.waterfallChannel()
	const rowH, top = 48, float32(topBarHeight + 8)
	a.dockFrameRect = dockFrameMetrics{key: prefix, top: top, bottom: top + float32(len(chans)+1)*(rowH+4), winH: winH, shown: true}
	row := func(key string, icon *ui.SVG, label string, on bool) bool {
		b := ui.ButtonBase(c.Key(prefix+":"+key)).Row().Height(rowH).Radius(rowH/2).Padding(0, 12, 0, 16).Gap(12).
			AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(tl(label))
		b.Background(onOff(on, pal.well, onOff(b.Hovered(), pal.hover, ui.Transparent))).Children(func() {
			ui.Icon(c, icon).Size(22, 22).TextColor(onOff(on, pal.strong, pal.text))
			ui.Text(c, tl(label)).FontSize(16).FontWeight(onOff(on, 600, 500)).TextColor(onOff(on, pal.strong, pal.text)).SingleLine()
		})
		return b.Clicked()
	}
	ui.Column(c.Key(prefix)).Absolute().Left(0).Top(top).Bottom(0).Width(pluginSideW).Padding(0, 16, 24, 20).Gap(4).ZIndex(30).Children(func() {
		for _, ch := range chans {
			if row("ch:"+ch.ID, pluginWaterfallDockIcon(ch.ID), pluginFirstNonEmpty(ch.Title, ch.ID), len(p.stack) == 0 && ch.ID == cur.ID) {
				a.pluginWaterfallSelect(p, ch.ID)
			}
		}
		if row("hist", iconHistory, "历史", a.hubUI.open) {
			a.openHubHistory()
		}
		ui.Box(c).Grow(1)
		if !p.authInfo.SignedIn && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth)) {
			b := ui.ButtonBase(c.Key(prefix + ":login")).Height(rowH).Radius(rowH / 2).Center().FocusRing(false).Label(tl("登录"))
			b.Background(onOff(b.Hovered(), pal.accent.Alpha(0.88), pal.accent)).Children(func() {
				ui.Text(c, tl("登录")).FontSize(16).FontWeight(600).TextColor(white)
			})
			if b.Clicked() {
				a.pluginOpenAuth(p)
			}
		}
	})
}

// pluginWaterfallInner is the width a waterfall's columns share, and the
// side margin around them.
func (a *app) pluginWaterfallInner(c *ui.Context, p *pluginApp) (inset, inner float32) {
	w, _ := a.roomSize(c)
	inset = 24
	return inset, max(360, w-a.pluginContentLeft(p)-2*inset-barGutter)
}

// pluginWaterfallSearchField centers the site's wider search pill over the
// notes, between the top bar's left and right groups.
func (a *app) pluginWaterfallSearchField(c *ui.Context, p *pluginApp) (left, width float32) {
	w, _ := a.roomSize(c)
	l, r := a.topLeftEnd, a.topRightX
	if l <= 0 {
		l = brandBarLeft() + 150
	}
	if r <= 0 {
		r = w - 330
	}
	l, r = l+topGap, r-topGap
	mid := (w + a.pluginContentLeft(p)) / 2
	width = min(600, 2*min(mid-l, r-mid))
	if width >= 260 {
		return mid - width/2, width
	}
	width = max(0, min(600, r-l))
	return r - width, width
}
