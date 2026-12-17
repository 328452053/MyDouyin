package app

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/plugin"
)

// plugin_reader_home.go lays a reader plugin's home out like weread.qq.com:
// its logo over a centered search field with the hot searches beneath, then
// the plugin's sections, rankings as numbered panels two to a row.

const pluginRankRows = 10

// pluginReaderHero is the top of a reader plugin's home.
func (a *app) pluginReaderHero(c *ui.Context, p *pluginApp, innerW float32) {
	prefix := "pl-" + p.id
	var chips *plugin.FeedSection
	for i := range p.homeSections {
		if p.homeSections[i].Type == "chips" {
			chips = &p.homeSections[i]
			break
		}
	}
	ui.Column(c.Key(prefix+"-hero")).FillWidth().AlignItems(ui.Center).Gap(18).Padding(28, 0, 8, 0).Children(func() {
		ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
			if bmp := defaultPluginLogo(p.id); bmp != nil {
				ui.Image(c, bmp).Width(40).Height(40).Radius(10)
			}
			rawText(c, p.manifest.Label).FontSize(28).FontWeight(700).TextColor(pal.strong)
		})

		focused := c.Focused(p.heroBox)
		ui.Row(c.Key(prefix+"-hero-search")).Width(min(640, innerW)).Height(52).Radius(26).
			Padding(0, 8, 0, 22).Gap(10).AlignItems(ui.Center).
			Background(onOff(focused, pal.searchFocus, pal.searchTint)).
			Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).
			Shadow(0, 10, 28, -12, pal.searchShadow).Children(func() {
			ui.Icon(c, iconSearch).Size(18, 18).TextColor(pal.muted)
			in := ui.TextInputBase(c.Key(prefix+"-hero-input"), &p.heroQuery).Bind(&p.heroBox).Grow(1).MinWidth(0).
				Placeholder(tl(p.searchPlaceholder())).FontSize(15.5).Label(tl("搜索 " + p.displayLabel()))
			if in.Submitted() {
				a.pluginSearchFor(p, p.heroQuery)
			}
			if ui.Button(c.Key(prefix+"-hero-go"), tl("搜索")).Disabled(strings.TrimSpace(p.heroQuery) == "").Clicked() {
				a.pluginSearchFor(p, p.heroQuery)
			}
		})

		if chips != nil && len(chips.Cards) > 0 {
			ui.Row(c.Key(prefix + "-hero-chips")).Wrap().Justify(ui.Center).Gap(10).AlignItems(ui.Center).MaxWidth(min(760, innerW)).Children(func() {
				rawText(c, chips.Title).FontSize(13).TextColor(pal.muted)
				a.pluginChips(c, p, prefix+"-hero-chip", chips.Cards)
			})
		}

		if p.authChecked && !p.authLoading && !p.authInfo.SignedIn && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth)) {
			ui.Row(c.Key(prefix + "-hero-login")).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tl("登录后同步你的书架和阅读进度")).FontSize(12.5).TextColor(pal.muted)
				if ui.Button(c.Key(prefix+"-home-login-btn"), tl(onOff(pluginQRCapable(p), "扫码登录", "去登录 / 导入 Cookie"))).Clicked() {
					a.pluginOpenAuth(p)
				}
			})
		}
	})
}

// pluginChips are search shortcuts: each searches its card's title.
func (a *app) pluginChips(c *ui.Context, p *pluginApp, key string, cards []plugin.CatalogCard) {
	for i, card := range cards {
		title := strings.TrimSpace(card.Title)
		if title == "" {
			continue
		}
		chip := ui.ButtonBase(c.Key(key + ":" + strconv.Itoa(i))).Height(32).PaddingX(14).Radius(16).
			AlignItems(ui.Center).FocusRing(false).Label(rawStr(title))
		hovered := chip.Hovered()
		chip.Background(onOff(hovered, pal.pillHoverBg, pal.pillBg)).Border(1, pal.pillBorder).Children(func() {
			rawText(c, title).FontSize(13).TextColor(onOff(hovered, pal.accent, pal.text)).SingleLine().MaxWidth(220)
		})
		if chip.Clicked() {
			p.heroQuery = title
			a.pluginSearchFor(p, title)
		}
	}
}

