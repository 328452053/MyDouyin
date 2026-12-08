package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	mygonetproxy "github.com/egoist/mygo/netproxy"
	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	livepkg "douyin/internal/live"
	"douyin/internal/live/livehub"
	"douyin/internal/tiktok"
)

const (
	liveFollowsFile      = "live-follows.json"
	liveHuyaCookiesFile  = "huya-cookies.json"
	liveDouyuCookiesFile = "douyu-cookies.json"

	liveAutoGroupValue    = "__auto__"
	liveStatusPollEvery   = 90 * time.Second
	livePauseSuspendAfter = 10 * time.Second
	livePauseRefreshAfter = 60 * time.Second
	liveOccludeGrace      = 8 * time.Second
	liveMaxCellMessages   = 300
)

type liveGridLayout string

const (
	liveLayout1x1    liveGridLayout = "1x1"
	liveLayout1x2    liveGridLayout = "1x2"
	liveLayout2x1    liveGridLayout = "2x1"
	liveLayout1Plus2 liveGridLayout = "1+2"
	liveLayout2x2    liveGridLayout = "2x2"
)

var allLiveLayouts = []liveGridLayout{
	liveLayout1x1,
	liveLayout1x2,
	liveLayout2x1,
	liveLayout1Plus2,
	liveLayout2x2,
}

func (ly liveGridLayout) visibleCount() int {
	switch ly {
	case liveLayout1x2, liveLayout2x1:
		return 2
	case liveLayout1Plus2:
		return 3
	case liveLayout2x2:
		return 4
	default:
		return 1
	}
}

func (ly liveGridLayout) description() string {
	switch ly {
	case liveLayout1x2:
		return "左右双屏 (1x2)"
	case liveLayout2x1:
		return "上下双屏 (2x1)"
	case liveLayout1Plus2:
		return "主副三屏 (1+2)"
	case liveLayout2x2:
		return "四宫格同看 (2x2)"
	default:
		return "单屏专注 (1x1)"
	}
}

var livePlatforms = []livepkg.Platform{
	livepkg.PlatformHuya,
	livepkg.PlatformDouyu,
	livepkg.PlatformBili,
	livepkg.PlatformDouyin,
}

func livePlatformLabel(p livepkg.Platform) string {
	switch p {
	case livepkg.PlatformHuya:
		return "虎牙"
	case livepkg.PlatformDouyu:
		return "斗鱼"
	case livepkg.PlatformBili:
		return "B站"
	case livepkg.PlatformDouyin:
		return "抖音"
	default:
		return "网页"
	}
}

func livePlatformColor(p livepkg.Platform) ui.Color {
	switch p {
	case livepkg.PlatformHuya:
		return ui.Hex("#ff8800")
	case livepkg.PlatformDouyu:
		return ui.Hex("#ff5d23")
	case livepkg.PlatformBili:
		return biliAccent
	case livepkg.PlatformDouyin:
		return douyinAccent
	default:
		return liveAccent
	}
}

func liveEncodeHubID(p livepkg.Platform, roomID string) string {
	pStr := strings.TrimSpace(string(p))
	rStr := strings.TrimSpace(roomID)
	if pStr == "" || rStr == "" {
		return ""
	}
	return pStr + ":" + rStr
}

func liveDecodeHubID(id string) (livepkg.Platform, string, bool) {
	rawP, rawR, ok := strings.Cut(strings.TrimSpace(id), ":")
	if !ok {
		return "", "", false
	}
	p := livepkg.Platform(strings.ToLower(strings.TrimSpace(rawP)))
	r := strings.TrimSpace(rawR)
	if !livepkg.IsLivePlatform(p) || r == "" {
		return "", "", false
	}
	return p, r, true
}

// liveService is satisfied directly by *livehub.Hub; tests may wrap or stub it
// for deterministic offline multi-platform stream and danmaku verification.
type liveService interface {
	ResolveInput(ctx context.Context, raw string, fallback livepkg.Platform) (livepkg.ParsedInput, error)
	CheckStatus(ctx context.Context, platform livepkg.Platform, roomID string) (livepkg.RoomStatus, error)
	CheckStatuses(ctx context.Context, channels []livepkg.Channel) map[string]livepkg.RoomStatus
	ResolveStream(ctx context.Context, req livepkg.StreamRequest) (livepkg.StreamPlan, error)
	ConnectDanmaku(ctx context.Context, platform livepkg.Platform, roomID string, onMsg func(livepkg.DanmakuMsg)) error
	CanSendDanmaku(platform livepkg.Platform) bool
	SendDanmaku(ctx context.Context, platform livepkg.Platform, roomID, text string) error
}

// liveApp holds all runtime state for MyLive (modeLive).
type liveApp struct {
	hub        *livehub.Hub
	svc        liveService
	follows    *livepkg.FollowStore
	httpClient *http.Client
	img        *images
	err        string

	cookieMu       sync.RWMutex
	huyaCookieStr  string
	douyuCookieStr string
	huyaLoggedIn   bool
	douyuLoggedIn  bool

	// Multi-pane stage state
	layout        liveGridLayout
	colPct        float32 // 20..80 (percent for SplitPercent; 50 = 0.5 ratio)
	rowPct        float32 // 20..80 (percent for SplitVerticalPercent; 50 = 0.5 ratio)
	focusedSlot   int     // 0..3
	maximizedSlot int     // -1 = none, 0..3 = temporarily maximized cell
	soloSlot      int     // -1 = off, 0..3 = solo audio slot
	globalMuted   bool
	autoHighest   bool
	danmakuOn     bool
	chatOpen      bool
	dmMenuOpen    bool
	cells         [4]liveCell

	// Sidebar state
	sidebarCollapsed bool
	rawInput         string
	inputBox         ui.Handle
	addOptsOpen      bool
	customName       string
	nameBox          ui.Handle
	inputPlatform    livepkg.Platform // "" = auto
	inputGroup       string        // liveAutoGroupValue = auto
	pendingRoomID    string
	resolving        bool
	resolveGen       int
	inputHint        string

	searchQuery    string
	searchBox      ui.Handle
	platformFilter livepkg.Platform // "" = all
	groupFilter    string        // "全部" = all
	onlyLive       bool
	sortCustom     bool
	channelList    ui.ListState

	addingGroup      bool
	newGroupName     string
	newGroupBox      ui.Handle
	renamingGroup    string
	renameGroupValue string
	renameGroupBox   ui.Handle

	editingChanID    string
	editingChanName  string
	editingChanBox   ui.Handle
	editingChanGroup string

	// Live status polling
	statuses      map[string]livepkg.RoomStatus
	checking      bool
	checkGen      int
	lastCheckAt   time.Time
	initialLoaded bool
	modeSuspended bool

	// Auth modal state (live_hub_auth.go)
	auth liveAuthUI
}

func newLiveApp() *liveApp {
	l := &liveApp{
		layout:        liveLayout1x1,
		colPct:        50,
		rowPct:        50,
		focusedSlot:   0,
		maximizedSlot: -1,
		soloSlot:      -1,
		autoHighest:   true,
		danmakuOn:     true,
		inputGroup:    liveAutoGroupValue,
		groupFilter:   "全部",
		statuses:      map[string]livepkg.RoomStatus{},
	}
	for i := range l.cells {
		l.cells[i] = liveCell{
			idx:       i,
			volume:    1.0,
			muted:     i > 0, // slot 0 audible by default; slots 1..3 start muted so multi-open doesn't blast 4 streams at once
			videoFit:  "contain",
			danmakuOn: true,
		}
	}
	return l
}

