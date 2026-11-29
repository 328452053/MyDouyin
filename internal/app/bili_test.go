package app

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/media"
)

type stubBiliService struct {
	mu sync.Mutex

	recommendFn func(ctx context.Context, freshIdx int) ([]bili.Video, error)
	regionFn    func(ctx context.Context, tid int, page int) ([]bili.Video, bool, error)
	popularFn   func(ctx context.Context, page int) ([]bili.Video, bool, error)
	rankingFn   func(ctx context.Context, rid int) ([]bili.Video, error)
	searchFn    func(ctx context.Context, keyword string, page int) ([]bili.Video, bool, error)
	suggestFn   func(ctx context.Context, term string) ([]string, error)
	hotSearchFn func(ctx context.Context) ([]bili.HotWord, error)
	detailFn    func(ctx context.Context, bvid string) (bili.VideoDetail, error)
	relatedFn   func(ctx context.Context, bvid string) ([]bili.Video, error)
	playURLFn   func(ctx context.Context, bvid string, cid int64, qn int) (bili.Playback, error)
	danmakuFn   func(ctx context.Context, cid int64, duration time.Duration) ([]bili.Danmaku, error)
	commentsFn  func(ctx context.Context, aid int64, offset string, sortMode int) (bili.CommentPage, error)
	repliesFn   func(ctx context.Context, aid, rootRPID int64, page int) (bili.CommentPage, error)

	// Phase 2 auth, subtitles/chapters, and interaction hooks
	loggedIn        bool
	account         bili.Account
	navFn           func(ctx context.Context) (bili.Account, bool, error)
	qrGenerateFn    func(ctx context.Context) (bili.QRCode, error)
	qrPollFn        func(ctx context.Context, key string) (bili.QRPollResult, error)
	refreshCookieFn func(ctx context.Context) (bool, error)
	logoutFn        func(ctx context.Context) error
	playerInfoFn    func(ctx context.Context, bvid string, cid int64) (bili.PlayerInfo, error)
	fetchSubtitleFn func(ctx context.Context, rawURL string) ([]bili.SubtitleCue, error)
	videoRelFn      func(ctx context.Context, bvid string) (bili.VideoRelation, error)
	authorRelFn     func(ctx context.Context, mid int64) (bool, error)
	likeVideoFn     func(ctx context.Context, bvid string, like bool) error
	coinVideoFn     func(ctx context.Context, bvid string, count int, alsoLike bool) error
	tripleVideoFn   func(ctx context.Context, bvid string) (bili.VideoRelation, error)
	favFoldersFn    func(ctx context.Context, aid int64) ([]bili.FavFolder, error)
	favoriteVideoFn func(ctx context.Context, aid int64, addIDs, delIDs []int64) error
	followAuthorFn  func(ctx context.Context, mid int64, follow bool) error
	postCommentFn   func(ctx context.Context, aid, rootRPID, parentRPID int64, message string) (bili.Comment, error)
	likeCommentFn   func(ctx context.Context, aid, rpid int64, like bool) error
	sendDanmakuFn   func(ctx context.Context, aid, cid int64, at time.Duration, text string, color uint32, mode int) (int64, error)
	reportProgFn    func(ctx context.Context, aid, cid int64, progress time.Duration) error

	// Phase 3 hooks
	dynamicFn       func(ctx context.Context, offset string) (bili.DynamicPage, error)
	historyFn       func(ctx context.Context, cursor bili.HistoryCursor) (bili.HistoryPage, error)
	favResourcesFn  func(ctx context.Context, folderID int64, page int) ([]bili.Video, bool, error)
	watchLaterFn    func(ctx context.Context) ([]bili.Video, error)
	addWatchLaterFn func(ctx context.Context, bvid string) error
	remWatchLaterFn func(ctx context.Context, aid int64) error
	spaceProfileFn  func(ctx context.Context, mid int64) (bili.SpaceProfile, error)
	spaceVideosFn   func(ctx context.Context, mid int64, page int, order, fallback string) ([]bili.Video, bool, bool, error)
	searchUsersFn   func(ctx context.Context, keyword string, page int) ([]bili.SearchUser, bool, error)
	searchPGCFn     func(ctx context.Context, keyword string, page int) ([]bili.PGCSeason, bool, error)
	searchLiveFn    func(ctx context.Context, keyword string, page int) ([]bili.LiveRoom, bool, error)
	liveRecFn       func(ctx context.Context, page int) ([]bili.LiveRoom, bool, error)
	liveRoomInfoFn  func(ctx context.Context, roomID int64) (bili.LiveRoom, error)
	livePlayURLFn   func(ctx context.Context, roomID int64, qn int) (bili.LivePlayback, error)
	liveDanmuInfoFn func(ctx context.Context, roomID int64) (bili.LiveDanmuInfo, error)
	liveConnectFn   func(ctx context.Context, roomID int64, onEvent func(bili.LiveEvent)) (func(), error)
	sendLiveDMFn    func(ctx context.Context, roomID int64, msg string) error
	pgcIndexFn      func(ctx context.Context, seasonType int, page int) ([]bili.PGCSeason, bool, error)
	pgcDetailFn     func(ctx context.Context, seasonID, epID int64) (bili.PGCSeason, error)
	pgcPlayURLFn    func(ctx context.Context, epID, cid int64, qn int) (bili.Playback, error)

	recommendFresh []int
	regionCalls    []int
	playCalls      []int64
}

func (s *stubBiliService) Recommend(ctx context.Context, freshIdx int) ([]bili.Video, error) {
	s.mu.Lock()
	s.recommendFresh = append(s.recommendFresh, freshIdx)
	fn := s.recommendFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, freshIdx)
	}
	return nil, nil
}

func (s *stubBiliService) RegionFeed(ctx context.Context, tid int, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	s.regionCalls = append(s.regionCalls, tid)
	fn := s.regionFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, tid, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) Popular(ctx context.Context, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.popularFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) Ranking(ctx context.Context, rid int) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.rankingFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, rid)
	}
	return nil, nil
}

func (s *stubBiliService) Search(ctx context.Context, keyword string, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.searchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) Suggest(ctx context.Context, term string) ([]string, error) {
	s.mu.Lock()
	fn := s.suggestFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, term)
	}
	return nil, nil
}

func (s *stubBiliService) HotSearch(ctx context.Context) ([]bili.HotWord, error) {
	s.mu.Lock()
	fn := s.hotSearchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubBiliService) VideoDetail(ctx context.Context, bvid string) (bili.VideoDetail, error) {
	s.mu.Lock()
	fn := s.detailFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoDetail{Video: bili.Video{BVID: bvid}}, nil
}

func (s *stubBiliService) Related(ctx context.Context, bvid string) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.relatedFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return nil, nil
}

