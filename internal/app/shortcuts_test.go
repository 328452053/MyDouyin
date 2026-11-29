package app

import (
	"math"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/dy"
	"douyin/internal/media"
)

// The player's keys are Douyin's web player's: → tapped goes on 5 s; held
// past the keyboard's repeat, it plays at 2x until let go of, and the speed
// chosen stays as it was; Z likes.
func TestPlayerKeys(t *testing.T) {
	f, err := media.Open("../../testdata/silent.mp4")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	vd, err := f.Video()
	if err != nil {
		t.Fatal(err)
	}
	var speed atomic.Uint64
	s := &slot{v: dy.Video{ID: "a", Duration: time.Minute}, players: players{dec: &paced{VideoDecoder: vd, speed: &speed}}}
	defer s.dec.Close()
	ready(t, s)
	p := &page{title: "推荐", done: true, list: []*slot{s}}
	a := withRoots(&app{pages: []*page{p}, speed: 1.5})
	a.setLiked = func(string, bool) error { return nil }
	tt := newTester(a)
	tt.Frame()

	tt.Key(0, ui.KeyRight)
	tt.Frame()
	tt.Frame()
	if !s.seeking || s.seekTarget != 5*time.Second || a.rate() != 1.5 {
		t.Fatalf("→ tapped: seeking %v to %v at %gx; want to 5s at 1.5x", s.seeking, s.seekTarget, a.rate())
	}

	s.seeking, s.seekTarget = false, 0
	tt.KeyDown(ui.KeyRight)
	tt.Frame()
	tt.KeyRepeat(0, ui.KeyRight)
	tt.Frame()
	if a.rate() != 2 || math.Float64frombits(a.speedBits.Load()) != 2 || a.speed != 1.5 {
		t.Fatalf("→ held: playing at %gx (decoders %g), speed chosen %g; want 2x over 1.5", a.rate(), math.Float64frombits(a.speedBits.Load()), a.speed)
	}
	tt.KeyUp(ui.KeyRight)
	tt.Frame()
	if a.rate() != 1.5 || math.Float64frombits(a.speedBits.Load()) != 1.5 || s.seeking {
		t.Fatalf("→ let go of: playing at %gx, seeking %v; want 1.5x where it was", a.rate(), s.seeking)
	}

	tt.Key(0, ui.KeyZ)
	tt.Frame()
	if !s.v.Liked {
		t.Fatal("Z did not like the video")
	}
}