func (a *app) liveDir() string {
	if a.settingsFile == "" {
		return ""
	}
	return filepath.Dir(a.settingsFile)
}

func (a *app) liveFollowsPath() string {
	dir := a.liveDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, liveFollowsFile)
}

func (a *app) liveCookiePath(p livepkg.Platform) string {
	dir := a.liveDir()
	if dir == "" {
		return ""
	}
	switch p {
	case livepkg.PlatformHuya:
		return filepath.Join(dir, liveHuyaCookiesFile)
	case livepkg.PlatformDouyu:
		return filepath.Join(dir, liveDouyuCookiesFile)
	default:
		return ""
	}
}

func parseCookieHeaderFromBytes(raw []byte) (header string, loggedIn bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", false
	}
	var list []dy.Cookie
	if json.Unmarshal([]byte(trimmed), &list) == nil && len(list) > 0 {
		return formatCookiePairs(list)
	}
	var env struct {
		Cookie  string      `json:"cookie"`
		Cookies []dy.Cookie `json:"cookies"`
	}
	if json.Unmarshal([]byte(trimmed), &env) == nil {
		if len(env.Cookies) > 0 {
			return formatCookiePairs(env.Cookies)
		}
		if s := strings.TrimSpace(env.Cookie); s != "" {
			return s, true
		}
	}
	if parsed, err := tiktok.ParseImportedCookies(trimmed); err == nil && len(parsed) > 0 {
		return formatCookiePairs(parsed)
	}
	if strings.Contains(trimmed, "=") && !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return trimmed, true
	}
	return "", false
}

func formatCookiePairs(list []dy.Cookie) (string, bool) {
	seen := make(map[string]bool, len(list))
	parts := make([]string, 0, len(list))
	for _, ck := range list {
		name := strings.TrimSpace(ck.Name)
		val := strings.TrimSpace(ck.Value)
		if name == "" || val == "" || seen[name] {
			continue
		}
		seen[name] = true
		parts = append(parts, name+"="+val)
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "; "), true
}

func (l *liveApp) reloadDiskCookies(a *app) {
	var hyStr, dyuStr string
	var hyIn, dyuIn bool
	if p := a.liveCookiePath(livepkg.PlatformHuya); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			hyStr, hyIn = parseCookieHeaderFromBytes(b)
		}
	}
	if p := a.liveCookiePath(livepkg.PlatformDouyu); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			dyuStr, dyuIn = parseCookieHeaderFromBytes(b)
		}
	}
	l.cookieMu.Lock()
	l.huyaCookieStr, l.huyaLoggedIn = hyStr, hyIn
	l.douyuCookieStr, l.douyuLoggedIn = dyuStr, dyuIn
	l.cookieMu.Unlock()
}

func (l *liveApp) huyaCookies() string {
	l.cookieMu.RLock()
	defer l.cookieMu.RUnlock()
	return l.huyaCookieStr
}

func (l *liveApp) douyuCookies() string {
	l.cookieMu.RLock()
	defer l.cookieMu.RUnlock()
	return l.douyuCookieStr
}

func (a *app) livePlatformLoggedIn(l *liveApp, p livepkg.Platform) bool {
	if l == nil {
		return false
	}
	switch p {
	case livepkg.PlatformHuya:
		l.cookieMu.RLock()
		defer l.cookieMu.RUnlock()
		return l.huyaLoggedIn
	case livepkg.PlatformDouyu:
		l.cookieMu.RLock()
		defer l.cookieMu.RUnlock()
		return l.douyuLoggedIn
	case livepkg.PlatformBili:
		return a.bili != nil && a.bili.svc != nil && a.bili.svc.LoggedIn()
	case livepkg.PlatformDouyin:
		return a.signedIn
	default:
		return false
	}
}

func (a *app) liveLoggedInCount(l *liveApp) int {
	n := 0
	for _, p := range livePlatforms {
		if a.livePlatformLoggedIn(l, p) {
			n++
		}
	}
	return n
}

// ensureLive lazily constructs the MyLive singleton backed by *livehub.Hub.
func (a *app) ensureLive() *liveApp {
	if a.ml != nil {
		return a.ml
	}
	l := newLiveApp()
	l.reloadDiskCookies(a)

	tr := mygonetproxy.Transport().Clone()
	hc := &http.Client{Transport: tr, Timeout: 12 * time.Second}
	l.httpClient = hc

	biliSvc := a.ensureBili().svc
	cfg := livehub.Config{
		HTTPClient:   hc,
		FollowsPath:  a.liveFollowsPath(),
		HuyaCookies:  l.huyaCookies,
		DouyuCookies: l.douyuCookies,
		Bili:         biliSvc,
		Douyin:       a.c,
		DouyinWSSign: func(ctx context.Context, _, _, stub string) (string, error) {
			return a.signGuestLiveStub(ctx, stub)
		},
	}
	newHub := a.newLiveHub
	if newHub == nil {
		newHub = livehub.New
	}
	h, err := newHub(cfg)
	if err != nil {
		l.err = err.Error()
	} else {
		l.hub = h
		l.svc = h
	}
	if a.newLiveService != nil {
		l.svc = a.newLiveService(cfg, l.hub)
	}
	if h != nil && h.Follows() != nil {
		l.follows = h.Follows()
	} else {
		st, _ := livepkg.NewFollowStore(a.liveFollowsPath())
		l.follows = st
	}
	l.initImages(a)
	a.ml = l
	return l
}