func (s *stubBiliService) PlayURL(ctx context.Context, bvid string, cid int64, qn int) (bili.Playback, error) {
	s.mu.Lock()
	s.playCalls = append(s.playCalls, cid)
	fn := s.playURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, cid, qn)
	}
	return bili.Playback{
		BVID:         bvid,
		CID:          cid,
		Quality:      64,
		QualityLabel: "720P",
		URL:          "https://cdn.example/video.mp4",
		Duration:     3 * time.Minute,
		MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/", "User-Agent": bili.DefaultUA},
	}, nil
}

func (s *stubBiliService) Danmaku(ctx context.Context, cid int64, duration time.Duration) ([]bili.Danmaku, error) {
	s.mu.Lock()
	fn := s.danmakuFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, cid, duration)
	}
	return nil, nil
}

func (s *stubBiliService) Comments(ctx context.Context, aid int64, offset string, sortMode int) (bili.CommentPage, error) {
	s.mu.Lock()
	fn := s.commentsFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, offset, sortMode)
	}
	return bili.CommentPage{}, nil
}

func (s *stubBiliService) Replies(ctx context.Context, aid, rootRPID int64, page int) (bili.CommentPage, error) {
	s.mu.Lock()
	fn := s.repliesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rootRPID, page)
	}
	return bili.CommentPage{}, nil
}

func (s *stubBiliService) FetchImage(context.Context, string) ([]byte, error) { return nil, nil }
func (s *stubBiliService) MediaClient() *http.Client                           { return nil }

func (s *stubBiliService) LoggedIn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loggedIn
}

func (s *stubBiliService) CurrentAccount() bili.Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.account
}

func (s *stubBiliService) NavAccount(ctx context.Context) (bili.Account, bool, error) {
	s.mu.Lock()
	fn, acc, ok := s.navFn, s.account, s.loggedIn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return acc, ok, nil
}

func (s *stubBiliService) QRGenerate(ctx context.Context) (bili.QRCode, error) {
	s.mu.Lock()
	fn := s.qrGenerateFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return bili.QRCode{URL: "https://passport.bilibili.com/scan?key=TEST", Key: "TEST"}, nil
}

func (s *stubBiliService) QRPoll(ctx context.Context, key string) (bili.QRPollResult, error) {
	s.mu.Lock()
	fn := s.qrPollFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, key)
	}
	return bili.QRPollResult{Status: bili.QRWaiting, Message: "等待扫码"}, nil
}

func (s *stubBiliService) CheckAndRefreshCookie(ctx context.Context) (bool, error) {
	s.mu.Lock()
	fn := s.refreshCookieFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return false, nil
}

func (s *stubBiliService) Logout(ctx context.Context) error {
	s.mu.Lock()
	fn := s.logoutFn
	s.loggedIn = false
	s.account = bili.Account{}
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil
}

func (s *stubBiliService) PlayerInfo(ctx context.Context, bvid string, cid int64) (bili.PlayerInfo, error) {
	s.mu.Lock()
	fn := s.playerInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, cid)
	}
	return bili.PlayerInfo{}, nil
}

func (s *stubBiliService) FetchSubtitle(ctx context.Context, rawURL string) ([]bili.SubtitleCue, error) {
	s.mu.Lock()
	fn := s.fetchSubtitleFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, rawURL)
	}
	return nil, nil
}

func (s *stubBiliService) VideoRelation(ctx context.Context, bvid string) (bili.VideoRelation, error) {
	s.mu.Lock()
	fn := s.videoRelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoRelation{}, nil
}

func (s *stubBiliService) AuthorRelation(ctx context.Context, mid int64) (bool, error) {
	s.mu.Lock()
	fn := s.authorRelFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid)
	}
	return false, nil
}

func (s *stubBiliService) LikeVideo(ctx context.Context, bvid string, like bool) error {
	s.mu.Lock()
	fn := s.likeVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, like)
	}
	return nil
}

func (s *stubBiliService) CoinVideo(ctx context.Context, bvid string, count int, alsoLike bool) error {
	s.mu.Lock()
	fn := s.coinVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid, count, alsoLike)
	}
	return nil
}

func (s *stubBiliService) TripleVideo(ctx context.Context, bvid string) (bili.VideoRelation, error) {
	s.mu.Lock()
	fn := s.tripleVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return bili.VideoRelation{Liked: true, Coins: 2, Favorited: true}, nil
}

func (s *stubBiliService) FavFolders(ctx context.Context, aid int64) ([]bili.FavFolder, error) {
	s.mu.Lock()
	fn := s.favFoldersFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid)
	}
	return nil, nil
}

func (s *stubBiliService) FavoriteVideo(ctx context.Context, aid int64, addIDs, delIDs []int64) error {
	s.mu.Lock()
	fn := s.favoriteVideoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, addIDs, delIDs)
	}
	return nil
}

func (s *stubBiliService) FollowAuthor(ctx context.Context, mid int64, follow bool) error {
	s.mu.Lock()
	fn := s.followAuthorFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid, follow)
	}
	return nil
}

func (s *stubBiliService) PostComment(ctx context.Context, aid, rootRPID, parentRPID int64, message string) (bili.Comment, error) {
	s.mu.Lock()
	fn := s.postCommentFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rootRPID, parentRPID, message)
	}
	return bili.Comment{RPID: 1, Author: "我", Content: message, Created: time.Now()}, nil
}

func (s *stubBiliService) LikeComment(ctx context.Context, aid, rpid int64, like bool) error {
	s.mu.Lock()
	fn := s.likeCommentFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, rpid, like)
	}
	return nil
}

func (s *stubBiliService) SendDanmaku(ctx context.Context, aid, cid int64, at time.Duration, text string, color uint32, mode int) (int64, error) {
	s.mu.Lock()
	fn := s.sendDanmakuFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, cid, at, text, color, mode)
	}
	return 1, nil
}

func (s *stubBiliService) ReportProgress(ctx context.Context, aid, cid int64, progress time.Duration) error {
	s.mu.Lock()
	fn := s.reportProgFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid, cid, progress)
	}
	return nil
}

func (s *stubBiliService) DynamicVideos(ctx context.Context, offset string) (bili.DynamicPage, error) {
	s.mu.Lock()
	fn := s.dynamicFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, offset)
	}
	return bili.DynamicPage{}, nil
}

func (s *stubBiliService) History(ctx context.Context, cursor bili.HistoryCursor) (bili.HistoryPage, error) {
	s.mu.Lock()
	fn := s.historyFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, cursor)
	}
	return bili.HistoryPage{}, nil
}

func (s *stubBiliService) FavResources(ctx context.Context, folderID int64, page int) ([]bili.Video, bool, error) {
	s.mu.Lock()
	fn := s.favResourcesFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, folderID, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) WatchLater(ctx context.Context) ([]bili.Video, error) {
	s.mu.Lock()
	fn := s.watchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func (s *stubBiliService) AddWatchLater(ctx context.Context, bvid string) error {
	s.mu.Lock()
	fn := s.addWatchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, bvid)
	}
	return nil
}

