package app

import (
	"testing"

	"douyin/internal/dy"
)

// #207: 评论区位置 下方, chosen in 设置, opens 抖音's comments under the video
// across the window; the divider between them sizes them and is kept, the
// wheel over them scrolls them rather than going to the next video, and
// closing them gives the video its room back.
func TestCommentsBelowTheVideo(t *testing.T) {
	t.Parallel()
	p := stub("推荐", 3)
	a := withRoots(&app{pages: []*page{p}, settingsFile: t.TempDir() + "/settings.json"})
	tt := newTester(a)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v; texts %q", label, err, tt.Texts())
		}
		tt.Frame()
	}
	click("设置")
	click("评论区位置选择")
	click("下方")
	click("关闭设置")
	if !a.commentsBelow {
		t.Fatal("评论区位置 下方 not chosen")
	}

	items := make([]dy.Comment, 30)
	for i := range items {
		items[i] = dy.Comment{ID: string(rune('a' + i)), Author: "网友", Text: "楼下评论"}
	}
	items[0].Text = "第一条评论"
	a.notes, a.dms = nil, nil
	a.sheet = &sheet{done: true, v: p.list[0].v, items: items}
	tt.Frame()
	tt.Frame()
	shot(t, tt, "comments-below.png")
	split, ok := tt.Access("评论区分隔条")
	divY := split.Bounds.Y + split.Bounds.H - a.commentsH - 6 // the divider, in the gap over the comments
	first, ok2 := tt.Find("第一条评论")
	if !ok || !ok2 || first.Y <= divY {
		t.Fatalf("split %+v (%v), first comment %+v (%v): the comments should open under the video", split.Bounds, ok, first, ok2)
	}
	if right := split.Bounds.X + split.Bounds.W; right > 1100-16+1 {
		t.Fatalf("the video and its comments run to x %v, past the page's edge", right)
	}
	closeBtn, _ := tt.Find("关闭评论")
	if w, _ := tt.Find("第一条评论"); closeBtn.X-w.X < sideW(1100) {
		t.Fatalf("the comments under the video span %v px, no wider than beside it", closeBtn.X-w.X)
	}

	h := a.commentsH
	x, y := split.Bounds.X+split.Bounds.W/2, divY
	tt.Press(x, y)
	tt.Move(x, y-80)
	tt.Release(x, y-80)
	tt.Frame()
	if a.commentsH < h+60 {
		t.Fatalf("dragging the divider up 80 px: comments %v px high, were %v", a.commentsH, h)
	}
	flushTestSettings(t, a)
	next := &app{}
	next.loadSettings(a.settingsFile)
	if !next.commentsBelow || next.commentsH != a.commentsH {
		t.Fatalf("read back: below %v, height %v; want true, %v", next.commentsBelow, next.commentsH, a.commentsH)
	}

	first, _ = tt.Find("第一条评论")
	tt.Scroll(first.X+20, first.Y, 0, 120)
	tt.Frame()
	if p.idx != 0 {
		t.Fatalf("the wheel over the comments went to video %d", p.idx)
	}
	tt.Scroll(x, split.Bounds.Y+40, 0, 120)
	tt.Frame()
	if p.idx != 1 {
		t.Fatalf("the wheel over the video stays at video %d", p.idx)
	}

	click("关闭评论")
	if _, ok := tt.Access("评论区分隔条"); ok || a.sheet != nil {
		t.Fatal("closed, the comments still split the room")
	}
}

// B 站's panel, its comments among its tabs, opens under the video too.
func TestBiliPanelBelowTheVideo(t *testing.T) {
	t.Parallel()
	a, tt := newBiliPlayingApp(t, &stubBiliService{})
	a.commentsBelow = true
	a.bili.player.drawerOpen = true
	tt.Frame()
	tt.Frame()
	shot(t, tt, "bili-below.png")
	split, ok := tt.Access("评论区分隔条")
	divY := split.Bounds.Y + split.Bounds.H - a.commentsH - 6
	stage, ok2 := tt.Access("bili-stage")
	tabs, ok3 := tt.Find("相关推荐")
	if !ok || !ok3 || tabs.Y <= divY {
		t.Fatalf("split %+v (%v), the panel's tabs %+v (%v): the panel should open under the video", split.Bounds, ok, tabs, ok3)
	}
	_, _ = stage, ok2
	a.bili.player.drawerOpen = false
	tt.Frame()
	if _, ok := tt.Access("评论区分隔条"); ok {
		t.Fatal("the panel closed, the room is still split")
	}
}