func (l *liveApp) initImages(a *app) {
	hc := l.httpClient
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	im := newImages(func(rawURL string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", livepkg.DesktopUA)
		if u, perr := url.Parse(rawURL); perr == nil {
			host := strings.ToLower(u.Hostname())
			switch {
			case strings.Contains(host, "hdslb.com") || strings.Contains(host, "bilibili.com"):
				req.Header.Set("Referer", "https://livepkg.bilibili.com/")
			case strings.Contains(host, "huya.com") || strings.Contains(host, "msstatic.com"):
				req.Header.Set("Referer", "https://www.huya.com/")
			case strings.Contains(host, "douyu"):
				req.Header.Set("Referer", "https://www.douyu.com/")
			case strings.Contains(host, "douyin") || strings.Contains(host, "byteimg"):
				req.Header.Set("Referer", "https://livepkg.douyin.com/")
			}
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("image http %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	}, a.post)
	if a.cacheDir != "" {
		im.cacheDir = filepath.Join(a.cacheDir, "live-covers")
	}
	im.releasePixels = a.win != nil
	l.img = im
}

func (a *app) liveEnsureActiveLoaded() {
	l := a.ensureLive()
	wasSuspended := l.modeSuspended
	l.modeSuspended = false
	if !l.initialLoaded {
		l.initialLoaded = true
		if len(l.follows.List()) > 0 {
			a.liveRefreshStatuses()
		}
	}
	if wasSuspended {
		for i := range l.cells {
			cell := &l.cells[i]
			if cell.hasRoom() && cell.occludedSuspended {
				cell.occludedSuspended = false
				cell.occludedSince = time.Time{}
				if !cell.paused && !a.liveCellIsOccluded(l, i) {
					a.liveLoadCellStream(i, false)
					a.liveConnectCellDanmaku(i)
				}
			}
		}
	}
}

func (a *app) liveSuspend() {
	if a.ml != nil {
		l := a.ml
		a.liveCloseAuthDialog()
		l.dmMenuOpen = false
		l.modeSuspended = true
		for i := range l.cells {
			cell := &l.cells[i]
			cell.menuOpen = ""
			cell.surface.hide()
			cell.surface.player = nil
			if cell.hasRoom() && (cell.pl.vp != nil || cell.loading || cell.wsCancel != nil) {
				cell.suspendForOcclusion()
			}
		}
		if l.img != nil {
			l.img.clear()
		}
	}
	a.dropPicture(modeLive)
}

func (a *app) liveClose() {
	a.liveSuspend()
	if a.ml != nil {
		for i := range a.ml.cells {
			a.ml.cells[i].clearRoom()
		}
		if a.ml.follows != nil {
			_ = a.ml.follows.Save()
		}
	}
	a.ml = nil
}

func (a *app) liveModalOpen() bool {
	return a.mode == modeLive && a.ml != nil && a.ml.auth.open
}

func (l *liveApp) inputFocused(c *ui.Context) bool {
	if l == nil {
		return false
	}
	if c.Focused(l.inputBox) || c.Focused(l.nameBox) || c.Focused(l.searchBox) ||
		c.Focused(l.newGroupBox) || c.Focused(l.renameGroupBox) || c.Focused(l.editingChanBox) ||
		c.Focused(l.auth.cookieBox) {
		return true
	}
	for i := range l.cells {
		if c.Focused(l.cells[i].chatBox) {
			return true
		}
	}
	return false
}

func (a *app) liveEscape() {
	l := a.ml
	if l == nil {
		return
	}
	if l.auth.open {
		a.liveCloseAuthDialog()
		return
	}
	if l.dmMenuOpen {
		l.dmMenuOpen = false
		return
	}
	for i := range l.cells {
		if l.cells[i].menuOpen != "" {
			l.cells[i].menuOpen = ""
			return
		}
	}
	if l.addingGroup || l.renamingGroup != "" || l.editingChanID != "" {
		l.addingGroup = false
		l.renamingGroup = ""
		l.editingChanID = ""
		return
	}
	if a.theater || a.fullScreen() {
		a.setFullScreen(false)
		return
	}
	if l.maximizedSlot >= 0 {
		l.maximizedSlot = -1
		return
	}
}

func (a *app) liveKeys(c *ui.Context) {
	l := a.ml
	if l == nil {
		return
	}
	soloKeys := [4]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4}
	for idx, k := range soloKeys {
		slotIdx := idx
		c.OnShortcut(0, k, func() {
			if !c.ShortcutRepeated() {
				a.liveToggleSolo(slotIdx)
			}
		})
	}
	c.OnShortcut(0, ui.KeyM, func() {
		if !c.ShortcutRepeated() && a.livePlaying() {
			a.liveToggleFocusedMute()
		}
	})
	c.OnShortcut(0, ui.KeyR, func() {
		if !c.ShortcutRepeated() {
			a.liveReloadCell(l.focusedSlot)
		}
	})
	c.OnShortcut(0, ui.KeyTab, func() {
		if !c.ShortcutRepeated() {
			vis := l.layout.visibleCount()
			if vis > 1 && l.maximizedSlot < 0 {
				l.focusedSlot = (l.focusedSlot + 1) % vis
			}
		}
	})
	c.OnShortcut(0, ui.KeyF5, func() {
		if !c.ShortcutRepeated() {
			a.liveRefreshStatuses()
		}
	})
}

// --- Smart Input & Subscription Store Actions ---

func (l *liveApp) statusKey(ch livepkg.Channel) string {
	if ch.ID != "" {
		return ch.ID
	}
	return string(ch.Platform) + ":" + strings.TrimSpace(ch.RoomID)
}

func (l *liveApp) roomStatus(ch livepkg.Channel) (livepkg.RoomStatus, bool) {
	if l == nil || l.statuses == nil {
		return livepkg.RoomStatus{}, false
	}
	if st, ok := l.statuses[ch.ID]; ok && ch.ID != "" {
		return st, true
	}
	st, ok := l.statuses[string(ch.Platform)+":"+strings.TrimSpace(ch.RoomID)]
	return st, ok
}

func (l *liveApp) service() liveService {
	if l == nil {
		return nil
	}
	if l.svc != nil {
		return l.svc
	}
	if l.hub != nil {
		return l.hub
	}
	return nil
}

func (a *app) liveRefreshStatuses() {
	l := a.ensureLive()
	svc := l.service()
	if svc == nil || l.follows == nil || l.checking {
		return
	}
	channels := l.follows.List()
	if len(channels) == 0 {
		l.lastCheckAt = a.clockNow()
		return
	}
	l.checking = true
	l.checkGen++
	gen := l.checkGen

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		res := svc.CheckStatuses(ctx, channels)
		cancel()
		a.post(func() {
			if a.ml != l || l.checkGen != gen {
				return
			}
			l.checking = false
			l.lastCheckAt = a.clockNow()
			if l.statuses == nil {
				l.statuses = make(map[string]livepkg.RoomStatus, len(res))
			}
			groups := l.follows.Groups()
			for k, st := range res {
				l.statuses[k] = st
			}
			// Enrich unlocked channel remarks and auto-matched groups when fresh metadata arrives.
			for _, ch := range l.follows.List() {
				st, ok := l.roomStatus(ch)
				if !ok {
					continue
				}
				wantName := ""
				if !ch.RemarkLocked && strings.TrimSpace(st.Anchor) != "" {
					defPrefix := livePlatformLabel(ch.Platform) + " " + ch.RoomID
					rawPrefix := string(ch.Platform) + " " + ch.RoomID
					if ch.Name == "" || ch.Name == defPrefix || ch.Name == rawPrefix {
						wantName = strings.TrimSpace(st.Anchor)
					}
				}
				wantGroup := ""
				if !ch.GroupLocked && (st.Category != "" || st.Title != "") {
					if matched := livepkg.MatchGroup(st.Category, st.Title, st.Anchor, groups); matched != "" && matched != ch.Group {
						wantGroup = matched
					}
				}
				if wantName != "" || wantGroup != "" {
					_, _, _ = l.follows.Update(ch.ID, func(c *livepkg.Channel) {
						if wantName != "" {
							c.Name = wantName
						}
						if wantGroup != "" {
							c.Group = wantGroup
						}
					})
				}
			}
		})
	}()
}

func (a *app) liveSubmitInput() {
	l := a.ensureLive()
	if l.resolving {
		return
	}
	raw := strings.TrimSpace(l.rawInput)
	if raw == "" {
		l.inputHint = "请粘贴直播间链接、口令或输入前缀房号（如 hy:660000）"
		return
	}
	fallback := l.inputPlatform
	parsed := livepkg.ParseInput(raw, fallback)
	if parsed.OK && livepkg.IsLivePlatform(parsed.Platform) && parsed.Platform != livepkg.PlatformDouyu {
		a.liveCommitParsedInput(parsed, true)
		return
	}
	if parsed.NeedsPlatform && parsed.RoomID != "" && fallback == "" {
		l.pendingRoomID = parsed.RoomID
		l.inputHint = "纯房号请选择所属直播平台"
		return
	}
	svc := l.service()
	if svc == nil {
		if parsed.OK && livepkg.IsLivePlatform(parsed.Platform) {
			a.liveCommitParsedInput(parsed, true)
			return
		}
		l.inputHint = firstNonEmptyStr(parsed.Reason, "直播服务未就绪")
		return
	}

	l.resolving = true
	l.resolveGen++
	gen := l.resolveGen
	l.inputHint = "正在解析直播间链接…"

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		resolved, err := svc.ResolveInput(ctx, raw, fallback)
		cancel()
		a.post(func() {
			if a.ml != l || l.resolveGen != gen {
				return
			}
			l.resolving = false
			if resolved.OK && livepkg.IsLivePlatform(resolved.Platform) && resolved.RoomID != "" {
				a.liveCommitParsedInput(resolved, true)
				return
			}
			if resolved.NeedsPlatform && resolved.RoomID != "" {
				l.pendingRoomID = resolved.RoomID
				l.inputHint = "纯房号请选择所属直播平台"
				return
			}
			msg := resolved.Reason
			if msg == "" && err != nil {
				msg = err.Error()
			}
			l.inputHint = firstNonEmptyStr(msg, "无法识别该直播间链接或口令")
		})
	}()
}

func (a *app) livePickPendingPlatform(p livepkg.Platform) {
	l := a.ensureLive()
	rid := strings.TrimSpace(l.pendingRoomID)
	if rid == "" || !livepkg.IsLivePlatform(p) {
		return
	}
	l.pendingRoomID = ""
	if p == livepkg.PlatformDouyu && l.service() != nil {
		l.rawInput = "douyu:" + rid
		a.liveSubmitInput()
		return
	}
	parsed := livepkg.ParseInput(rid, p)
	if parsed.OK {
		a.liveCommitParsedInput(parsed, true)
	}
}

func (a *app) liveCommitParsedInput(parsed livepkg.ParsedInput, subscribe bool) {
	l := a.ensureLive()
	if !livepkg.IsLivePlatform(parsed.Platform) || strings.TrimSpace(parsed.RoomID) == "" {
		l.inputHint = "暂不支持该链接作为原生直播间打开"
		return
	}
	roomURL := strings.TrimSpace(parsed.URL)
	if roomURL == "" {
		roomURL = livepkg.CanonicalURL(parsed.Platform, parsed.RoomID)
	}

	custom := strings.TrimSpace(l.customName)
	displayName := firstNonEmptyStr(custom, strings.TrimSpace(parsed.SuggestedName), livePlatformLabel(parsed.Platform)+" "+parsed.RoomID)

	groups := l.follows.Groups()
	var selectable []string
	for _, g := range groups {
		if g != "全部" {
			selectable = append(selectable, g)
		}
	}
	fallbackGrp := livepkg.FallbackGroup(selectable)
	isAutoGrp := l.inputGroup == "" || l.inputGroup == liveAutoGroupValue
	chosenGrp := l.inputGroup
	if isAutoGrp {
		chosenGrp = livepkg.MatchGroup(parsed.SuggestedCategory, l.rawInput, displayName, groups)
		if chosenGrp == "" {
			chosenGrp = fallbackGrp
		}
	}

	ch := livepkg.Channel{
		Platform:     parsed.Platform,
		RoomID:       strings.TrimSpace(parsed.RoomID),
		Name:         displayName,
		Group:        chosenGrp,
		URL:          roomURL,
		RemarkLocked: custom != "",
		GroupLocked:  !isAutoGrp,
	}

	if subscribe && l.follows != nil {
		saved, added, err := l.follows.Add(ch)
		if err == nil {
			ch = saved
			if !added {
				l.inputHint = ""
				a.toast = "已在关注列表，已为你切入直播间"
			} else {
				l.inputHint = ""
			}
		}
	}

	l.rawInput = ""
	l.customName = ""
	l.pendingRoomID = ""

	slotIdx := l.targetPlaySlot()
	a.livePlayChannelInSlot(slotIdx, ch)
	a.liveEnrichSingleChannel(ch)
}

func (a *app) liveEnrichSingleChannel(ch livepkg.Channel) {
	l := a.ml
	svc := l.service()
	if l == nil || svc == nil || !livepkg.IsLivePlatform(ch.Platform) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		st, err := svc.CheckStatus(ctx, ch.Platform, ch.RoomID)
		cancel()
		if err != nil {
			return
		}
		a.post(func() {
			if a.ml != l {
				return
			}
			if l.statuses == nil {
				l.statuses = map[string]livepkg.RoomStatus{}
			}
			l.statuses[l.statusKey(ch)] = st
			if ch.ID == "" || l.follows == nil {
				return
			}
			groups := l.follows.Groups()
			_, _, _ = l.follows.Update(ch.ID, func(c *livepkg.Channel) {
				if !c.RemarkLocked && strings.TrimSpace(st.Anchor) != "" {
					c.Name = strings.TrimSpace(st.Anchor)
				}
				if !c.GroupLocked {
					if matched := livepkg.MatchGroup(st.Category, st.Title, st.Anchor, groups); matched != "" {
						c.Group = matched
					}
				}
			})
		})
	}()
}

