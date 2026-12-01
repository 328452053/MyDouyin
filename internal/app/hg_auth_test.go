package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/hg"
)

type fakeHGAccount struct {
	mu        sync.Mutex
	loggedIn  bool
	account   hg.Account
	polls     []hg.QRPollResult
	cancelled []string
	logouts   int

	hist     []hg.CloudProgress
	favs     []hg.CloudFavorite
	upcoming []hg.CloudReservation
	online   []hg.CloudReservation

	uploads   []hg.CloudProgress
	uploadGo  chan struct{} // when set, each upload waits for a value
	favWrites []string
	favErr    error
	reserves  []string
}

func qrPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var testQRImage []byte

func (f *fakeHGAccount) Reconfigure(hg.Config) {}
func (f *fakeHGAccount) LoggedIn() bool        { f.mu.Lock(); defer f.mu.Unlock(); return f.loggedIn }
func (f *fakeHGAccount) CurrentAccount() hg.Account {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.account
}
func (f *fakeHGAccount) Logout() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loggedIn, f.account = false, hg.Account{}
	f.logouts++
	return nil
}
func (f *fakeHGAccount) QRGenerate(context.Context) (hg.QRCode, error) {
	return hg.QRCode{AttemptID: "attempt-1", ImageBytes: testQRImage}, nil
}
func (f *fakeHGAccount) QRPoll(context.Context, string) (hg.QRPollResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.polls) == 0 {
		return hg.QRPollResult{Status: hg.QRWaiting}, nil
	}
	res := f.polls[0]
	f.polls = f.polls[1:]
	return res, nil
}
func (f *fakeHGAccount) QRComplete(context.Context, string) (hg.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loggedIn = true
	f.account = hg.Account{BizUserID: "7001", Name: "追剧达人"}
	return f.account, nil
}
func (f *fakeHGAccount) QRCancel(id string) {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, id)
	f.mu.Unlock()
}
func (f *fakeHGAccount) AccountProfile(context.Context) (hg.Account, error) {
	return f.CurrentAccount(), nil
}
func (f *fakeHGAccount) CloudHistory(_ context.Context, offset, _ int) (hg.CloudHistoryPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if offset > 0 {
		return hg.CloudHistoryPage{NextOffset: offset}, nil
	}
	return hg.CloudHistoryPage{Items: slices.Clone(f.hist), NextOffset: len(f.hist), HasMore: true}, nil
}
func (f *fakeHGAccount) UploadCloudProgress(ctx context.Context, p hg.CloudProgress) error {
	f.mu.Lock()
	f.uploads = append(f.uploads, p)
	gate := f.uploadGo
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
		}
	}
	return nil
}
func (f *fakeHGAccount) CloudFavorites(context.Context) ([]hg.CloudFavorite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.favs), nil
}
func (f *fakeHGAccount) SetCloudFavorite(_ context.Context, id string, add bool) ([]hg.CloudFavorite, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.favWrites = append(f.favWrites, onOff(add, "+", "-")+id)
	if f.favErr != nil {
		return nil, f.favErr
	}
	return slices.Clone(f.favs), nil
}
func (f *fakeHGAccount) CloudReservations(_ context.Context, online bool) ([]hg.CloudReservation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(onOff(online, f.online, f.upcoming)), nil
}
func (f *fakeHGAccount) CloudReserve(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reserves = append(f.reserves, id)
	f.upcoming = append(f.upcoming, hg.CloudReservation{Series: hg.Series{ID: id, Title: "新季"}})
	return nil
}

func (f *fakeHGAccount) snapshot() (uploads []hg.CloudProgress, favWrites []string, cancelled []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.uploads), slices.Clone(f.favWrites), slices.Clone(f.cancelled)
}

func newHGAuthTestApp(t *testing.T, acct *fakeHGAccount) (*app, *ui.Tester) {
	t.Helper()
	testQRImage = qrPNG(t)
	a, tt := newHGTestApp(t, &stubHGService{})
	a.newHGAccount = func(hg.Service) hgAccountAPI { return acct }
	a.switchMode(modeHongguo)
	tt.Frame()
	return a, tt
}

