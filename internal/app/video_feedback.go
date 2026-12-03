package app

import (
	"errors"
	"time"

	"douyin/internal/dy"
)

type videoFeedbackAction uint8

const (
	feedbackRecommend videoFeedbackAction = iota
	feedbackNotInterested
)

type videoFeedbackState struct {
	pending     bool
	recommended *bool
}

func (a *app) videoRecommended(s *slot) bool {
	if !a.signedIn {
		return false
	}
	if state := a.videoFeedback[s.v.ID]; state != nil && state.recommended != nil {
		return *state.recommended
	}
	return s.v.Recommended
}

func (a *app) canMarkNotInterested(s *slot) bool {
	return a.mode == modeDouyin && s != nil && s.v.ID != "" && s.v.Live == nil &&
		a.markNotInterested != nil && a.cur() == a.feed
}

func (a *app) sendVideoFeedback(s *slot, action videoFeedbackAction) {
	if a.mode != modeDouyin || s == nil || a.shownVideo() != s || s.v.ID == "" || s.v.Live != nil {
		return
	}
	p := a.cur()
	id, nav := s.v.ID, a.lastNav
	want := !a.videoRecommended(s)
	label := onOff(want, "推荐给朋友", "取消推荐")
	var send func() error
	if action == feedbackNotInterested {
		if !a.canMarkNotInterested(s) {
			return
		}
		mark := a.markNotInterested
		send = func() error { return mark(id) }
		label = "不感兴趣"
	} else {
		if a.setRecommended == nil {
			return
		}
		set := a.setRecommended
		send = func() error { return set(id, want) }
	}
	if !a.signedIn {
		a.openActiveLogin()
		return
	}
	state := a.videoFeedback[id]
	if state == nil {
		if a.videoFeedback == nil {
			a.videoFeedback = make(map[string]*videoFeedbackState)
		}
		state = &videoFeedbackState{}
		a.videoFeedback[id] = state
	}
	if state.pending {
		return
	}
	state.pending = true
	a.moreOpen = false
	go func() {
		err := send()
		a.post(func() {
			if a.videoFeedback[id] != state {
				return
			}
			state.pending = false
			if err == nil && action == feedbackRecommend {
				state.recommended = &want
			}
			if state.recommended == nil {
				delete(a.videoFeedback, id)
			}
			if a.mode != modeDouyin {
				return
			}
			if err != nil {
				a.toast = label + "没成功：" + err.Error()
				if errors.Is(err, dy.ErrNeedLogin) {
					a.recheckLogin(label)
				}
				return
			}
			if action == feedbackRecommend {
				a.toast = onOff(want, "已推荐给朋友", "已取消推荐")
				return
			}
			a.toast = "已标记不感兴趣"
			if a.shownVideo() == s && a.cur() == p && a.lastNav == nav {
				a.moveVideo(p, p.idx+1, 1, time.Now())
			}
		})
	}()
}