// targetPlaySlot picks the focused pane when inside visible range, or 0.
func (l *liveApp) targetPlaySlot() int {
	vis := l.layout.visibleCount()
	if l.focusedSlot >= 0 && l.focusedSlot < vis {
		return l.focusedSlot
	}
	return 0
}

func (a *app) liveSubscribeCell(slotIdx int) {
	l := a.ensureLive()
	if slotIdx < 0 || slotIdx >= len(l.cells) || l.follows == nil {
		return
	}
	cell := &l.cells[slotIdx]
	if !cell.hasRoom() {
		return
	}
	groups := l.follows.Groups()
	var selectable []string
	for _, g := range groups {
		if g != "全部" {
			selectable = append(selectable, g)
		}
	}
	grp := livepkg.MatchGroup(cell.category, cell.title, cell.anchor, groups)
	if grp == "" {
		grp = livepkg.FallbackGroup(selectable)
	}
	name := firstNonEmptyStr(cell.anchor, cell.title, livePlatformLabel(cell.platform)+" "+cell.roomID)
	saved, added, err := l.follows.Add(livepkg.Channel{
		Platform: cell.platform,
		RoomID:   cell.roomID,
		Name:     name,
		Group:    grp,
		URL:      livepkg.CanonicalURL(cell.platform, cell.roomID),
	})
	if err != nil {
		a.toast = "订阅失败：" + err.Error()
		return
	}
	cell.channelID = saved.ID
	if added {
		a.toast = "已加入直播订阅"
	} else {
		a.toast = "该主播已在订阅列表中"
	}
}

func (l *liveApp) isChannelSubscribed(p livepkg.Platform, roomID string) (livepkg.Channel, bool) {
	if l == nil || l.follows == nil {
		return livepkg.Channel{}, false
	}
	key := livepkg.ChannelDedupKey(livepkg.Channel{Platform: p, RoomID: roomID})
	for _, ch := range l.follows.List() {
		if livepkg.ChannelDedupKey(ch) == key {
			return ch, true
		}
	}
	return livepkg.Channel{}, false
}

// --- Group Management & Backup Import/Export ---

func (a *app) liveAddCustomGroup(name string) {
	l := a.ensureLive()
	name = strings.TrimSpace(name)
	if name == "" || name == "全部" || l.follows == nil {
		return
	}
	if utf8.RuneCountInString(name) > 12 {
		r := []rune(name)
		name = string(r[:12])
	}
	cur := l.follows.CustomGroups()
	if !slices.Contains(cur, name) {
		cur = append(cur, name)
		_ = l.follows.SetCustomGroups(cur)
	}
	l.groupFilter = name
}