func TestHGQRLoginModalSignsIn(t *testing.T) {
	old := hgQRPollInterval
	hgQRPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { hgQRPollInterval = old })
	acct := &fakeHGAccount{polls: []hg.QRPollResult{{Status: hg.QRScanned}, {Status: hg.QRConfirmed}}}
	a, tt := newHGAuthTestApp(t, acct)

	if err := tt.Click("登录"); err != nil {
		t.Fatalf("登录 pill: %v; texts=%q", err, tt.Texts())
	}
	tt.Frame()
	if !a.hg.auth.loginOpen || !tt.HasText("扫码登录红果短剧") {
		t.Fatalf("login dialog not open: %q", tt.Texts())
	}
	waitUntil(t, a, tt, "signed in", func() bool { return a.hg.auth.signedIn })
	tt.Frame()
	if a.hg.auth.loginOpen || !tt.HasText("已登录红果账号：追剧达人") {
		t.Fatalf("after login: open=%v texts=%q", a.hg.auth.loginOpen, tt.Texts())
	}
	if !tt.HasText("追剧达人") {
		t.Fatalf("account capsule missing: %q", tt.Texts())
	}
}

func TestHGLoginDialogCloseCancelsAttempt(t *testing.T) {
	old := hgQRPollInterval
	hgQRPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { hgQRPollInterval = old })
	acct := &fakeHGAccount{}
	a, tt := newHGAuthTestApp(t, acct)
	a.hgOpenLogin()
	waitUntil(t, a, tt, "qr shown", func() bool { return a.hg.auth.qrBmp != nil && tt.HasText("请使用红果短剧 App 扫码登录") })
	a.switchMode(modeDouyin)
	if a.hg.auth.loginOpen {
		t.Fatal("login dialog survived the mode switch")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, _, cancelled := acct.snapshot(); slices.Contains(cancelled, "attempt-1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("QR attempt not cancelled")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestHGSettingsShowsHongguoAccount(t *testing.T) {
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1", Name: "追剧达人"}}
	a, tt := newHGAuthTestApp(t, acct)
	a.openSettings(settingsAccount)
	tt.Frame()
	if !tt.HasText("红果账号") || !tt.HasText("追剧达人") || !tt.HasText("退出登录") || tt.HasText("抖音账号") {
		t.Fatalf("account page: %q", tt.Texts())
	}
	a.openSettings(settingsHongguo)
	tt.Frame()
	if !tt.HasText("红果账号") || !tt.HasText("匿名设备") {
		t.Fatalf("hongguo page: %q", tt.Texts())
	}
}

func TestHGTrackShowsAccountListsAndKeepsUpcomingOffPlayback(t *testing.T) {
	now := time.Now()
	acct := &fakeHGAccount{
		loggedIn: true,
		account:  hg.Account{BizUserID: "1", Name: "追剧达人"},
		favs:     []hg.CloudFavorite{{Series: hg.Series{ID: "7300000000000000001", Title: "云端追的剧", EpisodeCount: 80}, CollectedAt: now}},
		hist:     []hg.CloudProgress{{Series: hg.Series{ID: "7300000000000000002", Title: "手机上看的剧"}, EpisodeIndex: 12, Position: 75 * time.Second, UpdatedAt: now}},
		upcoming: []hg.CloudReservation{{Series: hg.Series{ID: "reservation:7500000000000000001", Title: "下月新剧", ReleaseStatus: hg.ReleaseUpcoming}, PublishText: "12月8日上线"}},
		online:   []hg.CloudReservation{{Series: hg.Series{ID: "7300000000000000003", Title: "已开播的剧"}, Online: true, Playable: true}},
	}
	a, tt := newHGAuthTestApp(t, acct)
	a.hgSelectRoot(hgRootTrack)
	tt.Frame()
	waitUntil(t, a, tt, "cloud lists loaded", func() bool {
		au := &a.hg.auth
		return au.histLoaded && au.favLoaded && au.resvLoaded
	})
	if err := tt.Click("红果账号"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("云端追的剧") || !tt.HasText("共80集") {
		t.Fatalf("cloud favorites: %q", tt.Texts())
	}
	a.hg.auth.cloudTab = 1
	tt.Frame()
	if !tt.HasText("手机上看的剧") || !tt.HasText("看到第 12 集 · 01:15") {
		t.Fatalf("cloud history: %q", tt.Texts())
	}
	a.hg.auth.cloudTab = 2
	tt.Frame()
	for _, want := range []string{"待上线 (1)", "下月新剧", "12月8日上线", "已上线 (1)", "已开播的剧"} {
		if !tt.HasText(want) {
			t.Fatalf("reservations missing %q: %q", want, tt.Texts())
		}
	}
	_ = tt.Click("下月新剧")
	tt.Frame()
	if a.hg.top() != nil {
		t.Fatalf("non-playable reservation opened page %+v", a.hg.top())
	}
	if err := tt.Click("已开播的剧"); err != nil {
		t.Fatal(err)
	}
	if top := a.hg.top(); top == nil || top.kind != hgPageDetail || top.seriesID != "7300000000000000003" {
		t.Fatalf("playable reservation did not open detail: %+v", top)
	}
}

func TestHGMergedProgressResumesNewerRecord(t *testing.T) {
	a, tt := newHGTestApp(t, &stubHGService{})
	a.switchMode(modeHongguo)
	tt.Frame()
	h := a.hg
	series := hg.Series{ID: "7300000000000000009", Title: "剧"}
	eps := make([]hg.Episode, 10)
	for i := range eps {
		eps[i] = hg.Episode{ID: "ep" + string(rune('a'+i)), Index: i + 1}
	}
	if err := h.hist.RecordProgress(series, eps[2], 40*time.Second); err != nil {
		t.Fatal(err)
	}
	local, _ := h.hist.Get(series.ID)

	h.auth.setCloudHistory([]hg.CloudProgress{{Series: series, EpisodeID: "epg", EpisodeIndex: 7, Position: 90 * time.Second, UpdatedAt: local.UpdatedAt.Add(time.Minute)}})
	e, ok := hgMergedProgress(h, series.ID)
	if !ok || hgResumeEpisodeIndex(eps, e) != 6 || h.savedPosition(series.ID, eps[6]) != 90*time.Second {
		t.Fatalf("newer cloud: idx=%d pos=%v", hgResumeEpisodeIndex(eps, e), h.savedPosition(series.ID, eps[6]))
	}
	if h.savedPosition(series.ID, eps[0]) != 0 {
		t.Fatal("cloud position applied to episode 1")
	}

	h.auth.setCloudHistory([]hg.CloudProgress{{Series: series, EpisodeID: "epg", EpisodeIndex: 7, Position: 90 * time.Second, UpdatedAt: local.UpdatedAt}})
	if e, _ := hgMergedProgress(h, series.ID); hgResumeEpisodeIndex(eps, e) != 2 {
		t.Fatal("tie did not keep this device's record")
	}

	h.auth.setCloudHistory([]hg.CloudProgress{{Series: hg.Series{ID: "7300000000000000010"}, EpisodeID: "unknown", EpisodeIndex: 0, Position: time.Minute, UpdatedAt: time.Now().Add(time.Hour)}})
	if _, ok := hgMergedProgress(h, "7300000000000000010"); ok {
		t.Fatal("cloud record without an episode became a resume point")
	}
}

func TestHGProgressUploadThrottlesAndCoalesces(t *testing.T) {
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}, uploadGo: make(chan struct{})}
	a, _ := newHGAuthTestApp(t, acct)
	series := hg.Series{ID: "7300000000000000001", EpisodeCount: 50}
	ep := hg.Episode{ID: "7400000000000000001", Index: 3}

	a.hgSyncProgress(series, ep, 10*time.Second, time.Minute, true)
	a.hgSyncProgress(series, ep, 12*time.Second, time.Minute, false) // inside 30 s
	a.hgSyncProgress(series, ep, 20*time.Second, time.Minute, true)  // waits behind the first
	a.hgSyncProgress(series, ep, 25*time.Second, time.Minute, true)  // replaces the waiting one
	waitForUploads := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			if ups, _, _ := acct.snapshot(); len(ups) >= n {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d uploads", n)
			}
			select {
			case fn := <-a.posted:
				fn()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	waitForUploads(1)
	acct.uploadGo <- struct{}{}
	waitForUploads(2)
	acct.uploadGo <- struct{}{}
	ups, _, _ := acct.snapshot()
	if len(ups) != 2 || ups[0].Position != 10*time.Second || ups[1].Position != 25*time.Second || ups[1].EpisodeIndex != 3 || ups[1].EpisodeCount != 50 {
		t.Fatalf("uploads = %+v", ups)
	}
}

func TestHGLogoutWipesAccountStateAndDropsLateReplies(t *testing.T) {
	acct := &fakeHGAccount{
		loggedIn: true,
		account:  hg.Account{BizUserID: "1", Name: "追剧达人"},
		hist:     []hg.CloudProgress{{Series: hg.Series{ID: "7300000000000000002"}, EpisodeIndex: 2, UpdatedAt: time.Now()}},
		favs:     []hg.CloudFavorite{{Series: hg.Series{ID: "7300000000000000001", Title: "甲"}}},
		uploadGo: make(chan struct{}),
	}
	a, tt := newHGAuthTestApp(t, acct)
	waitUntil(t, a, tt, "cloud loaded", func() bool { return a.hg.auth.histLoaded && a.hg.auth.favLoaded })
	a.hgSyncProgress(hg.Series{ID: "7300000000000000005"}, hg.Episode{ID: "1", Index: 1}, time.Minute, 0, true)
	gen := a.hg.auth.gen

	a.hg.auth.accountOpen = true
	tt.Frame()
	if err := tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	au := &a.hg.auth
	if au.signedIn || len(au.hist) != 0 || len(au.favs) != 0 || au.histBy != nil || au.gen != gen+1 || acct.logouts != 1 {
		t.Fatalf("state after logout: %+v", au)
	}
	close(acct.uploadGo)
	deadline := time.After(200 * time.Millisecond)
	for done := false; !done; {
		select {
		case fn := <-a.posted:
			fn()
		case <-deadline:
			done = true
		}
	}
	if _, ok := au.histBy["7300000000000000005"]; ok || au.upBusy {
		t.Fatal("upload reply from before logout landed in the new state")
	}
	tt.Frame()
	if !tt.HasText("登录") {
		t.Fatalf("login pill missing after logout: %q", tt.Texts())
	}
}

func TestHGFavoriteToggleSyncsAccount(t *testing.T) {
	acct := &fakeHGAccount{loggedIn: true, account: hg.Account{BizUserID: "1"}}
	a, tt := newHGAuthTestApp(t, acct)
	s := hg.Series{ID: "7300000000000000001", Title: "甲"}
	a.hgToggleFavorite(s)
	waitUntil(t, a, tt, "favorite written", func() bool { _, w, _ := acct.snapshot(); return len(w) == 1 })

	acct.mu.Lock()
	acct.favErr = errors.New("收藏暂时未同步，请稍后重试")
	acct.mu.Unlock()
	a.hgToggleFavorite(s)
	waitUntil(t, a, tt, "failure toast", func() bool {
		return tt.HasText("红果账号追剧没同步上：收藏暂时未同步，请稍后重试")
	})
	if _, w, _ := acct.snapshot(); !slices.Equal(w, []string{"+7300000000000000001", "-7300000000000000001"}) {
		t.Fatalf("writes = %v", w)
	}
	if a.hg.hist.IsFavorited(s.ID) {
		t.Fatal("local favorite does not follow the user's toggle")
	}
}
