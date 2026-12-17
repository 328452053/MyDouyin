package app

import "github.com/egoist/mygo/ui"

// globalMuteKeyNote is what 快捷键 says of 全局静音 / 取消静音's key.
const globalMuteKeyNote = "静音或恢复全部模式与窗口的声音；在别的程序里也能按"

// appMuteKeyNote is what 快捷键 says of 应用静音 / 取消静音's key.
const appMuteKeyNote = "静音全部模式、小窗和独立播放窗口，切视频、切模式仍静音；再按恢复各自原来的音量"

// setGlobalMute silences every player the app has, in every mode, 小窗, 分屏
// and detached window, or gives each back its sound (#981). loudness, sound
// and the detached windows' gains read globalMute, so each player's own
// volume and mute stay as they were, and what opens meanwhile opens silent.
func (a *app) setGlobalMute(on bool) {
	a.globalMute = on
	a.setVolume(a.volume, a.muted) // the main window's players, 分屏's and B 站's windows
	for _, lw := range a.liveWindows() {
		lw.cell.applyVolume(lw.cell.volume, lw.cell.muted)
	}
	a.toast = onOff(on, "已全局静音", "已取消全局静音")
	a.redraw()
}

func (a *app) toggleGlobalMute() { a.setGlobalMute(!a.globalMute) }

// appMuteKeys registers 应用静音 / 取消静音's keys on the window c draws: the
// main window, 小窗 or a detached player's, after that window's own keys.
func (a *app) appMuteKeys(c *ui.Context) {
	for _, k := range a.bound(actAppMute).combos {
		c.OnShortcut(k.mods, k.key, func() {
			if !c.ShortcutRepeated() {
				a.toggleGlobalMute()
			}
		})
	}
}