// pluginChipRow is a chips section outside the reader hero.
func (a *app) pluginChipRow(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection) {
	ui.Row(c.Key(key)).Wrap().Gap(10).AlignItems(ui.Center).Children(func() {
		rawText(c, pluginFirstNonEmpty(sec.Title, sec.ID)).FontSize(13).TextColor(pal.muted)
		a.pluginChips(c, p, key+":chip", sec.Cards)
	})
}

// pluginRankRow lays out up to two ranking sections side by side.
func (a *app) pluginRankRow(c *ui.Context, p *pluginApp, key string, secs []plugin.FeedSection, innerW float32) {
	gap := float32(pluginPosterGap)
	panelW := (innerW - gap) / 2
	if innerW < 760 {
		panelW = innerW // too narrow for two: stack them
	}
	ui.Row(c.Key(key)).Wrap().Gap(gap).AlignItems(ui.Start).Children(func() {
		for i, sec := range secs {
			a.pluginRankPanel(c, p, fmt.Sprintf("%s:%d:%s", key, i, sec.ID), sec, panelW)
		}
	})
}

func (a *app) pluginRankPanel(c *ui.Context, p *pluginApp, key string, sec plugin.FeedSection, w float32) {
	ui.Column(c.Key(key)).Width(w).Padding(18, 16, 12, 16).Gap(4).Radius(14).
		Background(pal.raised).Border(1, pal.cardBorder).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.End).Padding(0, 4, 8, 4).Children(func() {
			rawText(c, pluginFirstNonEmpty(sec.Title, sec.ID)).FontSize(17).FontWeight(700).TextColor(pal.accent)
			if s := strings.TrimSpace(sec.Subtitle); s != "" {
				rawText(c, s).FontSize(12).TextColor(pal.muted).SingleLine().Shrink(1).MinWidth(0)
			}
		})
		for i, card := range sec.Cards[:min(pluginRankRows, len(sec.Cards))] {
			a.pluginRankItem(c, p, fmt.Sprintf("%s:%d:%s", key, i, card.ID), i+1, card)
		}
	})
}

func (a *app) pluginRankItem(c *ui.Context, p *pluginApp, key string, rank int, card plugin.CatalogCard) {
	title := pluginFirstNonEmpty(card.Title, card.ID)
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(76).Padding(0, 6).Gap(12).Radius(10).
		AlignItems(ui.Center).FocusRing(false).Label(rawStr(title))
	if p != nil {
		a.coverMenu(row, p.img, card.PosterURL, p.id, title, card.ID)
	}
	hovered := row.Hovered()
	row.Background(onOff(hovered, pal.hover, ui.Transparent)).Children(func() {
		rawText(c, strconv.Itoa(rank)).Width(26).FontSize(onOff(rank <= 3, float32(19), 16)).FontWeight(800).
			TextColor(onOff(rank <= 3, pal.accent, pal.muted)).TextAlign(ui.Center)
		ui.Box(c).Width(44).Height(62).Radius(4).Clip().Background(pal.well).Children(func() {
			if p != nil && p.img != nil && card.PosterURL != "" {
				if bmp := p.img.getSized(card.PosterURL, coverEdge); bmp != nil {
					ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
				}
			}
		})
		ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			rawText(c, title).FontSize(14).FontWeight(600).TextColor(onOff(hovered, pal.accent, pal.strong)).SingleLine()
			var sub []string
			if len(card.Actors) > 0 && strings.TrimSpace(card.Actors[0]) != "" {
				sub = append(sub, strings.TrimSpace(card.Actors[0]))
			}
			if r := strings.TrimSpace(card.Remarks); r != "" {
				sub = append(sub, r)
			}
			if len(sub) > 0 {
				rawText(c, strings.Join(sub, " · ")).FontSize(12).TextColor(pal.muted).SingleLine()
			}
		})
	})
	if row.Clicked() {
		a.pluginOpenCardFor(p, card)
	}
}