func (s *stubBiliService) RemoveWatchLater(ctx context.Context, aid int64) error {
	s.mu.Lock()
	fn := s.remWatchLaterFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, aid)
	}
	return nil
}

func (s *stubBiliService) SpaceProfile(ctx context.Context, mid int64) (bili.SpaceProfile, error) {
	s.mu.Lock()
	fn := s.spaceProfileFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid)
	}
	return bili.SpaceProfile{MID: mid}, nil
}

func (s *stubBiliService) SpaceVideos(ctx context.Context, mid int64, page int, order, fallback string) ([]bili.Video, bool, bool, error) {
	s.mu.Lock()
	fn := s.spaceVideosFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, mid, page, order, fallback)
	}
	return nil, false, false, nil
}

func (s *stubBiliService) SearchUsers(ctx context.Context, keyword string, page int) ([]bili.SearchUser, bool, error) {
	s.mu.Lock()
	fn := s.searchUsersFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) SearchPGC(ctx context.Context, keyword string, page int) ([]bili.PGCSeason, bool, error) {
	s.mu.Lock()
	fn := s.searchPGCFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) SearchLive(ctx context.Context, keyword string, page int) ([]bili.LiveRoom, bool, error) {
	s.mu.Lock()
	fn := s.searchLiveFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyword, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) LiveRecommend(ctx context.Context, page int) ([]bili.LiveRoom, bool, error) {
	s.mu.Lock()
	fn := s.liveRecFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) LiveRoomInfo(ctx context.Context, roomID int64) (bili.LiveRoom, error) {
	s.mu.Lock()
	fn := s.liveRoomInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID)
	}
	return bili.LiveRoom{RoomID: roomID, LiveStatus: 1}, nil
}

func (s *stubBiliService) LivePlayURL(ctx context.Context, roomID int64, qn int) (bili.LivePlayback, error) {
	s.mu.Lock()
	fn := s.livePlayURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, qn)
	}
	return bili.LivePlayback{
		RoomID:       roomID,
		LiveStatus:   1,
		Quality:      250,
		QualityLabel: "超清",
		URLs:         []string{"https://hls.example/live.m3u8"},
		MediaHeaders: map[string]string{"Referer": "https://live.bilibili.com/"},
	}, nil
}

func (s *stubBiliService) LiveDanmuInfo(ctx context.Context, roomID int64) (bili.LiveDanmuInfo, error) {
	s.mu.Lock()
	fn := s.liveDanmuInfoFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID)
	}
	return bili.LiveDanmuInfo{}, nil
}

func (s *stubBiliService) LiveConnect(ctx context.Context, roomID int64, onEvent func(bili.LiveEvent)) (func(), error) {
	s.mu.Lock()
	fn := s.liveConnectFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, onEvent)
	}
	return func() {}, nil
}

func (s *stubBiliService) SendLiveDanmaku(ctx context.Context, roomID int64, msg string) error {
	s.mu.Lock()
	fn := s.sendLiveDMFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, roomID, msg)
	}
	return nil
}

func (s *stubBiliService) PGCIndex(ctx context.Context, seasonType int, page int) ([]bili.PGCSeason, bool, error) {
	s.mu.Lock()
	fn := s.pgcIndexFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonType, page)
	}
	return nil, false, nil
}

func (s *stubBiliService) PGCSeasonDetail(ctx context.Context, seasonID, epID int64) (bili.PGCSeason, error) {
	s.mu.Lock()
	fn := s.pgcDetailFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, seasonID, epID)
	}
	return bili.PGCSeason{SeasonID: seasonID}, nil
}

func (s *stubBiliService) PGCPlayURL(ctx context.Context, epID, cid int64, qn int) (bili.Playback, error) {
	s.mu.Lock()
	fn := s.pgcPlayURLFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, epID, cid, qn)
	}
	return bili.Playback{
		BVID:         "ep1",
		CID:          cid,
		Quality:      80,
		QualityLabel: "1080P",
		URL:          "https://cdn.example/pgc.mp4",
		Duration:     24 * time.Minute,
		MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
	}, nil
}

type biliOpenedPlayers struct {
	mu   sync.Mutex
	list []*fakeHGVideoPlayer
}

func (o *biliOpenedPlayers) add(fp *fakeHGVideoPlayer) {
	o.mu.Lock()
	o.list = append(o.list, fp)
	o.mu.Unlock()
}

func (o *biliOpenedPlayers) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.list)
}

func (o *biliOpenedPlayers) at(i int) *fakeHGVideoPlayer {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.list[i]
}

func newBiliTestApp(t *testing.T, svc bili.Service) (*app, *ui.Tester, *biliOpenedPlayers) {
	t.Helper()
	dir := t.TempDir()
	opened := &biliOpenedPlayers{}
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(dir, "settings.json"),
		volume:       1,
		speed:        1,
		newBiliService: func(bili.Config) bili.Service {
			return svc
		},
		openBiliStream: func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
			fp := &fakeHGVideoPlayer{
				url:    rawURL,
				opts:   opts,
				dur:    3 * time.Minute,
				volume: 1,
				speed:  1,
			}
			opened.add(fp)
			return players{vp: fp}, nil
		},
	})
	tt := newTester(a)
	t.Cleanup(func() {
		a.biliClose()
	})
	return a, tt, opened
}

func TestBiliModeSwitchLazyInitAndPersistence(t *testing.T) {
	initCalls := 0
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 1, BVID: "BV1aa411c7m1", CID: 11, Title: "B站推荐视频"}}, nil
		},
	}
	dir := t.TempDir()
	settingsPath := filepath.Join(dir, "settings.json")
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 64),
		settingsFile: settingsPath,
		volume:       1,
		speed:        1,
		newBiliService: func(bili.Config) bili.Service {
			initCalls++
			return svc
		},
	})
	tt := newTester(a)
	tt.Frame()
	if a.bili != nil || initCalls != 0 {
		t.Fatalf("expected lazy bili init in Douyin mode, got initCalls=%d", initCalls)
	}

	// Cmd+4 enters MyBili mode.
	tt.Key(ui.Cmd, ui.Key4)
	tt.Frame()
	if a.mode != modeBili || a.windowTitle() != "MyBili" || a.brandLogo() != biliLogo {
		t.Fatalf("mode=%v title=%q logo=%v", a.mode, a.windowTitle(), a.brandLogo())
	}
	if p := paletteFor(false, modeBili); p.accent != biliAccent {
		t.Fatalf("modeBili accent = %v, want %v", p.accent, biliAccent)
	}
	if initCalls != 1 {
		t.Fatalf("initCalls = %d, want 1", initCalls)
	}

	// Verify persisted mode restores cleanly.
	a.saveSettings()
	reloaded := &app{}
	reloaded.loadSettings(settingsPath)
	if reloaded.mode != modeBili {
		t.Fatalf("reloaded mode = %v, want modeBili", reloaded.mode)
	}
}