func (a *app) liveRenameGroup(oldName, newName string) {
	l := a.ensureLive()
	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || oldName == "全部" || newName == "" || newName == "全部" || oldName == newName || l.follows == nil {
		return
	}
	cur := l.follows.CustomGroups()
	replaced := false
	for i, g := range cur {
		if g == oldName {
			cur[i] = newName
			replaced = true
		}
	}
	if !replaced {
		cur = append(cur, newName)
	}
	_ = l.follows.SetCustomGroups(cur)
	for _, ch := range l.follows.List() {
		if ch.Group == oldName {
			_, _, _ = l.follows.Update(ch.ID, func(c *livepkg.Channel) {
				c.Group = newName
			})
		}
	}
	if l.groupFilter == oldName {
		l.groupFilter = newName
	}
}

func (a *app) liveDeleteGroup(groupName string) {
	l := a.ensureLive()
	groupName = strings.TrimSpace(groupName)
	if groupName == "" || groupName == "全部" || l.follows == nil {
		return
	}
	cur := slices.DeleteFunc(l.follows.CustomGroups(), func(g string) bool { return g == groupName })
	_ = l.follows.SetCustomGroups(cur)
	for _, ch := range l.follows.List() {
		if ch.Group == groupName {
			_, _, _ = l.follows.Update(ch.ID, func(c *livepkg.Channel) {
				c.Group = "综合"
			})
		}
	}
	if l.groupFilter == groupName {
		l.groupFilter = "全部"
	}
}

var liveBackupFilters = []mygo.FileFilter{{Name: "MyLive 直播订阅备份", Extensions: []string{"json"}}}

func (a *app) liveExportFollowsDialog() {
	l := a.ensureLive()
	if l.follows == nil {
		return
	}
	data, err := l.follows.ExportBackup()
	if err != nil {
		a.toast = "导出失败：" + err.Error()
		return
	}
	win := a.win
	now := a.clockNow()
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       tl("导出直播订阅"),
			DefaultPath: "MyLive-follows-" + now.Format("20060102-1504") + ".json",
			Filters:     liveBackupFilters,
		})
		if err == nil && dest != "" {
			err = os.WriteFile(dest, data, 0o644)
		}
		a.post(func() {
			switch {
			case err != nil:
				a.toast = "导出失败：" + err.Error()
			case dest != "":
				a.toast = "已导出直播订阅备份"
			}
		})
	}()
}

func (a *app) liveImportFollowsDialog() {
	l := a.ensureLive()
	if l.follows == nil {
		return
	}
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   tl("导入直播订阅"),
			Filters: liveBackupFilters,
		})
		var data []byte
		if err == nil && len(paths) > 0 {
			data, err = os.ReadFile(paths[0])
		}
		a.post(func() {
			if err != nil {
				a.toast = "导入失败：" + err.Error()
				return
			}
			if len(data) == 0 {
				return
			}
			res, ierr := l.follows.ImportBackup(data)
			if ierr != nil {
				a.toast = "导入失败：" + ierr.Error()
				return
			}
			a.toast = fmt.Sprintf("已导入 %d 个直播间（跳过重复 %d 个）", res.Added, res.Skipped)
			a.liveRefreshStatuses()
		})
	}()
}

// --- Subscription Sidebar UI ---

func liveStateRank(st livepkg.LiveState) int {
	switch st {
	case livepkg.StateLive:
		return 0
	case livepkg.StateReplay:
		return 1
	case livepkg.StateUnknown, "":
		return 2
	default:
		return 3
	}
}

