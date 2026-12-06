package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"douyin/internal/dy"
	"github.com/egoist/mygo/ui"
)

// The 下载 key saves the video showing as a job of 下载列表; pressed again
// while it runs, it starts no second download. 取消 stops it, which the next
// launch shows 已中断; 重试 there reads the post again and saves it (#272).
func TestDownloadKeyCancelRestartRetry(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	downloads := filepath.Join(home, "Downloads")
	useDownloads(t, downloads)
	var slow atomic.Int32
	c, _ := fakeDouyin(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/aweme/detail/"):
			io.WriteString(w, `{"status_code":0,"aweme_detail":{"aweme_id":"9","desc":"标题九","video":{"play_addr":{"url_list":["https://x.test/aweme/v1/play/?id=9"]}}}}`)
		case r.URL.Path == "/slow.mp4":
			slow.Add(1)
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "half")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			io.WriteString(w, "complete")
		}
	})
	settings := filepath.Join(home, "settings.json")
	s := &slot{v: dy.Video{ID: "9", Author: "作者", Desc: "标题九", PlayURL: "https://x.test/slow.mp4"}}
	a := withRoots(&app{pages: []*page{{title: "推荐", done: true, list: []*slot{s}}}, c: c, settingsFile: settings, posted: make(chan func(), 256)})
	a.loadDyDownloads()
	ready(t, s)
	tt := newTester(a)
	tt.Frame()

	tt.Key(0, ui.KeyV)
	waitFor(t, a, tt, func() bool { return len(a.dl.jobs) == 1 && strings.HasPrefix(a.dl.jobs[0].status, "下载中") })
	tt.Key(0, ui.KeyV)
	a.save(&slot{v: s.v}) // the same post opened again elsewhere, as from 我的喜欢
	tt.Frame()
	if len(a.dl.jobs) != 1 || slow.Load() != 1 || s.saved != "保存中…" {
		t.Fatalf("pressed again: %d jobs, %d downloads, saved %q", len(a.dl.jobs), slow.Load(), s.saved)
	}

	if err := tt.Click("下载列表"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("取消: %v (texts %q)", err, tt.Texts())
	}
	waitFor(t, a, tt, func() bool { return tt.HasText("已中断") })
	dst := filepath.Join(downloads, "抖音-作者-9.mp4")
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) || s.saved != "" {
		t.Fatalf("cancelled: .part %v, saved %q", err, s.saved)
	}

	a2 := withRoots(&app{pages: []*page{{title: "推荐", done: true}}, c: c, settingsFile: settings, posted: make(chan func(), 256)})
	a2.loadDyDownloads()
	a2.dl.open = true
	tt2 := newTester(a2)
	tt2.Frame()
	if !tt2.HasText("标题九") || !tt2.HasText("已中断") {
		t.Fatalf("after a restart: %q", tt2.Texts())
	}
	if err := tt2.Click("重试"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, a2, tt2, func() bool { return tt2.HasText("已完成") })
	if b, err := os.ReadFile(dst); string(b) != "complete" || err != nil {
		t.Fatalf("retried: %q, %v", b, err)
	}
	a3 := &app{settingsFile: settings}
	a3.loadDyDownloads()
	if len(a3.dl.jobs) != 1 || !a3.dl.jobs[0].Completed {
		t.Fatalf("kept %+v", a3.dl.jobs)
	}
}