func TestBiliOriginalHomepagePartitionsRefreshPopularRankSearch(t *testing.T) {
	svc := &stubBiliService{
		recommendFn: func(_ context.Context, freshIdx int) ([]bili.Video, error) {
			if freshIdx == 1 {
				return []bili.Video{
					{
						AID: 10, BVID: "BV1rcmd00001", CID: 101,
						Title:    "Go 原生桌面客户端实录",
						Duration: 754 * time.Second,
						Owner:    bili.Author{MID: 1, Name: "硬核UP"},
						Stat:     bili.Stat{View: 125000, Danmaku: 430},
					},
				}, nil
			}
			return []bili.Video{
				{
					AID: 11, BVID: "BV1rcmd00002", CID: 102,
					Title: "换一换后的新推荐",
					Owner: bili.Author{MID: 2, Name: "二号UP"},
				},
			}, nil
		},
		regionFn: func(_ context.Context, tid int, _ int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 20, BVID: "BV1food00001", CID: 201, Title: "深夜拉面探店", Owner: bili.Author{Name: "美食家"}},
			}, true, nil
		},
		popularFn: func(context.Context, int) ([]bili.Video, bool, error) {
			return []bili.Video{
				{AID: 30, BVID: "BV1hot000001", CID: 301, Title: "全站热门第一弹", Owner: bili.Author{Name: "热门UP"}},
			}, false, nil
		},
		rankingFn: func(_ context.Context, rid int) ([]bili.Video, error) {
			if rid == 36 {
				return []bili.Video{{AID: 41, BVID: "BV1rk0000002", CID: 402, Title: "知识区榜首", Owner: bili.Author{Name: "教授"}}}, nil
			}
			return []bili.Video{{AID: 40, BVID: "BV1rk0000001", CID: 401, Title: "全站排行榜冠军", Owner: bili.Author{Name: "冠军UP"}}}, nil
		},
		hotSearchFn: func(context.Context) ([]bili.HotWord, error) {
			return []bili.HotWord{{Keyword: "黑神话", ShowName: "黑神话新实机"}}, nil
		},
		searchFn: func(_ context.Context, kw string, _ int) ([]bili.Video, bool, error) {
			return []bili.Video{{AID: 50, BVID: "BV1srch00001", CID: 501, Title: "搜索结果：" + kw, Owner: bili.Author{Name: "搜索UP"}}}, false, nil
		},
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home recommend and hot search loaded", func() bool {
		return a.bili != nil && a.bili.hotLoaded && a.bili.homeList(0).loaded
	})

	if !tt.HasText("Go 原生桌面客户端实录") || !tt.HasText("12.5万") || !tt.HasText("12:34") || !tt.HasText("硬核UP") {
		t.Fatalf("homepage card missing expected fields: %q", tt.Texts())
	}

	// "换一换" loads a fresh batch and replaces the screen.
	if err := tt.Click("换一换"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "home refreshed batch", func() bool {
		return a.bili.homeList(0).loaded && len(a.bili.homeList(0).items) == 1 && a.bili.homeList(0).items[0].BVID == "BV1rcmd00002"
	})
	if !tt.HasText("换一换后的新推荐") {
		t.Fatalf("refreshed batch not visible: %q", tt.Texts())
	}

	// Switch to 美食 partition (v2 tid 1020).
	if err := tt.Click("美食"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "food partition loaded", func() bool {
		return a.bili.partitionID == 1020 && a.bili.homeList(1020).loaded
	})
	if !tt.HasText("深夜拉面探店") {
		t.Fatalf("food partition card missing: %q", tt.Texts())
	}

	// Switch to 热门 and 排行榜.
	a.biliSelectRoot(biliRootPopular)
	tt.Frame()
	waitUntil(t, a, tt, "popular loaded", func() bool { return a.bili.popular.loaded })
	if !tt.HasText("全站热门第一弹") {
		t.Fatalf("popular item missing: %q", tt.Texts())
	}

	a.biliSelectRoot(biliRootRank)
	tt.Frame()
	waitUntil(t, a, tt, "rank loaded", func() bool { return a.bili.rankList(0).loaded })
	if !tt.HasText("全站排行榜冠军") {
		t.Fatalf("rank item missing: %q", tt.Texts())
	}
	if err := tt.Click("知识"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "knowledge rank loaded", func() bool { return a.bili.rankRID == 36 && a.bili.rankList(36).loaded })
	if !tt.HasText("知识区榜首") {
		t.Fatalf("knowledge rank missing: %q", tt.Texts())
	}

	// Search keyword and verify results.
	a.biliSearch("Go语言")
	tt.Frame()
	waitUntil(t, a, tt, "search loaded", func() bool {
		top := a.bili.top()
		return top != nil && top.kind == biliPageSearch && top.results.loaded
	})
	if !tt.HasText("搜索结果：Go语言") {
		t.Fatalf("search result missing: %q", tt.Texts())
	}

	// Direct BV ID input opens the player immediately.
	a.biliSearch("https://www.bilibili.com/video/BV1nVs16tESg/")
	tt.Frame()
	if !a.biliPlaying() || a.bili.player.video.BVID != "BV1nVs16tESg" {
		t.Fatalf("direct BV search did not open player: playing=%v", a.biliPlaying())
	}

	// Render cleanly in dark theme as well.
	a.orbit.theme = "dark"
	tt.Frame()
}