func (l *liveApp) filteredChannels() []livepkg.Channel {
	if l == nil || l.follows == nil {
		return nil
	}
	all := l.follows.List()
	origIdx := make(map[string]int, len(all))
	for i, ch := range all {
		origIdx[ch.ID] = i
	}

	if !l.sortCustom {
		slices.SortStableFunc(all, func(a, b livepkg.Channel) int {
			if a.Pinned != b.Pinned {
				if a.Pinned {
					return -1
				}
				return 1
			}
			stA, _ := l.roomStatus(a)
			stB, _ := l.roomStatus(b)
			rA, rB := liveStateRank(stA.State), liveStateRank(stB.State)
			if rA != rB {
				return rA - rB
			}
			return origIdx[a.ID] - origIdx[b.ID]
		})
	}

	q := strings.ToLower(strings.TrimSpace(l.searchQuery))
	out := make([]livepkg.Channel, 0, len(all))
	for _, ch := range all {
		if !livepkg.IsLivePlatform(ch.Platform) {
			continue
		}
		if l.platformFilter != "" && ch.Platform != l.platformFilter {
			continue
		}
		if l.groupFilter != "" && l.groupFilter != "全部" && ch.Group != l.groupFilter {
			continue
		}
		st, _ := l.roomStatus(ch)
		if l.onlyLive && st.State != livepkg.StateLive && st.State != livepkg.StateReplay {
			continue
		}
		if q != "" {
			match := strings.Contains(strings.ToLower(ch.Name), q) ||
				strings.Contains(strings.ToLower(ch.RoomID), q) ||
				strings.Contains(strings.ToLower(livePlatformLabel(ch.Platform)), q) ||
				strings.Contains(strings.ToLower(st.Title), q) ||
				strings.Contains(strings.ToLower(st.Anchor), q)
			if !match {
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}

func (l *liveApp) liveCounts() (liveNow, total int) {
	if l == nil || l.follows == nil {
		return 0, 0
	}
	for _, ch := range l.follows.List() {
		if !livepkg.IsLivePlatform(ch.Platform) {
			continue
		}
		total++
		if st, ok := l.roomStatus(ch); ok && (st.State == livepkg.StateLive || st.State == livepkg.StateReplay) {
			liveNow++
		}
	}
	return liveNow, total
}

func (l *liveApp) isChannelPlaying(ch livepkg.Channel) bool {
	vis := l.layout.visibleCount()
	for i := range vis {
		c := &l.cells[i]
		if c.hasRoom() && c.platform == ch.Platform && strings.EqualFold(c.roomID, ch.RoomID) {
			return true
		}
	}
	return false
}

func (a *app) liveSidebar(c *ui.Context, l *liveApp) {
	ui.Column(c.Key("live-sidebar")).Width(288).Shrink(0).Background(pal.raised).Children(func() {
		// 1. Smart Paste-to-Watch & Add Bar
		ui.Column(c.Key("live-add-sec")).Padding(10, 12, 8, 12).Gap(6).Children(func() {
			focused := c.Focused(l.inputBox)
			ui.Row(c.Key("live-smart-bar")).Height(34).Padding(0, 4, 0, 10).Gap(6).Radius(8).AlignItems(ui.Center).
				Background(onOff(focused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(focused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.Icon(c, iconLink).Size(13, 13).TextColor(pal.faint)
				in := ui.TextInputBase(c.Key("live-smart-input"), &l.rawInput).Bind(&l.inputBox).Grow(1).MinWidth(0).
					Placeholder(tl("粘贴链接 / 口令 / hy:660000")).FontSize(12.5).Label(tl("智能直播间输入框"))
				if in.Changed() {
					l.pendingRoomID = ""
					l.inputHint = ""
				}
				if in.Submitted() {
					a.liveSubmitInput()
				}
				optBtn := ui.ButtonBase(c.Key("live-add-opts-btn")).Size(24, 24).Radius(6).Center().FocusRing(false).
					Label(tl("高级添加选项")).Tooltip(tl("指定平台、备注名与分组"))
				if l.addOptsOpen || optBtn.Hovered() {
					optBtn.Background(pal.hover)
				}
				optBtn.Children(func() {
					ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(onOff(l.addOptsOpen, pal.accent, pal.muted))
				})
				if optBtn.Clicked() {
					l.addOptsOpen = !l.addOptsOpen
				}

				goBtn := ui.ButtonBase(c.Key("live-smart-submit")).Height(26).PaddingX(8).Radius(6).Center().
					FocusRing(false).Disabled(l.resolving).Label(tl("添加并观看")).
					Background(onOff(l.resolving, pal.accent.Alpha(0.5), pal.accent))
				goBtn.Children(func() {
					ui.Icon(c, onOff(l.resolving, iconRefresh, iconPlus)).Size(13, 13).TextColor(white)
				})
				if goBtn.Clicked() {
					a.liveSubmitInput()
				}
			})

			if l.addOptsOpen {
				ui.Column(c.Key("live-add-opts")).Gap(6).Padding(4, 0, 2, 0).Children(func() {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						liveFilterChip(c, "in-plat:auto", "自动", l.inputPlatform == "", pal.accent, func() {
							l.inputPlatform = ""
						})
						for _, p := range livePlatforms {
							plat := p
							liveFilterChip(c, "in-plat:"+string(plat), livePlatformLabel(plat), l.inputPlatform == plat, livePlatformColor(plat), func() {
								l.inputPlatform = plat
							})
						}
					})
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Row(c).Grow(1).MinWidth(0).Height(28).PaddingX(8).Radius(6).AlignItems(ui.Center).
							Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
							ui.TextInputBase(c.Key("live-custom-name"), &l.customName).Bind(&l.nameBox).Grow(1).MinWidth(0).
								Placeholder(tl("备注名（可选）")).FontSize(12).Label(tl("主播备注名"))
						})
						groups := l.follows.Groups()
						opts := []string{"自动分组"}
						for _, g := range groups {
							if g != "全部" {
								opts = append(opts, g)
							}
						}
						sel := l.inputGroup
						if sel == "" || sel == liveAutoGroupValue {
							sel = "自动分组"
						}
						trSelect(c.Key("live-add-group"), &sel, opts).Width(96).Height(28).FontSize(12)
						if sel == "自动分组" {
							l.inputGroup = liveAutoGroupValue
						} else {
							l.inputGroup = sel
						}
					})
				})
			}

			if l.pendingRoomID != "" {
				ui.Row(c.Key("live-pending-plat")).Gap(4).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(c, tl("选择平台：")).FontSize(11.5).TextColor(pal.muted)
					for _, p := range livePlatforms {
						plat := p
						liveFilterChip(c, "pick-plat:"+string(plat), livePlatformLabel(plat), false, livePlatformColor(plat), func() {
							a.livePickPendingPlatform(plat)
						})
					}
				})
			}

			if l.inputHint != "" {
				ui.Text(c, tl(l.inputHint)).FontSize(11.5).TextColor(pal.accent).MaxLines(2)
			}
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		// 2. Filter Bar: Search, Platform Pills, Group Pills, Live-Only & Sort
		ui.Column(c.Key("live-filter-sec")).Padding(8, 12).Gap(7).Children(func() {
			sFocused := c.Focused(l.searchBox)
			ui.Row(c.Key("live-sub-search-row")).Height(30).Padding(0, 6, 0, 10).Gap(6).Radius(7).AlignItems(ui.Center).
				Background(onOff(sFocused, pal.searchFocus, pal.searchTint)).
				Border(1, onOff(sFocused, pal.focusBorder, pal.searchBorder)).Children(func() {
				ui.Icon(c, iconSearch).Size(12, 12).TextColor(pal.faint)
				ui.TextInputBase(c.Key("live-sub-search"), &l.searchQuery).Bind(&l.searchBox).Grow(1).MinWidth(0).
					Placeholder(tl("筛选主播 / 房间号 / 标题")).FontSize(12).Label(tl("筛选关注主播"))
				if l.searchQuery != "" {
					if iconButton(c.Key("live-sub-search-clear"), iconClose, 11, pal.muted, "清除筛选").Clicked() {
						l.searchQuery = ""
					}
				}
			})

			// Platform filter pills
			ui.Row(c.Key("live-plat-pills")).Gap(4).Wrap().Children(func() {
				liveFilterChip(c, "pf:all", "全部", l.platformFilter == "", pal.accent, func() {
					l.platformFilter = ""
				})
				for _, p := range livePlatforms {
					plat := p
					liveFilterChip(c, "pf:"+string(plat), livePlatformLabel(plat), l.platformFilter == plat, livePlatformColor(plat), func() {
						l.platformFilter = plat
					})
				}
			})

			// Multi-row Group pills + custom group add/rename/delete
			groups := l.follows.Groups()
			customSet := map[string]bool{}
			for _, cg := range l.follows.CustomGroups() {
				customSet[cg] = true
			}
			ui.Row(c.Key("live-group-pills")).Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
				for _, g := range groups {
					grp := g
					if l.renamingGroup == grp && grp != "全部" {
						ui.Row(c.Key("grp-ren:"+grp)).Width(92).Height(22).PaddingX(6).Radius(5).AlignItems(ui.Center).
							Background(pal.searchFocus).Border(1, pal.accent).Children(func() {
							in := ui.TextInputBase(c.Key("grp-ren-in:"+grp), &l.renameGroupValue).Bind(&l.renameGroupBox).
								Grow(1).MinWidth(0).FontSize(11.5).Label(tl("重命名分组"))
							if in.Submitted() {
								a.liveRenameGroup(grp, l.renameGroupValue)
								l.renamingGroup = ""
							}
						})
						continue
					}
					active := l.groupFilter == grp || (l.groupFilter == "" && grp == "全部")
					ui.Row(c.Key("grp-pill:"+grp)).Height(22).Padding(0, onOff(customSet[grp] && active, float32(4), 8), 0, 8).Gap(3).
						Radius(11).AlignItems(ui.Center).
						Background(onOff(active, pal.accent.Alpha(0.16), pal.pillBg)).
						Border(1, onOff(active, pal.accent.Alpha(0.55), pal.pillBorder)).Children(func() {
						btn := ui.ButtonBase(c.Key("grp-sel:" + grp)).Height(20).Center().FocusRing(false).Label(tl(grp))
						btn.Children(func() {
							ui.Text(c, tl(grp)).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
								TextColor(onOff(active, pal.accent, pal.text)).SingleLine()
						})
						if btn.Clicked() {
							l.groupFilter = grp
						}
						if customSet[grp] && active {
							renBtn := ui.ButtonBase(c.Key("grp-edit:"+grp)).Size(14, 14).Radius(7).Center().FocusRing(false).Label(tl("重命名分组"))
							renBtn.Children(func() {
								ui.Text(c, "✎").FontSize(9.5).TextColor(pal.muted)
							})
							if renBtn.Clicked() {
								l.renamingGroup = grp
								l.renameGroupValue = grp
							}
							delBtn := ui.ButtonBase(c.Key("grp-del:"+grp)).Size(14, 14).Radius(7).Center().FocusRing(false).Label(tl("删除分组"))
							delBtn.Children(func() {
								ui.Icon(c, iconClose).Size(9, 9).TextColor(pal.muted)
							})
							if delBtn.Clicked() {
								a.liveDeleteGroup(grp)
							}
						}
					})
				}

				if l.addingGroup {
					ui.Row(c.Key("grp-add-box")).Width(90).Height(22).PaddingX(6).Radius(5).AlignItems(ui.Center).
						Background(pal.searchFocus).Border(1, pal.accent).Children(func() {
						in := ui.TextInputBase(c.Key("grp-add-in"), &l.newGroupName).Bind(&l.newGroupBox).
							Grow(1).MinWidth(0).Placeholder(tl("新分组")).FontSize(11.5).Label(tl("新建分组名称"))
						if in.Submitted() {
							a.liveAddCustomGroup(l.newGroupName)
							l.newGroupName = ""
							l.addingGroup = false
						}
					})
				} else {
					addGrpBtn := ui.ButtonBase(c.Key("grp-add-btn")).Size(22, 22).Radius(11).Center().FocusRing(false).
						Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl("新建分组")).Tooltip(tl("新建自定义分组"))
					addGrpBtn.Children(func() {
						ui.Icon(c, iconPlus).Size(10, 10).TextColor(pal.muted)
					})
					if addGrpBtn.Clicked() {
						l.addingGroup = true
						l.newGroupName = ""
					}
				}
			})

			// Live status count + Only-Live toggle + Sort toggle + Refresh button
			liveNow, total := l.liveCounts()
			ui.Row(c.Key("live-status-toolbar")).Gap(6).AlignItems(ui.Center).Children(func() {
				onlyBtn := ui.ButtonBase(c.Key("live-only-toggle")).Row().Height(24).PaddingX(8).Gap(5).Radius(12).
					AlignItems(ui.Center).FocusRing(false).
					Background(onOff(l.onlyLive, ui.Hex("#10b981").Alpha(0.16), pal.pillBg)).
					Border(1, onOff(l.onlyLive, ui.Hex("#10b981").Alpha(0.55), pal.pillBorder)).
					Label(tl("仅看开播"))
				onlyBtn.Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(onOff(liveNow > 0, ui.Hex("#10b981"), pal.faint))
					ui.Text(c, tl(fmt.Sprintf("开播 %d/%d", liveNow, total))).FontSize(11.5).FontWeight(600).
						TextColor(onOff(l.onlyLive, ui.Hex("#10b981"), pal.text)).SingleLine()
					if l.onlyLive {
						ui.Text(c, tl("仅看开播")).FontSize(10.5).FontWeight(600).TextColor(ui.Hex("#10b981")).SingleLine()
					}
				})
				if onlyBtn.Clicked() {
					l.onlyLive = !l.onlyLive
				}

				ui.Spacer(c)

				sortLabel := onOff(l.sortCustom, "自定义", "开播序")
				sortBtn := ui.ButtonBase(c.Key("live-sort-toggle")).Height(24).PaddingX(8).Radius(6).Center().
					FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).
					Label(tl(sortLabel)).Tooltip(tl("切换开播优先排序或自定义固定排序"))
				sortBtn.Children(func() {
					ui.Text(c, tl(sortLabel)).FontSize(11.5).FontWeight(500).TextColor(pal.text).SingleLine()
				})
				if sortBtn.Clicked() {
					l.sortCustom = !l.sortCustom
				}

				refBtn := ui.ButtonBase(c.Key("live-refresh-btn")).Size(24, 24).Radius(6).Center().
					FocusRing(false).Disabled(l.checking).Background(pal.pillBg).Border(1, pal.pillBorder).
					Label(tl("刷新开播状态")).Tooltip(tl("立即刷新全部关注主播开播状态 (F5)"))
				refBtn.Children(func() {
					ui.Icon(c, iconRefresh).Size(12, 12).TextColor(onOff(l.checking, pal.accent, pal.muted))
				})
				if refBtn.Clicked() {
					a.liveRefreshStatuses()
				}
			})
		})

		ui.Box(c).Height(1).Background(pal.hairline)

		// 3. Scrollable Channel Shelf
		channels := l.filteredChannels()
		if len(channels) == 0 {
			ui.Column(c.Key("live-chan-empty")).Grow(1).Center().Padding(20).Gap(6).Children(func() {
				emptyTitle := "还没有关注主播"
				emptySub := "在上方粘贴虎牙、斗鱼、B站、抖音直播间链接或口令即可开看并订阅"
				if l.onlyLive {
					emptyTitle = "暂无正在开播的主播"
					emptySub = "点击上方「仅看开播」可查看全部已关注主播"
				} else if strings.TrimSpace(l.searchQuery) != "" || l.platformFilter != "" || (l.groupFilter != "" && l.groupFilter != "全部") {
					emptyTitle = "没有匹配的订阅直播间"
					emptySub = "尝试清空筛选条件或直接粘贴新房间号"
				}
				ui.Text(c, tl(emptyTitle)).FontSize(13.5).FontWeight(600).TextColor(pal.muted).TextAlign(ui.Center)
				ui.Text(c, tl(emptySub)).FontSize(12).TextColor(pal.faint).TextAlign(ui.Center).MaxLines(3)
			})
		} else {
			l.channelList.KeepOffset = true
			l.channelList.Key = func(row int) any {
				if row >= 0 && row < len(channels) {
					return channels[row].ID
				}
				return row
			}
			ui.List(c.Key("live-chan-list"), &l.channelList, len(channels), func(row int) {
				a.liveChannelRow(c, l, channels[row])
			}).Grow(1).Padding(6, 8)
		}

		ui.Box(c).Height(1).Background(pal.hairline)

		// 4. Sidebar Footer: JSON Import/Export & Account Login Shortcut
		ui.Row(c.Key("live-sidebar-foot")).Height(38).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
			impBtn := ui.ButtonBase(c.Key("live-import-btn")).Height(26).PaddingX(9).Radius(6).Center().
				FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl("导入订阅"))
			impBtn.Children(func() {
				ui.Text(c, tl("导入订阅")).FontSize(11.5).TextColor(pal.text).SingleLine()
			})
			if impBtn.Clicked() {
				a.liveImportFollowsDialog()
			}

			expBtn := ui.ButtonBase(c.Key("live-export-btn")).Height(26).PaddingX(9).Radius(6).Center().
				FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl("导出订阅"))
			expBtn.Children(func() {
				ui.Text(c, tl("导出订阅")).FontSize(11.5).TextColor(pal.text).SingleLine()
			})
			if expBtn.Clicked() {
				a.liveExportFollowsDialog()
			}

			ui.Spacer(c)

			loggedCnt := a.liveLoggedInCount(l)
			accBtn := ui.ButtonBase(c.Key("live-foot-auth")).Height(26).PaddingX(9).Gap(4).Radius(6).
				AlignItems(ui.Center).FocusRing(false).Background(pal.pillBg).Border(1, pal.pillBorder).
				Label(tl("平台账号"))
			accBtn.Children(func() {
				ui.Icon(c, iconUser).Size(12, 12).TextColor(onOff(loggedCnt > 0, pal.accent, pal.muted))
				ui.Text(c, tl(fmt.Sprintf("账号 %d/4", loggedCnt))).FontSize(11.5).FontWeight(500).TextColor(pal.text).SingleLine()
			})
			if accBtn.Clicked() {
				a.liveOpenAuthDialog(livepkg.PlatformHuya)
			}
		})
	})
}

