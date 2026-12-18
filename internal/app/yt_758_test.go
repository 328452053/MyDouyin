package app

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"douyin/internal/yt"
)

// stubYTPlaylists is a signed-in account with playlists of its own.
type stubYTPlaylists struct {
	*stubYTService
	lists []yt.OwnPlaylist
}

func (s *stubYTPlaylists) Playlists(context.Context, string) ([]yt.OwnPlaylist, error) {
	return s.lists, nil
}

func newYT758App(t *testing.T, svc yt.Service) *app {
	t.Helper()
	a := withRoots(&app{
		pages:        []*page{stub("推荐", 1)},
		posted:       make(chan func(), 128),
		settingsFile: filepath.Join(t.TempDir(), "settings.json"),
		newYTService: func(yt.Config) yt.Service { return svc },
	})
	t.Cleanup(func() { a.ytClose() })
	return a
}

// stubYTSearch searches as *yt.Client does, keeping each filter it was given.
type stubYTSearch struct {
	*stubYTService
	mu  sync.Mutex
	got []yt.SearchFilter
}

func (s *stubYTSearch) SearchFiltered(_ context.Context, q string, f yt.SearchFilter, cont string) (yt.FeedPage, error) {
	s.mu.Lock()
	s.got = append(s.got, f)
	s.mu.Unlock()
	return yt.FeedPage{Items: []yt.Video{{ID: "aaaaaaaaaaa", Title: q + " " + f.Type}}}, nil
}

func (s *stubYTSearch) last() yt.SearchFilter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got[len(s.got)-1]
}

func TestYTSearchFilters(t *testing.T) {
	t.Parallel()
	svc := &stubYTSearch{stubYTService: &stubYTService{}}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSearch("lofi")
	waitYTPost(t, a, tt, func() bool { return tt.HasText("lofi ") && tt.HasText("播放量") })
	for _, pill := range []string{"Shorts", "播放量", "本周"} {
		if err := tt.Click(pill); err != nil {
			t.Fatal(err)
		}
		waitYTPost(t, a, tt, func() bool { return !a.yt.top().results.loading })
	}
	want := yt.SearchFilter{Upload: "week", Sort: "views", Type: "shorts"}
	if got := svc.last(); got != want || !tt.HasText("lofi shorts") {
		t.Fatalf("searched with %+v, want %+v", got, want)
	}
	a.ytRefreshKey() // F5 keeps the filter
	waitYTPost(t, a, tt, func() bool { return !a.yt.top().results.loading })
	if got := svc.last(); got != want {
		t.Fatalf("F5 searched with %+v, want %+v", got, want)
	}
}

func TestYTMineListsOwnPlaylists(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var browsed []string
	svc := &stubYTPlaylists{
		stubYTService: &stubYTService{
			hasSession: true,
			libraryFn: func(_ context.Context, bid, cont string) (yt.FeedPage, error) {
				mu.Lock()
				browsed = append(browsed, bid+"|"+cont)
				mu.Unlock()
				if bid == "VLPLtrade" && cont == "" {
					return yt.FeedPage{Items: []yt.Video{{ID: "aaaaaaaaaaa", Title: "Trade one"}}, Continuation: "p2", HasMore: true}, nil
				}
				if bid == "VLPLtrade" {
					return yt.FeedPage{Items: []yt.Video{{ID: "bbbbbbbbbbb", Title: "Trade two"}}}, nil
				}
				return yt.FeedPage{}, nil
			},
		},
		lists: []yt.OwnPlaylist{{ID: yt.WatchLaterID, Title: "稍后观看"}, {ID: "PLtrade", Title: "交易"}},
	}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootMine)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("交易") })
	if n := len(a.yt.mineTabs()); n != 4 {
		t.Fatalf("我的 tabs = %+v, want 稍后观看 once and 交易 after the fixed three", a.yt.mineTabs())
	}
	if err := tt.Click("交易"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Trade one") })
	a.ytLoadMine(a.yt.mineTab, false)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Trade two") })
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(browsed, "VLPLtrade|") || !slices.Contains(browsed, "VLPLtrade|p2") {
		t.Fatalf("browsed %q, want the playlist's first page and then its next", browsed)
	}
}

func TestYTSubsHideShortsAndPickAChannel(t *testing.T) {
	t.Parallel()
	svc := &stubYTService{
		hasSession: true,
		subsFn: func(_ context.Context, cont string) (yt.FeedPage, error) {
			if cont == "" {
				return yt.FeedPage{
					Items:        []yt.Video{{ID: "shortshort1", Title: "A Short", IsShort: true}},
					Continuation: "older", HasMore: true,
					Channels: []yt.SubChannel{{ID: "UCNs0aV5i7TRwQzOyUseS_ww", Name: "KyleX"}},
				}, nil
			}
			return yt.FeedPage{Items: []yt.Video{{ID: "longlong001", Title: "A long one"}}}, nil
		},
		channelFn: func(_ context.Context, id, _ string) (yt.ChannelInfo, error) {
			return yt.ChannelInfo{ID: id, Videos: []yt.Video{{ID: "kylexvideo1", Title: "Kyle's upload"}}}, nil
		},
	}
	a := newYT758App(t, svc)
	tt := newTester(a)
	a.switchMode(modeYouTube)
	a.ytSelectRoot(ytRootSubs)
	waitYTPost(t, a, tt, func() bool { return tt.HasText("A Short") && tt.HasText("KyleX") })
	if err := tt.Click("隐藏 Shorts"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("A long one") })
	if tt.HasText("A Short") {
		t.Fatal("a Short shows with Shorts hidden")
	}
	if err := tt.Click("KyleX"); err != nil {
		t.Fatal(err)
	}
	waitYTPost(t, a, tt, func() bool { return tt.HasText("Kyle's upload") })
	if tt.HasText("A long one") {
		t.Fatal("another channel's video shows with KyleX picked")
	}
}

func TestYTHideShortsLastsAcrossRuns(t *testing.T) {
	dir := t.TempDir()
	y := newYTApp(yt.Config{ProfileDir: dir})
	a := &app{yt: y}
	a.ytSetPrefs(ytPrefs{HideShorts: true})
	if again := newYTApp(yt.Config{ProfileDir: dir}); !again.prefs.HideShorts {
		t.Fatal("隐藏 Shorts was not kept for the next run")
	}
}