func TestBiliPlayerMultiPartDanmakuCommentsAndRelated(t *testing.T) {
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{
				AID: 100, BVID: "BV1play00001", CID: 1001,
				Title: "多P教学视频", Duration: 3 * time.Minute,
				Owner: bili.Author{MID: 9, Name: "讲师甲"},
				Stat:  bili.Stat{View: 88000, Danmaku: 520, Like: 6600, Coin: 3200, Favorite: 4100},
			}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			if bvid == "BV1rel000002" {
				return bili.VideoDetail{
					Video: bili.Video{AID: 200, BVID: bvid, CID: 2001, Title: "相关下一条", Duration: 2 * time.Minute},
					Pages: []bili.Page{{CID: 2001, Index: 1, Part: "正片", Duration: 2 * time.Minute}},
				}, nil
			}
			return bili.VideoDetail{
				Video: bili.Video{
					AID: 100, BVID: bvid, CID: 1001, Title: "多P教学视频",
					Desc: "这是简介内容", Duration: 3 * time.Minute,
					Owner: bili.Author{MID: 9, Name: "讲师甲"},
					Stat:  bili.Stat{View: 88000, Danmaku: 520, Like: 6600, Coin: 3200, Favorite: 4100},
				},
				Pages: []bili.Page{
					{CID: 1001, Index: 1, Part: "第一章", Duration: 3 * time.Minute},
					{CID: 1002, Index: 2, Part: "第二章", Duration: 4 * time.Minute},
				},
			}, nil
		},
		danmakuFn: func(_ context.Context, cid int64, _ time.Duration) ([]bili.Danmaku, error) {
			if cid == 1002 {
				return []bili.Danmaku{{ID: 2, At: 25 * time.Second, Mode: 1, Color: 0xFFFFFF, Text: "第二章打卡"}}, nil
			}
			return []bili.Danmaku{{ID: 1, At: 15 * time.Second, Mode: 1, Color: 0xFB7299, Text: "前方高能弹幕"}}, nil
		},
		commentsFn: func(_ context.Context, aid int64, _ string, _ int) (bili.CommentPage, error) {
			return bili.CommentPage{
				Items: []bili.Comment{{
					RPID: 700, Author: "观众A", Content: "讲得真清楚", Likes: 99, ReplyCount: 1, Location: "北京",
				}},
				Total:        50,
				GuestLimited: true,
			}, nil
		},
		repliesFn: func(_ context.Context, _, _ int64, _ int) (bili.CommentPage, error) {
			return bili.CommentPage{
				Items: []bili.Comment{{RPID: 701, Author: "观众B", Content: "同感！"}},
			}, nil
		},
		relatedFn: func(context.Context, string) ([]bili.Video, error) {
			return []bili.Video{{AID: 200, BVID: "BV1rel000002", CID: 2001, Title: "相关下一条", Owner: bili.Author{Name: "关联UP"}}}, nil
		},
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })

	if err := tt.Click("多P教学视频"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player, detail, danmaku, comments, related loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.pl.vp != nil && bp.detailLoaded && bp.dmLoaded && bp.relatedLoaded && bp.comments != nil && bp.comments.loaded
	})

	if opened.len() != 1 || opened.at(0).opts.Headers["Referer"] == "" {
		t.Fatalf("expected PlayURL opened with Bilibili Referer header, got %d", opened.len())
	}

	// Space pauses, Right seeks +5s.
	tt.Key(0, ui.KeySpace)
	tt.Frame()
	if !a.bili.player.paused {
		t.Fatal("expected Space to pause Bilibili playback")
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	p0 := opened.at(0)
	p0.mu.Lock()
	seeks0 := append([]time.Duration(nil), p0.seeks...)
	p0.mu.Unlock()
	if len(seeks0) == 0 || seeks0[0] != 5*time.Second {
		t.Fatalf("expected Right arrow to seek +5s, got seeks=%v", seeks0)
	}

	// Switch to part 2 via 选集 tab.
	a.bili.player.drawerTab = biliDrawerTabParts
	tt.Frame()
	if err := tt.Click("P2  第二章"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "part 2 stream and danmaku loaded", func() bool {
		return a.bili.player.partIdx == 1 && a.bili.player.pl.vp != nil && opened.len() == 2 && a.bili.player.dmLoaded && len(a.bili.player.danmaku) == 1 && a.bili.player.danmaku[0].Text == "第二章打卡"
	})
	p0.mu.Lock()
	p0Closed := p0.closed
	p0.mu.Unlock()
	if !p0Closed {
		t.Fatal("expected part 1 player closed on part switch")
	}

	// Danmaku drawer click seeks to bullet timestamp.
	a.bili.player.drawerTab = biliDrawerTabDanmaku
	tt.Frame()
	if err := tt.Click("00:25 第二章打卡"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := opened.at(1).Position(); got != 25*time.Second {
		t.Fatalf("danmaku click seek pos = %v, want 25s", got)
	}

	// Comments drawer renders comment, expands replies, and shows guest notice.
	a.bili.player.drawerTab = biliDrawerTabComments
	tt.Frame()
	if !tt.HasText("讲得真清楚") || !tt.HasText("游客模式") {
		t.Fatalf("comments drawer missing content: %q", tt.Texts())
	}
	if err := tt.Click("展开 1 条回复"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "sub replies loaded", func() bool {
		th := a.bili.player.comments.threads[700]
		return th != nil && th.loaded && len(th.items) == 1
	})
	if !tt.HasText("同感！") {
		t.Fatalf("expanded reply missing: %q", tt.Texts())
	}

	// Related tab click switches to the related video.
	a.bili.player.drawerTab = biliDrawerTabRelated
	tt.Frame()
	if err := tt.Click("相关下一条"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "related video playing", func() bool {
		return a.bili.player != nil && a.bili.player.video.BVID == "BV1rel000002" && a.bili.player.pl.vp != nil && opened.len() == 3
	})

	// Escape exits player and closes media cleanly.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.biliPlaying() || a.bili.player != nil {
		t.Fatal("expected Escape to close Bilibili player and return to feed")
	}
	p2 := opened.at(2)
	p2.mu.Lock()
	p2Closed := p2.closed
	p2.mu.Unlock()
	if !p2Closed {
		t.Fatal("expected active player closed on Escape")
	}
}

func TestBiliQRLoginUpgradesPlayerToDASH(t *testing.T) {
	var (
		mu        sync.Mutex
		pollCalls int
	)
	svc := &stubBiliService{}
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{
			AID: 200, BVID: "BV1dash000001", CID: 2001, Title: "4K 测试片",
			Duration: 3 * time.Minute, Owner: bili.Author{MID: 88, Name: "影视飓风"},
		}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		return bili.VideoDetail{
			Video: bili.Video{AID: 200, BVID: bvid, CID: 2001, Title: "4K 测试片", Duration: 3 * time.Minute, Owner: bili.Author{MID: 88, Name: "影视飓风"}},
			Pages: []bili.Page{{CID: 2001, Index: 1, Part: "正片", Duration: 3 * time.Minute}},
		}, nil
	}
	svc.playURLFn = func(_ context.Context, bvid string, cid int64, _ int) (bili.Playback, error) {
		if svc.LoggedIn() {
			return bili.Playback{
				BVID: bvid, CID: cid, Quality: 80, QualityLabel: "1080P",
				URL:      "https://upos.bilivideo.com/v1080.m4s",
				Duration: 3 * time.Minute,
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: 80, URLs: []string{"https://upos.bilivideo.com/v1080.m4s"}, InitRange: "0-983", IndexRange: "984-1527", Codecs: "avc1.640032", Width: 1920, Height: 1080},
					Audio: &bili.DASHMedia{ID: 30280, URLs: []string{"https://upos.bilivideo.com/a192.m4s"}, InitRange: "0-600", IndexRange: "601-900", Codecs: "mp4a.40.2"},
				},
				MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
			}, nil
		}
		return bili.Playback{
			BVID: bvid, CID: cid, Quality: 64, QualityLabel: "720P",
			URL:          "https://upos.bilivideo.com/720.mp4",
			Duration:     3 * time.Minute,
			MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
		}, nil
	}
	svc.qrPollFn = func(context.Context, string) (bili.QRPollResult, error) {
		mu.Lock()
		pollCalls++
		n := pollCalls
		mu.Unlock()
		if n == 1 {
			return bili.QRPollResult{Status: bili.QRScanned, Message: "已扫码，请在手机上点击确认"}, nil
		}
		acc := bili.Account{MID: 42000, Name: "大会员测试号", Level: 6, VIPType: 2, VIPLabel: "年度大会员", Coins: 66}
		svc.mu.Lock()
		svc.loggedIn = true
		svc.account = acc
		svc.mu.Unlock()
		return bili.QRPollResult{Status: bili.QRSuccess, Message: "登录成功", Account: acc}, nil
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	a.bili.qrPollInterval = 15 * time.Millisecond
	waitUntil(t, a, tt, "feed loaded", func() bool { return tt.HasText("4K 测试片") })

	if err := tt.Click("4K 测试片"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "guest 720p opened", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && opened.len() == 1
	})
	if opened.at(0).opts.DASH != nil {
		t.Fatal("expected guest playback to use 720P durl without DASH")
	}

	// Click top-right 登录 -> QR dialog opens, polls to success, upgrades active video to 1080P DASH!
	if err := tt.Click("登录"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "QR login succeeded and upgraded stream to DASH", func() bool {
		return a.bili.signedIn && !a.bili.loginOpen && opened.len() == 2 && a.bili.player != nil && a.bili.player.pl.vp != nil
	})
	if a.bili.account.Name != "大会员测试号" {
		t.Fatalf("unexpected signed-in account: %+v", a.bili.account)
	}
	if opened.at(1).opts.DASH == nil || opened.at(1).opts.DASH.Video.Width != 1920 || opened.at(1).opts.DASH.Audio == nil {
		t.Fatalf("expected post-login reload to use DASH with video+audio, got %+v", opened.at(1).opts.DASH)
	}
}

