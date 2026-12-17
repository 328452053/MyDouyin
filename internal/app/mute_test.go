package app

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func (m *fakeMusic) volume() float64 { m.mu.Lock(); defer m.mu.Unlock(); return m.vol }

// mutePage is 推荐 with n short videos, each with music that keeps the
// volume it was given.
func mutePage(n int) (*page, []*fakeMusic) {
	p := stub("推荐", n)
	var music []*fakeMusic
	for i, s := range p.list {
		s.v.ID = string(rune('A' + i))
		m := &fakeMusic{}
		s.music = m
		music = append(music, m)
	}
	return p, music
}

// #981: 应用静音's key silences every mode's player, the volumes kept, and
// they stay silent through a change of video; pressed again, each has its
// sound back, a pane muted before still muted.
func TestMute981AppKeyAcrossModes(t *testing.T) {
	t.Parallel()
	p, music := mutePage(3)
	a := withRoots(&app{pages: []*page{p}, volume: 0.8})
	a.split.sideMuted = true // a pane muted before stays muted after
	bw := &biliWindow{app: a, volume: 0.5}
	key := keyCombo{ui.Alt | ui.Shift, ui.KeyM}
	a.bindKey(actAppMute, key)
	tt := newTester(a)
	tt.Frame()

	tt.Key(key.mods, key.key)
	tt.Frame()
	if !a.globalMute || a.volume != 0.8 || a.muted {
		t.Fatalf("after the key: global %v volume %g muted %v; want on at 0.8 unmuted", a.globalMute, a.volume, a.muted)
	}
	for m := range appMode(modeCount) {
		if g, muted := a.sound(m); g != 0 || !muted {
			t.Fatalf("%v under 全局静音 plays at %g muted %v", m, g, muted)
		}
	}
	if g, muted := bw.sound(); g != 0 || !muted {
		t.Fatalf("a detached B 站 window plays at %g muted %v", g, muted)
	}
	for i, m := range music {
		if m.volume() != 0 {
			t.Fatalf("video %d plays at %g", i, m.volume())
		}
	}
	tt.Key(0, ui.KeyS)
	tt.Frame()
	if a.cur().idx != 1 || a.loudness() != 0 || music[1].volume() != 0 {
		t.Fatalf("next video: at %d, loudness %g, its music at %g; want 1 silent", a.cur().idx, a.loudness(), music[1].volume())
	}

	tt.Key(key.mods, key.key)
	tt.Frame()
	if a.globalMute || a.loudness() != 0.8 || music[1].volume() != 0.8 {
		t.Fatalf("pressed again: global %v loudness %g music %g; want off at 0.8", a.globalMute, a.loudness(), music[1].volume())
	}
	if g, muted := bw.sound(); g != 0.5 || muted {
		t.Fatalf("the B 站 window back at %g muted %v; want 0.5", g, muted)
	}
	a.split.on, a.split.side = true, modeBili
	if g, muted := a.sound(modeBili); g != 0 || !muted {
		t.Fatalf("the side pane muted before: %g muted %v", g, muted)
	}
	if g, muted := a.sound(modeHongguo); g != 0.8 || muted {
		t.Fatalf("红果 back at %g muted %v; want 0.8", g, muted)
	}
}

// #981: turning the volume up under 全局静音 changes it for after, from the
// volume set rather than from silence, and keeps the sound off.
func TestMute981NudgeKeepsVolume(t *testing.T) {
	t.Parallel()
	a := &app{volume: 0.7}
	a.setGlobalMute(true)
	a.nudgeVolume(0.1)
	if !a.globalMute || a.volume != 0.8 || a.loudness() != 0 {
		t.Fatalf("nudged: global %v volume %g loudness %g; want on at 0.8, silent", a.globalMute, a.volume, a.loudness())
	}
	a.setGlobalMute(false)
	if a.loudness() != 0.8 {
		t.Fatalf("after: %g; want 0.8", a.loudness())
	}
}

// #981: 全局静音 / 取消静音 is unbound by default; bound, it takes its key
// system wide, which toggles 全局静音 with the window in the background, and
// the settings keep it until 恢复默认.
func TestMute981GlobalHotkey(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "settings.json")
	host := newFakeGlobalShortcutHost()
	a := withRoots(&app{pages: []*page{stub("推荐", 1)}, globalKeys: host})
	a.loadSettings(file)
	a.setVolume(0.6, false)
	t.Cleanup(a.settingsSave.cancel)
	if len(a.bound(actGlobalMute).combos) != 0 || len(a.bound(actAppMute).combos) != 0 || len(host.callbacks) != 0 {
		t.Fatalf("defaults: 全局静音 %q 应用静音 %q registered %v", a.bound(actGlobalMute).name, a.bound(actAppMute).name, host.callbacks)
	}

	a.keyRec = &keyRecording{id: actGlobalMute, other: actNone}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyM})
	if a.keyRec == nil || len(host.callbacks) != 0 {
		t.Fatalf("plain M taken system wide: %v", host.callbacks)
	}
	a.recordKey(ui.InputEvent{Kind: ui.InputKeyDown, Mods: ui.Ctrl | ui.Alt, Key: ui.KeyM})
	cb := host.callbacks["Ctrl+Alt+M"]
	if a.keyRec != nil || cb == nil {
		t.Fatalf("Ctrl+Alt+M not registered: %v", host.callbacks)
	}
	cb()
	if !a.globalMute || a.loudness() != 0 {
		t.Fatalf("hotkey: global %v loudness %g", a.globalMute, a.loudness())
	}
	cb()
	if a.globalMute || a.loudness() != 0.6 {
		t.Fatalf("hotkey again: global %v loudness %g; want 0.6", a.globalMute, a.loudness())
	}

	flushTestSettings(t, a)
	nextHost := newFakeGlobalShortcutHost()
	next := &app{globalKeys: nextHost}
	next.loadSettings(file)
	t.Cleanup(next.settingsSave.cancel)
	if nextHost.callbacks["Ctrl+Alt+M"] == nil {
		t.Fatalf("read back: %v registered %v", next.keyOverrides, nextHost.callbacks)
	}
	next.resetKeys()
	if len(nextHost.callbacks) != 0 || len(next.bound(actGlobalMute).combos) != 0 {
		t.Fatalf("恢复默认 left %v", nextHost.callbacks)
	}
}