func (a *app) liveChannelRow(c *ui.Context, l *liveApp, ch livepkg.Channel) {
	st, _ := l.roomStatus(ch)
	playing := l.isChannelPlaying(ch)
	pColor := livePlatformColor(ch.Platform)
	isLive := st.State == livepkg.StateLive
	isReplay := st.State == livepkg.StateReplay

	if l.editingChanID == ch.ID {
		ui.Column(c.Key("chan-edit:"+ch.ID)).Margin(2, 0).Padding(8, 10).Gap(6).Radius(8).
			Background(pal.popover).Border(1, pal.accent).Children(func() {
			ui.Row(c).Height(28).PaddingX(8).Radius(6).AlignItems(ui.Center).Background(pal.searchTint).Border(1, pal.searchBorder).Children(func() {
				in := ui.TextInputBase(c.Key("chan-edit-in:"+ch.ID), &l.editingChanName).Bind(&l.editingChanBox).
					Grow(1).MinWidth(0).Placeholder(tl("主播备注名")).FontSize(12).Label(tl("编辑主播备注"))
				if in.Submitted() {
					a.liveSaveChannelEdit(l, ch.ID)
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				var grps []string
				for _, g := range l.follows.Groups() {
					if g != "全部" {
						grps = append(grps, g)
					}
				}
				if len(grps) == 0 {
					grps = []string{"综合"}
				}
				trSelect(c.Key("chan-edit-grp:"+ch.ID), &l.editingChanGroup, grps).Grow(1).Height(26).FontSize(11.5)
				if ui.Button(c.Key("chan-edit-save:"+ch.ID), tl("保存")).Clicked() {
					a.liveSaveChannelEdit(l, ch.ID)
				}
				if ui.Button(c.Key("chan-edit-cancel:"+ch.ID), tl("取消")).Clicked() {
					l.editingChanID = ""
				}
			})
		})
		return
	}

	wrap := ui.Column(c.Key("chan-card:"+ch.ID)).Margin(2, 0).Padding(7, 9).Gap(4).Radius(9).
		Border(1, onOff(playing, pal.accent.Alpha(0.6), pal.cardBorder))
	hovered := wrap.Hovered()
	switch {
	case playing:
		wrap.Background(pal.accent.Alpha(0.11))
	case hovered:
		wrap.Background(pal.hover)
	default:
		wrap.Background(pal.bg.Alpha(0.35))
	}

	wrap.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			mainBtn := ui.ButtonBase(c.Key("chan-open:" + ch.ID)).Row().Grow(1).MinWidth(0).Gap(8).
				AlignItems(ui.Center).Justify(ui.Start).FocusRing(false).Label(rawStr(ch.Name))
			mainBtn.Children(func() {
				// Platform badge pill with live ring
				ui.Box(c).Height(22).PaddingX(6).Radius(5).Center().
					Background(pColor.Alpha(0.16)).Border(1, pColor.Alpha(onOff(isLive, float32(0.65), 0.25))).Children(func() {
					ui.Text(c, tl(livePlatformLabel(ch.Platform))).FontSize(10.5).FontWeight(700).TextColor(pColor).SingleLine()
				})

				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						if ch.Pinned {
							ui.Icon(c, iconPinFilled).Size(10, 10).TextColor(pal.accent)
						}
						rawText(c, ch.Name).FontSize(12.5).FontWeight(600).
							TextColor(onOff(st.State == livepkg.StateOffline && !playing, pal.muted, pal.strong)).
							SingleLine().Grow(1).Shrink(1).MinWidth(0)
						// Live state pill
						switch {
						case playing:
							ui.Text(c, tl("播放中")).FontSize(10.5).FontWeight(700).TextColor(pal.accent).SingleLine()
						case isLive:
							ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Size(6, 6).Radius(3).Background(ui.Hex("#10b981"))
								ui.Text(c, tl("直播中")).FontSize(10.5).FontWeight(600).TextColor(ui.Hex("#10b981")).SingleLine()
							})
						case isReplay:
							ui.Text(c, tl("轮播")).FontSize(10.5).FontWeight(500).TextColor(ui.Hex("#f59e0b")).SingleLine()
						case st.State == livepkg.StateOffline:
							ui.Text(c, tl("未开播")).FontSize(10.5).TextColor(pal.faint).SingleLine()
						}
					})
					sub := strings.TrimSpace(st.Title)
					if sub == "" {
						sub = "#" + ch.RoomID
					}
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						if ch.Group != "" && ch.Group != "全部" {
							ui.Text(c, tl(ch.Group)).FontSize(10.5).TextColor(pal.faint).SingleLine()
							ui.Text(c, "·").FontSize(10.5).TextColor(pal.faint)
						}
						rawText(c, sub).FontSize(11).TextColor(pal.muted).SingleLine().Grow(1).Shrink(1).MinWidth(0)
					})
				})
			})
			if mainBtn.Clicked() {
				a.livePlayChannelInSlot(l.targetPlaySlot(), ch)
			}
		})

		if hovered {
			ui.Row(c.Key("chan-acts:" + ch.ID)).Gap(4).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				pinLbl := onOff(ch.Pinned, "取消置顶", "置顶")
				if liveMiniActionBtn(c, "chan-pin:"+ch.ID, pinLbl, func() {
					_, _, _ = l.follows.Update(ch.ID, func(x *livepkg.Channel) { x.Pinned = !x.Pinned })
				}) {
					return
				}
				if liveMiniActionBtn(c, "chan-ren:"+ch.ID, "编辑", func() {
					l.editingChanID = ch.ID
					l.editingChanName = ch.Name
					l.editingChanGroup = firstNonEmptyStr(ch.Group, "综合")
				}) {
					return
				}
				liveMiniActionBtn(c, "chan-del:"+ch.ID, "删除", func() {
					_, _ = l.follows.Remove(ch.ID)
				})
			})
		}
	})
}