func TestBiliSubtitlesChaptersAndInteractions(t *testing.T) {
	var (
		mu             sync.Mutex
		likedVideo     bool
		followedAuthor bool
		sentDanmaku    string
		postedComment  string
		likedCommentID int64
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "小明", Level: 5},
	}
	svc.recommendFn = func(context.Context, int) ([]bili.Video, error) {
		return []bili.Video{{
			AID: 300, BVID: "BV1sub000001", CID: 3001, Title: "字幕互动测试",
			Duration: 2 * time.Minute, Owner: bili.Author{MID: 99, Name: "老师UP"},
			Stat: bili.Stat{View: 1000, Like: 10, Coin: 5, Favorite: 3},
		}}, nil
	}
	svc.detailFn = func(_ context.Context, bvid string) (bili.VideoDetail, error) {
		return bili.VideoDetail{
			Video: bili.Video{
				AID: 300, BVID: bvid, CID: 3001, Title: "字幕互动测试",
				Duration: 2 * time.Minute, Owner: bili.Author{MID: 99, Name: "老师UP"},
				Stat: bili.Stat{View: 1000, Like: 10, Coin: 5, Favorite: 3},
			},
			Pages: []bili.Page{{CID: 3001, Index: 1, Part: "P1", Duration: 2 * time.Minute}},
		}, nil
	}
	svc.playerInfoFn = func(context.Context, string, int64) (bili.PlayerInfo, error) {
		return bili.PlayerInfo{
			Subtitles: []bili.SubtitleTrack{{ID: 1, Lang: "ai-zh", Label: "中文（自动生成）", URL: "https://aisubtitle.hdslb.com/1.json"}},
			Chapters:  []bili.Chapter{{From: 0, To: 30 * time.Second, Title: "片头"}, {From: 30 * time.Second, To: 2 * time.Minute, Title: "正片"}},
		}, nil
	}
	svc.fetchSubtitleFn = func(context.Context, string) ([]bili.SubtitleCue, error) {
		return []bili.SubtitleCue{{From: 0, To: 10 * time.Second, Text: "这里是字幕测试文本"}}, nil
	}
	svc.commentsFn = func(context.Context, int64, string, int) (bili.CommentPage, error) {
		return bili.CommentPage{
			Total: 1,
			Items: []bili.Comment{{RPID: 555, Author: "热评用户", Content: "前排支持", Likes: 8}},
		}, nil
	}
	svc.likeVideoFn = func(_ context.Context, _ string, like bool) error {
		mu.Lock()
		likedVideo = like
		mu.Unlock()
		return nil
	}
	svc.followAuthorFn = func(_ context.Context, _ int64, follow bool) error {
		mu.Lock()
		followedAuthor = follow
		mu.Unlock()
		return nil
	}
	svc.sendDanmakuFn = func(_ context.Context, _, _ int64, _ time.Duration, text string, _ uint32, _ int) (int64, error) {
		mu.Lock()
		sentDanmaku = text
		mu.Unlock()
		return 12345, nil
	}
	svc.postCommentFn = func(_ context.Context, _, _, _ int64, msg string) (bili.Comment, error) {
		mu.Lock()
		postedComment = msg
		mu.Unlock()
		return bili.Comment{RPID: 556, Author: "小明", Content: msg, Created: time.Now()}, nil
	}
	svc.likeCommentFn = func(_ context.Context, _, rpid int64, _ bool) error {
		mu.Lock()
		likedCommentID = rpid
		mu.Unlock()
		return nil
	}

	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	waitUntil(t, a, tt, "feed ready", func() bool { return tt.HasText("字幕互动测试") })
	if err := tt.Click("字幕互动测试"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player + info + comments loaded", func() bool {
		bp := a.bili.player
		return bp != nil && bp.pl.vp != nil && bp.infoLoaded && bp.comments != nil && bp.comments.loaded
	})

	// Select subtitle track -> verify subtitle cue renders on stage!
	a.biliSelectSubtitle(a.bili.player, 0)
	waitUntil(t, a, tt, "subtitle cue visible", func() bool {
		return len(a.bili.player.subCues) == 1 && tt.HasText("这里是字幕测试文本")
	})

	// Click + 关注 and Like button.
	if err := tt.Click("+ 关注"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("10"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "follow and like updated", func() bool {
		return a.bili.player.following && a.bili.player.rel.Liked && a.bili.player.video.Stat.Like == 11
	})

	// Post comment and like existing comment.
	a.bili.player.cmDraft = "做得很棒"
	a.biliPostComment(a.bili.player)
	a.biliToggleCommentLike(a.bili.player.comments, 555)
	waitUntil(t, a, tt, "comment posted", func() bool {
		return len(a.bili.player.comments.items) == 2 && a.bili.player.comments.items[0].Content == "做得很棒"
	})

	// Send danmaku -> optimistically inserted into bp.danmaku!
	a.bili.player.dmDraft = "弹幕打卡"
	a.biliSendDanmaku(a.bili.player)
	waitUntil(t, a, tt, "danmaku sent and inserted", func() bool {
		return len(a.bili.player.danmaku) == 1 && a.bili.player.danmaku[0].Text == "弹幕打卡"
	})

	mu.Lock()
	defer mu.Unlock()
	if !likedVideo || !followedAuthor || sentDanmaku != "弹幕打卡" || postedComment != "做得很棒" || likedCommentID != 555 {
		t.Fatalf("missing service calls: like=%v follow=%v dm=%q cm=%q likeCm=%d", likedVideo, followedAuthor, sentDanmaku, postedComment, likedCommentID)
	}
}

