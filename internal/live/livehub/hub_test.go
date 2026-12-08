package livehub

import (
	"context"
	"path/filepath"
	"testing"

	"douyin/internal/bili"
	"douyin/internal/live"
)

type stubBiliService struct {
	bili.Service
	loggedIn bool
	batch    map[int64]bili.LiveRoomBaseInfo
	play     bili.LivePlayback
	sentMsg  string
	sentRoom int64
}

func (s *stubBiliService) LoggedIn() bool { return s.loggedIn }

func (s *stubBiliService) LiveRoomStatusesBatch(_ context.Context, _ []int64) (map[int64]bili.LiveRoomBaseInfo, error) {
	return s.batch, nil
}

func (s *stubBiliService) LiveRoomInfo(_ context.Context, roomID int64) (bili.LiveRoom, error) {
	return bili.LiveRoom{RoomID: roomID, Title: "Test Room", UName: "Anchor", LiveStatus: 1}, nil
}

func (s *stubBiliService) LivePlayURL(_ context.Context, roomID int64, qn int) (bili.LivePlayback, error) {
	pb := s.play
	pb.RoomID = roomID
	if qn > 0 {
		pb.Quality = qn
	}
	return pb, nil
}

func (s *stubBiliService) SendLiveDanmaku(_ context.Context, roomID int64, msg string) error {
	s.sentRoom = roomID
	s.sentMsg = msg
	return nil
}

func TestHubBiliBatchStatusesStreamAndSend(t *testing.T) {
	sb := &stubBiliService{
		loggedIn: true,
		batch: map[int64]bili.LiveRoomBaseInfo{
			6: {RoomID: 5566, ShortID: 6, Title: "LPL Finals", UName: "英雄联盟赛事", AreaName: "英雄联盟", LiveStatus: 1},
		},
		play: bili.LivePlayback{
			Title:      "LPL Finals",
			UName:      "英雄联盟赛事",
			AreaName:   "英雄联盟",
			LiveStatus: 1,
			Quality:    10000,
			AcceptQualities: []bili.LiveQuality{
				{QN: 10000, Label: "原画"},
				{QN: 400, Label: "蓝光"},
			},
			URLs: []string{
				"https://d1--cn-gotcha04.bilivideo.com/live-bvc/stream.flv",
				"https://d1--cn-gotcha04.bilivideo.com/live-bvc/stream.m3u8",
			},
		},
	}

	h, err := New(Config{
		FollowsPath: filepath.Join(t.TempDir(), "follows.json"),
		Bili:        sb,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	ch, added, err := h.Follows().Add(live.Channel{
		Platform: live.PlatformBili,
		RoomID:   "6",
		Name:     "LPL",
	})
	if err != nil || !added {
		t.Fatalf("Add: added=%v err=%v", added, err)
	}

	statuses := h.CheckStatuses(context.Background(), h.Follows().List())
	st, ok := statuses[ch.ID]
	if !ok || st.State != live.StateLive || st.RealRoomID != "5566" || st.Anchor != "英雄联盟赛事" {
		t.Fatalf("unexpected status: ok=%v st=%+v", ok, st)
	}

	plan, err := h.ResolveStream(context.Background(), live.StreamRequest{
		Platform:    live.PlatformBili,
		RoomID:      "6",
		AutoHighest: true,
	})
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if plan.FlvURL == "" || plan.HlsURL == "" || len(plan.Lines) != 2 || len(plan.Qualities) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	if !h.CanSendDanmaku(live.PlatformBili) || h.CanSendDanmaku(live.PlatformHuya) {
		t.Fatalf("unexpected CanSendDanmaku flags")
	}
	if err := h.SendDanmaku(context.Background(), live.PlatformBili, "6", "GG!"); err != nil {
		t.Fatalf("SendDanmaku: %v", err)
	}
	if sb.sentRoom != 6 || sb.sentMsg != "GG!" {
		t.Fatalf("unexpected sent danmaku: room=%d msg=%q", sb.sentRoom, sb.sentMsg)
	}
}
