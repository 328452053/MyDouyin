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