func TestBiliPhase3DynamicMineSpacePGCAndLive(t *testing.T) {
	var (
		mu          sync.Mutex
		wsClosed    bool
		sentLiveMsg string
	)
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "小明", Level: 6, VIPType: 2},
	}
	svc.dynamicFn = func(context.Context, string) (bili.DynamicPage, error) {
		return bili.DynamicPage{Items: []bili.Video{{BVID: "BV1dyn000001", CID: 11, Title: "动态新片", Owner: bili.Author{MID: 99, Name: "影视飓风"}}}}, nil
	}
	svc.historyFn = func(context.Context, bili.HistoryCursor) (bili.HistoryPage, error) {
		return bili.HistoryPage{Items: []bili.HistoryItem{{Video: bili.Video{BVID: "BV1his000001", CID: 12, Title: "历史回看", Duration: 5 * time.Minute}, Progress: 90 * time.Second}}}, nil
	}
	svc.favFoldersFn = func(context.Context, int64) ([]bili.FavFolder, error) {
		return []bili.FavFolder{{ID: 501, Title: "默认收藏夹", Count: 1}}, nil
	}
	svc.favResourcesFn = func(context.Context, int64, int) ([]bili.Video, bool, error) {
		return []bili.Video{{BVID: "BV1fav000001", Title: "收藏好片"}}, false, nil
	}
	svc.watchLaterFn = func(context.Context) ([]bili.Video, error) {
		return []bili.Video{{AID: 800, BVID: "BV1wl0000001", Title: "稍后再看片"}}, nil
	}
	svc.spaceProfileFn = func(_ context.Context, mid int64) (bili.SpaceProfile, error) {
		return bili.SpaceProfile{MID: mid, Name: "影视飓风", Fans: 19000000, Level: 6, Sign: "无限进步"}, nil
	}
	svc.spaceVideosFn = func(context.Context, int64, int, string, string) ([]bili.Video, bool, bool, error) {
		return []bili.Video{{BVID: "BV1spc000001", Title: "空间投稿1"}}, false, false, nil
	}
	svc.pgcIndexFn = func(context.Context, int, int) ([]bili.PGCSeason, bool, error) {
		return []bili.PGCSeason{{SeasonID: 47836, Title: "测试番剧", Badge: "大会员", IndexShow: "全2话", Score: "9.8"}}, false, nil
	}
	svc.pgcDetailFn = func(context.Context, int64, int64) (bili.PGCSeason, error) {
		return bili.PGCSeason{
			SeasonID: 47836, Title: "测试番剧", IndexShow: "全2话", Score: "9.8",
			Episodes: []bili.PGCEpisode{
				{EPID: 1001, AID: 1, CID: 2001, BVID: "BV1ep1000001", Title: "1", LongTitle: "开篇", Duration: 24 * time.Minute},
				{EPID: 1002, AID: 2, CID: 2002, BVID: "BV1ep2000002", Title: "2", LongTitle: "激战", Duration: 24 * time.Minute},
			},
		}, nil
	}
	svc.liveRecFn = func(context.Context, int) ([]bili.LiveRoom, bool, error) {
		return []bili.LiveRoom{{RoomID: 8888, UID: 99, Title: "直播写代码", UName: "技术主播", AreaName: "科技", Online: 12000, LiveStatus: 1}}, false, nil
	}
	svc.liveConnectFn = func(_ context.Context, _ int64, onEvent func(bili.LiveEvent)) (func(), error) {
		go func() {
			time.Sleep(15 * time.Millisecond)
			onEvent(bili.LiveEvent{Kind: bili.LiveEventDanmaku, User: "观众A", Text: "实时弹幕到达"})
			onEvent(bili.LiveEvent{Kind: bili.LiveEventSuperChat, User: "老板B", Text: "给主播加鸡腿", PriceCNY: 30})
		}()
		return func() {
			mu.Lock()
			wsClosed = true
			mu.Unlock()
		}, nil
	}
	svc.sendLiveDMFn = func(_ context.Context, _ int64, msg string) error {
		mu.Lock()
		sentLiveMsg = msg
		mu.Unlock()
		return nil
	}

	a, tt, opened := newBiliTestApp(t, svc)
	a.switchMode(modeBili)

	// 1. Dynamic tab
	a.biliSelectRoot(biliRootDynamic)
	waitUntil(t, a, tt, "dynamic loaded", func() bool { return tt.HasText("动态新片") })

	// 2. Mine tabs: History -> Favorites -> Watch Later
	a.biliSelectRoot(biliRootMine)
	waitUntil(t, a, tt, "history loaded", func() bool { return tt.HasText("历史回看") })
	if err := tt.Click("收藏夹"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "favorites loaded", func() bool { return tt.HasText("收藏好片") })
	if err := tt.Click("稍后再看"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "watch later loaded", func() bool { return tt.HasText("稍后再看片") })

	// 3. UP Space
	a.biliOpenSpace(99, "影视飓风", "")
	waitUntil(t, a, tt, "space loaded", func() bool { return tt.HasText("无限进步") && tt.HasText("空间投稿1") })

	// 4. PGC catalog -> open season -> plays EP1 -> switch to EP2
	a.biliSelectRoot(biliRootPGC)
	waitUntil(t, a, tt, "pgc catalog loaded", func() bool { return tt.HasText("测试番剧") })
	if err := tt.Click("测试番剧"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "pgc ep1 playing", func() bool {
		return a.bili.player != nil && a.bili.player.pgc != nil && a.bili.player.pl.vp != nil && opened.len() == 1
	})
	if err := tt.Click("第2话  激战"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "pgc ep2 playing", func() bool {
		return a.bili.player.pgcEpIdx == 1 && a.bili.player.pl.vp != nil && opened.len() == 2
	})

	// 5. Live lobby -> open live room -> receive WS danmaku + SC -> send chat -> Escape closes WS
	a.biliSelectRoot(biliRootLive)
	waitUntil(t, a, tt, "live lobby loaded", func() bool { return tt.HasText("直播写代码") })
	if err := tt.Click("直播写代码"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "live stream + WS events arrived", func() bool {
		return a.bili.live != nil && a.bili.live.pl.vp != nil && a.bili.live.wsOnline && tt.HasText("实时弹幕到达") && tt.HasText("给主播加鸡腿")
	})
	a.bili.live.chatDraft = "主播666"
	a.biliSendLiveChat(a.bili.live)
	waitUntil(t, a, tt, "live chat sent", func() bool { return tt.HasText("主播666") })

	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.biliLivePlaying() || a.bili.live != nil {
		t.Fatal("expected Escape to exit live room")
	}
	mu.Lock()
	defer mu.Unlock()
	if !wsClosed || sentLiveMsg != "主播666" {
		t.Fatalf("expected WS closed and chat sent: wsClosed=%v msg=%q", wsClosed, sentLiveMsg)
	}
}

