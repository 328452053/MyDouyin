// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// fqAuthUIState holds modal/form state for web session login, sidecar, and
// custom book source management inside fqApp.
type fqAuthUIState struct{}

func (a *app) fqDialogs(c *ui.Context) {}

func (a *app) fqModalOpen() bool { return false }

func (a *app) fqCloseDialogs() {}

func (a *app) fqTopRight(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	srcBtn := ui.ButtonBase(c.Key("fq-sources")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label(tl("书源"))
	srcBtn.Background(onOff(srcBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, pal.pillBorder).Children(func() {
		ui.Icon(c, iconLayers).Size(14, 14).TextColor(pal.text)
		ui.Text(c, tl("书源")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	if srcBtn.Clicked() {
		a.fqOpenSourcesDialog()
	}

	acctLabel := "账号"
	if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
		acctLabel = f.authStatus.Nickname
	}
	acctBtn := ui.ButtonBase(c.Key("fq-auth")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false)
	if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
		acctBtn.Label(rawStr(acctLabel))
	} else {
		acctBtn.Label(tl("账号"))
	}
	acctBtn.Background(onOff(acctBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, onOff(f.authStatus.Authenticated, pal.accent.Alpha(0.5), pal.pillBorder)).Children(func() {
		ui.Icon(c, iconUser).Size(14, 14).TextColor(onOff(f.authStatus.Authenticated, pal.accent, pal.text))
		if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
			rawText(c, acctLabel).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine().MaxWidth(96)
		} else {
			ui.Text(c, tl("账号")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		}
	})
	if acctBtn.Clicked() {
		a.fqOpenAuthDialog()
	}
}

func (a *app) fqNewSecretStore() fq.SecretStore {
	return fq.NewMemorySecretStore()
}

func (a *app) fqSettingsExtra(c *ui.Context, group func(string, func()), row func(string, string, func())) {
}

func (a *app) fqExportShelfAction() {
	a.toast = "书架导出将在账号与扩展更新中提供"
}

func (a *app) fqImportShelfAction() {
	a.toast = "书架导入将在账号与扩展更新中提供"
}

func (a *app) fqOpenAuthDialog() {
	a.openSettings(settingsChannels)
	a.toast = "网页账号登录将在账号与扩展更新中提供"
}

func (a *app) fqOpenSourcesDialog() {
	a.openSettings(settingsChannels)
	a.toast = "自定义书源管理将在账号与扩展更新中提供"
}

func (f *fqApp) fqAuthInputFocused(c *ui.Context) bool { return false }