func (a *app) liveSaveChannelEdit(l *liveApp, id string) {
	name := strings.TrimSpace(l.editingChanName)
	grp := strings.TrimSpace(l.editingChanGroup)
	if name != "" && l.follows != nil {
		_, _, _ = l.follows.Update(id, func(c *livepkg.Channel) {
			c.Name = name
			c.RemarkLocked = true
			if grp != "" {
				c.Group = grp
				c.GroupLocked = true
			}
		})
	}
	l.editingChanID = ""
}

func liveFilterChip(c *ui.Context, key, label string, active bool, accent ui.Color, onClick func()) {
	b := ui.ButtonBase(c.Key(key)).Height(22).PaddingX(8).Radius(11).Center().FocusRing(false).Label(tl(label))
	switch {
	case active:
		b.Background(accent.Alpha(0.18)).Border(1, accent.Alpha(0.6))
	case b.Hovered():
		b.Background(pal.pillHoverBg).Border(1, pal.pillBorder)
	default:
		b.Background(pal.pillBg).Border(1, pal.pillBorder)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(11.5).FontWeight(onOff(active, 600, 500)).
			TextColor(onOff(active, accent, pal.text)).SingleLine()
	})
	if b.Clicked() {
		onClick()
	}
}

func liveMiniActionBtn(c *ui.Context, key, label string, onClick func()) bool {
	b := ui.ButtonBase(c.Key(key)).Height(20).PaddingX(6).Radius(4).Center().FocusRing(false).
		Background(pal.pillBg).Border(1, pal.pillBorder).Label(tl(label))
	if b.Hovered() {
		b.Background(pal.pillHoverBg)
	}
	b.Children(func() {
		ui.Text(c, tl(label)).FontSize(10.5).TextColor(pal.muted).SingleLine()
	})
	if b.Clicked() {
		onClick()
		return true
	}
	return false
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