func TestBiliDASHCoreMediaFallbackAndQualityRetention(t *testing.T) {
	svc := &stubBiliService{
		loggedIn: true,
		account:  bili.Account{MID: 77, Name: "Margma", VIPType: 2},
		pgcDetailFn: func(context.Context, int64, int64) (bili.PGCSeason, error) {
			return bili.PGCSeason{
				SeasonID: 28747, Title: "凡人修仙传",
				Episodes: []bili.PGCEpisode{
					{EPID: 733316, AID: 1, CID: 1022370693, BVID: "BV1fr0000001", Title: "1", LongTitle: "风起天南", Duration: 20 * time.Minute},
					{EPID: 733317, AID: 2, CID: 1022370694, BVID: "BV1fr0000002", Title: "正片", LongTitle: "特别篇", Duration: 20 * time.Minute},
				},
			}, nil
		},
		pgcPlayURLFn: func(context.Context, int64, int64, int) (bili.Playback, error) {
			return bili.Playback{
				BVID: "ep733316", CID: 1022370693, Quality: 120, QualityLabel: "4K",
				AcceptQualities: []bili.QualityOption{
					{QN: 125, Label: "真彩 HDR"},
					{QN: 120, Label: "超清 4K"},
					{QN: 80, Label: "高清 1080P"},
				},
				URL:      "https://cdn.example/4k.m4s",
				Duration: 20 * time.Minute,
				DASH: &bili.DASHStream{
					Video: bili.DASHMedia{ID: 120, URLs: []string{"https://cdn.example/4k.m4s"}, InitRange: "0-99", IndexRange: "100-199", Codecs: "hev1.1.6.L153.90"},
				},
				FallbackDASH: []*bili.DASHStream{
					{Video: bili.DASHMedia{ID: 80, URLs: []string{"https://cdn.example/1080p.m4s"}, InitRange: "0-99", IndexRange: "100-199", Codecs: "avc1.640032"}},
				},
				MediaHeaders: map[string]string{"Referer": "https://www.bilibili.com/"},
			}, nil
		},
	}

	a, tt, opened := newBiliTestApp(t, svc)
	var attempts int
	a.openBiliStream = func(_ context.Context, rawURL string, opts media.StreamOptions, _ bool) (players, error) {
		attempts++
		if attempts == 1 {
			return players{}, errors.New("media: The operation couldn't be completed. (CoreMediaErrorDomain error -12927.)")
		}
		fp := &fakeHGVideoPlayer{url: rawURL, opts: opts, dur: 20 * time.Minute, volume: 1, speed: 1}
		opened.add(fp)
		return players{vp: fp}, nil
	}

	a.switchMode(modeBili)
	a.biliOpenPGC(28747, 733316, "凡人修仙传", "")
	waitUntil(t, a, tt, "PGC auto-recovered from -12927 via FallbackDASH", func() bool {
		return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.errMsg == ""
	})
	if a.bili.player.pb.Quality != 80 || a.bili.player.pb.QualityLabel != "1080P" {
		t.Fatalf("expected fallback quality 80/1080P, got %d/%q", a.bili.player.pb.Quality, a.bili.player.pb.QualityLabel)
	}
	if len(a.bili.player.pb.AcceptQualities) != 3 {
		t.Fatalf("expected 3 AcceptQualities preserved, got %d", len(a.bili.player.pb.AcceptQualities))
	}
	if got := pgcEpisodeLabel(bili.PGCEpisode{Title: "正片", LongTitle: "特别篇"}); got != "正片  特别篇" {
		t.Fatalf("pgcEpisodeLabel(non-numeric) = %q, want %q", got, "正片  特别篇")
	}

	// Verify AcceptQualities are preserved even when ALL streams fail (so quality menu works!).
	a.openBiliStream = func(context.Context, string, media.StreamOptions, bool) (players, error) {
		return players{}, errors.New("media: all failed")
	}
	a.biliPlayPGCEpisode(1)
	waitUntil(t, a, tt, "stream error surfaced with preserved AcceptQualities", func() bool {
		return a.bili.player != nil && a.bili.player.errMsg != "" && !a.bili.player.loading
	})
	if len(a.bili.player.pb.AcceptQualities) != 3 {
		t.Fatalf("expected AcceptQualities preserved on stream failure, got %d", len(a.bili.player.pb.AcceptQualities))
	}
}

// In a narrow 网页全屏 the player's bar gives up what it has no room for and
// stays inside the window, its 切换侧栏 kept, as 红果's.
func TestBiliPlayerNarrowTheaterBar(t *testing.T) {
	svc := &stubBiliService{
		recommendFn: func(context.Context, int) ([]bili.Video, error) {
			return []bili.Video{{AID: 100, BVID: "BV1narrow001", CID: 1001, Title: "窄窗口视频", Duration: 3 * time.Minute}}, nil
		},
		detailFn: func(_ context.Context, bvid string) (bili.VideoDetail, error) {
			return bili.VideoDetail{Video: bili.Video{AID: 100, BVID: bvid, CID: 1001, Title: "窄窗口视频", Duration: 3 * time.Minute},
				Pages: []bili.Page{{CID: 1001, Index: 1, Part: "一", Duration: 3 * time.Minute}, {CID: 1002, Index: 2, Part: "二", Duration: 3 * time.Minute}}}, nil
		},
	}
	a, tt, _ := newBiliTestApp(t, svc)
	a.switchMode(modeBili)
	tt.Frame()
	waitUntil(t, a, tt, "home loaded", func() bool { return a.bili.homeList(0).loaded })
	if err := tt.Click("窄窗口视频"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, a, tt, "player ready", func() bool { return a.bili.player != nil && a.bili.player.pl.vp != nil && a.bili.player.detailLoaded })
	a.bili.player.paused, a.bili.player.drawerOpen, a.theater = true, false, true

	const w = 400
	tt.SetSize(w, 700)
	tt.Frame()
	tt.Frame()
	tt.Move(60, 400)
	tt.Frame()
	for _, name := range []string{"切换侧栏", "全屏", "音量"} {
		ai, ok := tt.Access(name)
		if !ok {
			t.Fatalf("%s gone from a %d px bar", name, w)
		}
		if ai.Bounds.X+ai.Bounds.W > w {
			t.Fatalf("%s at %+v, past the window's %d px", name, ai.Bounds, w)
		}
	}
}
