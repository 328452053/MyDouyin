package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/bili"
	"douyin/internal/hub"
)

type biliPGCList struct {
	items   []bili.PGCSeason
	seen    map[int64]bool
	page    int
	hasMore bool
	loaded  bool
	loading bool
	err     string
	gen     int
	list    ui.ListState
}

func newBiliPGCList() *biliPGCList {
	return &biliPGCList{seen: map[int64]bool{}, page: 1, hasMore: true}
}

func (l *biliPGCList) reset() {
	l.gen++
	l.items = nil
	l.seen = map[int64]bool{}
	l.page = 1
	l.hasMore = true
	l.loaded = false
	l.loading = false
	l.err = ""
	l.list = ui.ListState{}
}

func (l *biliPGCList) appendUnique(items []bili.PGCSeason) {
	if l.seen == nil {
		l.seen = map[int64]bool{}
	}
	for _, s := range items {
		if s.SeasonID > 0 {
			if l.seen[s.SeasonID] {
				continue
			}
			l.seen[s.SeasonID] = true
		}
		l.items = append(l.items, s)
	}
}

func (b *biliApp) pgcList(seasonType int) *biliPGCList {
	if b.pgcLists == nil {
		b.pgcLists = map[int]*biliPGCList{}
	}
	l := b.pgcLists[seasonType]
	if l == nil {
		l = newBiliPGCList()
		b.pgcLists[seasonType] = l
	}
	return l
}

func (a *app) biliSelectPGCType(seasonType int) {
	b := a.ensureBili()
	if b == nil {
		return
	}
	b.pgcType = seasonType
	l := b.pgcList(seasonType)
	if !l.loaded && !l.loading {
		a.biliLoadPGCIndex(seasonType, false)
	}
}

func (a *app) biliLoadPGCIndex(seasonType int, reset bool) {
	b := a.bili
	if b == nil || b.svc == nil {
		return
	}
	if seasonType <= 0 {
		seasonType = 1
	}
	l := b.pgcList(seasonType)
	if reset {
		l.reset()
	}
	if l.loading || (!reset && l.loaded && !l.hasMore) {
		return
	}
	l.loading = true
	l.err = ""
	gen, reqPage, svc := l.gen, max(1, l.page), b.svc

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		items, hasMore, err := svc.PGCIndex(ctx, seasonType, reqPage)
		cancel()
		a.post(func() {
			if a.bili != b || l.gen != gen {
				return
			}
			l.loading = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.loaded = true
			l.err = ""
			l.appendUnique(items)
			l.page = reqPage + 1
			l.hasMore = hasMore
		})
	}()
}

// biliOpenPGC opens a Bangumi / Guochuang / Documentary / Movie season inside
// the unified 16:9 MyBili player with full episode list, DASH playback, danmaku,
// subtitles, and comments. A season named without an episode picks up where
// it was last left (#302); an episode named plays as asked.
func (a *app) biliOpenPGC(seasonID, epID int64, title, cover string) {
	a.biliOpenPGCAt(seasonID, epID, title, cover, 0)
}

func (a *app) biliOpenPGCAt(seasonID, epID int64, title, cover string, resume time.Duration) {
	if seasonID <= 0 && epID <= 0 {
		return
	}
	b := a.ensureBili()
	a.biliReleasePlayer()
	a.biliReleaseLive()

	v := bili.Video{
		BVID:  fmt.Sprintf("ss%d", seasonID),
		Title: biliFirstNonEmpty(title, fmt.Sprintf("番剧 ss%d", seasonID)),
		Cover: cover,
	}
	bp := &biliPlayer{
		video:         v,
		detail:        bili.VideoDetail{Video: v},
		drawerTab:     biliDrawerTabParts,
		activeSubIdx:  -1,
		resume:        max(0, resume),
		comments:      newBiliCommentFeed(0),
		pgcSeasonID:   seasonID,
		pgcWantEPID:   epID,
		pgcAuto:       epID <= 0 && resume <= 0,
		detailLoading: true,
	}
	p := &biliPage{
		kind:  biliPagePlayer,
		title: v.Title,
		video: v,
	}
	if top := b.top(); top != nil && top.kind == biliPagePlayer {
		b.stack[len(b.stack)-1] = p
	} else {
		b.stack = append(b.stack, p)
	}
	b.player = bp
	a.biliLoadPGCDetail(bp)
}

func (a *app) biliLoadPGCDetail(bp *biliPlayer) {
	b := a.bili
	if b == nil || b.svc == nil || bp == nil {
		return
	}
	bp.detailGen++
	bp.detailLoading = true
	bp.detailErr = ""
	bp.pgcStarted = false
	bp.pgcStatusIn = !b.signedIn // nothing to ask B站 for
	gen, sid, eid, svc := bp.detailGen, bp.pgcSeasonID, bp.pgcWantEPID, b.svc
	if b.signedIn && sid > 0 {
		a.biliLoadPGCStatus(bp, sid)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliRequestTimeout)
		season, err := svc.PGCSeasonDetail(ctx, sid, eid)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || bp.detailGen != gen {
				return
			}
			bp.detailLoading = false
			if err != nil {
				bp.detailErr = err.Error()
				return
			}
			bp.detailLoaded = true
			bp.pgc = &season
			bp.epGridInit = false
			bp.drawerTab = biliDrawerTabParts
			bp.video.Title = biliFirstNonEmpty(season.Title, bp.video.Title)
			bp.video.Cover = biliFirstNonEmpty(season.Cover, bp.video.Cover)
			bp.video.Desc = season.Evaluate
			if top := b.top(); top != nil && top.kind == biliPagePlayer {
				top.title = bp.video.Title
			}
			if len(season.Episodes) == 0 {
				bp.errMsg = "该番剧暂无可播放正片"
				return
			}
			if !bp.pgcStatusIn && sid <= 0 && season.SeasonID > 0 {
				a.biliLoadPGCStatus(bp, season.SeasonID) // opened by an episode: its season is known now
			}
			a.biliStartPGC(bp)
		})
	}()
}

// biliPGCStatusTimeout bounds how long a season opened by itself waits for
// B站 to say where it was left before it plays from what this machine knows.
const biliPGCStatusTimeout = 4 * time.Second

// biliLoadPGCStatus asks B站 what it keeps of the viewer and the season:
// where they stopped, and whether they follow it.
func (a *app) biliLoadPGCStatus(bp *biliPlayer, sid int64) {
	b := a.bili
	gen, svc := bp.detailGen, b.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), biliPGCStatusTimeout)
		st, err := svc.PGCUserStatus(ctx, sid)
		cancel()
		a.post(func() {
			if a.bili != b || b.player != bp || bp.detailGen != gen {
				return
			}
			bp.pgcStatusIn = true
			if err == nil {
				bp.pgcStatus = st
			}
			a.biliStartPGC(bp)
		})
	}()
}

// biliStartPGC plays the season's first episode once its detail is in: the
// one asked for, or, for a season opened by itself, once B站 has answered,
// where it was last left.
func (a *app) biliStartPGC(bp *biliPlayer) {
	if bp.pgcStarted || bp.pgc == nil || len(bp.pgc.Episodes) == 0 || (bp.pgcAuto && !bp.pgcStatusIn) {
		return
	}
	bp.pgcStarted = true
	idx, at := 0, bp.resume
	switch {
	case bp.pgcWantEPID > 0:
		for i, ep := range bp.pgc.Episodes {
			if ep.EPID == bp.pgcWantEPID {
				idx = i
				break
			}
		}
	case bp.pgcAuto:
		var local *hub.Item
		if it, ok := a.hub.Get(hub.Bili, biliSeasonID(bp.pgc.SeasonID)); ok {
			local = &it
		}
		var cloud *bili.PGCUserStatus
		if bp.pgcStatus.LastEPID > 0 {
			cloud = &bp.pgcStatus
		}
		if spot, ok := pgcResumeAt(bp.pgc.Episodes, local, cloud); ok {
			idx, at = spot.idx, spot.at
			bp.pgcHint = biliPGCHint{idx: idx, at: at, pending: true}
		}
	}
	a.biliPlayPGCEpisodeAt(idx, at)
}

// pgcWatchedMargin is how near its end an episode counts as watched through,
// so that picking up never lands on its last seconds.
const pgcWatchedMargin = 5 * time.Second

// pgcSpot is an episode of a season and a place in it.
type pgcSpot struct {
	idx int
	at  time.Duration
}

// pgcResumeAt is where a season picks up, from the last place this machine
// (local, the hub's timeline) and B站 (cloud) saw it played. Neither says
// when for both, so the later episode stands, as a season is watched
// forward; within one episode the further place, as hub.Merge keeps it. An
// episode watched through (or within pgcWatchedMargin of its end) moves on
// to the start of the next, or, the last, to its own start. ok is false
// when there is nothing to pick up: the season starts from its beginning.
func pgcResumeAt(eps []bili.PGCEpisode, local *hub.Item, cloud *bili.PGCUserStatus) (pgcSpot, bool) {
	find := func(epid int64) int {
		for i, ep := range eps {
			if epid > 0 && ep.EPID == epid {
				return i
			}
		}
		return -1
	}
	best := pgcSpot{idx: -1}
	consider := func(s pgcSpot) {
		switch {
		case s.idx < 0:
		case s.idx > best.idx:
			best = s
		case s.idx == best.idx && best.at >= 0 && (s.at < 0 || s.at > best.at):
			best.at = s.at // negative, watched through, is furthest
		}
	}
	if local != nil {
		idx := find(local.Ref)
		if idx < 0 && local.Ref == 0 && local.Episode > 0 && local.Episode <= len(eps) {
			idx = local.Episode - 1
		}
		at := local.Progress
		if local.Duration > 0 && at >= local.Duration-pgcWatchedMargin {
			at = -1
		}
		consider(pgcSpot{idx, at})
	}
	if cloud != nil {
		consider(pgcSpot{find(cloud.LastEPID), cloud.LastTime})
	}
	if best.idx < 0 {
		return pgcSpot{}, false
	}
	if d := eps[best.idx].Duration; best.at < 0 || (d > 0 && best.at >= d-pgcWatchedMargin) {
		best.at = 0
		if best.idx+1 < len(eps) {
			best.idx++
		}
	}
	return best, best.idx > 0 || best.at > 0
}

// biliPGCHint is 已为您定位到上次播放, said over the stage for biliPGCHintFor
// once the episode a season picked up at shows, with 从头播放 beside it.
type biliPGCHint struct {
	idx     int
	at      time.Duration
	pending bool // not shown yet: waits for the picture
	until   time.Time
}

const biliPGCHintFor = 6 * time.Second

// biliPGCHintOverlay says where the season picked up, at the stage's lower
// left, across from 空降助手's prompts.
func (a *app) biliPGCHintOverlay(c *ui.Context, bp *biliPlayer, controls bool) {
	h := &bp.pgcHint
	if bp.pgc == nil || h.idx != bp.pgcEpIdx || h.idx >= len(bp.pgc.Episodes) || (!h.pending && h.until.IsZero()) || a.pipOn {
		return
	}
	now := time.Now()
	if h.pending {
		if !videoPictureReady(bp.pl.vp) {
			return
		}
		h.pending, h.until = false, now.Add(biliPGCHintFor)
	}
	if !h.until.After(now) {
		*h = biliPGCHint{}
		return
	}
	c.After(h.until.Sub(now))
	ui.Row(c.Key("bili-pgc-resume")).Absolute().Left(16).Bottom(onOff(controls, rotationVODBottom+rotationButtonSize+10, 24)).
		Height(32).PaddingStart(12).Gap(4).Radius(8).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.7)).Children(func() {
		ui.Text(c, tl(pgcHintText(bp.pgc.Episodes[h.idx], h.at))).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.85)).SingleLine()
		if biliStagePill(c, "bili-pgc-from-start", "从头播放", true) {
			a.biliPGCFromStart(bp)
		}
	})
}

func pgcHintText(ep bili.PGCEpisode, at time.Duration) string {
	where := biliFirstNonEmpty(pgcEpisodeNo(ep), strings.TrimSpace(ep.LongTitle), fmt.Sprintf("EP%d", ep.EPID))
	if at > 0 {
		return fmt.Sprintf("已为您定位到上次播放 %s %s", where, biliClock(at))
	}
	return fmt.Sprintf("已为您定位到上次播放 %s", where)
}

// biliPGCFromStart is 从头播放: the episode picked up at, from its start.
func (a *app) biliPGCFromStart(bp *biliPlayer) {
	bp.pgcHint = biliPGCHint{}
	if bp.pl.vp != nil {
		a.biliSeek(bp, 0)
		return
	}
	a.biliPlayPGCEpisodeAt(bp.pgcEpIdx, 0)
}

func (a *app) biliPlayPGCEpisode(idx int) {
	a.biliPlayPGCEpisodeAt(idx, 0)
}

func (a *app) biliPlayPGCEpisodeAt(idx int, resume time.Duration) {
	b := a.bili
	if b == nil || b.player == nil || b.player.pgc == nil {
		return
	}
	bp := b.player
	eps := bp.pgc.Episodes
	if idx < 0 || idx >= len(eps) {
		return
	}
	if bp.pl.vp != nil { // before the first episode plays there is no place to keep
		a.biliReportProgress(bp, bp.currentPos(), true)
	}
	if idx != bp.pgcHint.idx {
		bp.pgcHint = biliPGCHint{}
	}
	bp.releasePlayer()
	bp.pgcEpIdx = idx
	if idx > 0 {
		gridMode := bp.epGridMode
		if !bp.epGridInit {
			gridMode = len(eps) > 12
		}
		row := idx
		if gridMode {
			row = idx / 5
		}
		bp.partsList.ScrollTo(row, ui.Center)
	}
	ep := eps[idx]
	bp.video.AID = ep.AID
	bp.video.CID = ep.CID
	if ep.BVID != "" {
		bp.video.BVID = ep.BVID
	}
	if ep.Duration > 0 {
		bp.video.Duration = ep.Duration
	}
	bp.pb = bili.Playback{}
	bp.errMsg = ""
	bp.finished = false
	bp.paused = false
	bp.dragging = false
	bp.resume = max(0, resume)
	bp.lastAt = 0
	bp.lastReportSec = 0
	bp.danmaku = nil
	bp.dm = dmField{}
	bp.dmLoaded = false
	bp.dmLoading = false
	bp.dmGen++
	bp.dmList = ui.ListState{}
	bp.infoLoaded = false
	bp.infoLoading = false
	bp.infoGen++
	bp.subtitles = nil
	bp.needLoginSubtitle = false
	bp.activeSubIdx = -1
	bp.subCues = nil
	bp.subGen++
	bp.chapters = nil
	bp.rel = bili.VideoRelation{}
	bp.relLoaded = false
	bp.relGen++
	bp.related = nil
	bp.relatedLoaded = false
	bp.relatedLoading = false
	bp.relatedGen++
	bp.cmReplyRoot = 0
	bp.cmReplyParent = 0
	bp.cmReplyToName = ""

	a.biliLoadStream(bp, ep.CID, bp.resume)
	a.biliLoadDanmaku(bp, ep.CID, ep.Duration)
	if strings.HasPrefix(ep.BVID, "BV") {
		a.biliLoadPlayerInfo(bp, ep.CID)
		a.biliLoadRelations(bp)
	}
	if ep.AID > 0 {
		bp.comments = newBiliCommentFeed(ep.AID)
		a.biliLoadComments(bp.comments, false)
	}
}

func (a *app) biliPGCView(c *ui.Context, b *biliApp) {
	if b.pgcType <= 0 {
		b.pgcType = 1
	}
	winW, _ := a.roomSize(c)
	inset := biliFeedInset(winW)
	ui.Column(c.Key("bili-pgc-header")).Padding(8, inset+barGutter, 0, inset).Children(func() {
		ui.Row(c.Key("bili-pgc-cats")).Height(42).Gap(22).AlignItems(ui.Center).Children(func() {
			for _, pc := range bili.PGCCategories {
				if a.biliUnderlineTab(c, fmt.Sprintf("bpgc:%d", pc.ID), pc.Name, b.pgcType == pc.ID) {
					a.biliSelectPGCType(pc.ID)
				}
			}
			ui.Spacer(c)
			ui.Text(c, tl("番剧影视索引")).FontSize(12).TextColor(pal.faint).SingleLine()
		})
		ui.Box(c).FillWidth().Height(1).Background(pal.hairline)
	})

	l := b.pgcList(b.pgcType)
	a.biliPGCGrid(c, b, fmt.Sprintf("pgc:%d", b.pgcType), l, "暂无番剧影视内容", func() {
		a.biliLoadPGCIndex(b.pgcType, false)
	}, func() {
		a.biliLoadPGCIndex(b.pgcType, len(l.items) == 0)
	})
}

// biliPGCGrid renders a responsive 4..6 column 3:4 portrait poster grid for
// Bangumi / Guochuang / Documentary / Movies.
func (a *app) biliPGCGrid(c *ui.Context, b *biliApp, key string, l *biliPGCList, emptyText string, onMore, onRetry func()) {
	if l == nil {
		return
	}
	w, _ := a.roomSize(c)
	inset := biliFeedInset(w)
	inner := max(480, w-contentLeft-inset*2-barGutter)
	cols := max(4, min(6, int((inner+18)/(178+18))))
	nRows := 0
	if len(l.items) > 0 {
		nRows = (len(l.items) + cols - 1) / cols
	}
	totalRows := nRows + 1
	l.list.KeepOffset = true
	l.list.Key = func(row int) any {
		if row == nRows {
			return "pgc-foot"
		}
		return row
	}

	ui.List(c.Key("bili-pgc-grid:"+key), &l.list, totalRows, func(row int) {
		if row >= nRows-2 && l.hasMore && !l.loading && l.err == "" && onMore != nil {
			onMore()
		}
		if row == nRows {
			ui.Column(c.Key("bpgc-foot")).Padding(16, inset, 32, inset).AlignItems(ui.Center).Children(func() {
				if l.err != "" {
					a.biliErrorBanner(c, key, l.err, onRetry)
					return
				}
				txt := ""
				switch {
				case l.loading:
					txt = "载入中…"
				case l.loaded && len(l.items) == 0:
					txt = emptyText
				case l.loaded && !l.hasMore:
					txt = "没有更多了"
				}
				if txt != "" {
					ui.Text(c, tl(txt)).FontSize(12.5).TextColor(pal.faint)
				}
			})
			return
		}
		start := row * cols
		ui.Row(c).Padding(0, barGutter+inset, 22, inset).Gap(18).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				idx := start + j
				if idx < len(l.items) {
					a.biliPGCCard(c.Key(fmt.Sprintf("pgcc:%d:%d", idx, l.items[idx].SeasonID)), b, l.items[idx]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(12, 0, 0, 0)
}

func (a *app) biliPGCCard(c *ui.Context, b *biliApp, s bili.PGCSeason) ui.Element {
	card := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(7).FocusRing(false).Label(tl(s.Title))
	card.Children(func() {
		poster := ui.Box(c).AspectRatio(3.0/4.0).Radius(6).Clip().Background(pal.well).
			Border(1, onOff(card.Hovered(), pal.cardHoverBd, pal.cardBorder))
		poster.Children(func() {
			if bmp := b.img.getSized(bili.ResizeImageURL(s.Cover, 360, 480), coverEdge); bmp != nil {
				ui.Image(c, bmp).Absolute().Top(0).Left(0).Right(0).Bottom(0).Fit(ui.Cover).Transition(coverFade)
			}
			if s.Badge != "" {
				ui.Box(c).Absolute().Top(6).Right(6).Padding(2, 6).Radius(4).Background(pal.accent).Children(func() {
					ui.Text(c, tl(s.Badge)).FontSize(10).FontWeight(700).TextColor(white).SingleLine()
				})
			}
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(20, 8, 6, 8).Gap(6).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.78), 180).Children(func() {
				if s.IndexShow != "" {
					ui.Text(c, tl(s.IndexShow)).FontSize(11).FontWeight(500).TextColor(white).SingleLine().Grow(1).Shrink(1).MinWidth(0)
				} else {
					ui.Spacer(c)
				}
				if s.Score != "" {
					ui.Text(c, tl(s.Score)).FontSize(12).FontWeight(800).TextColor(ui.Hex("#ffb020")).SingleLine()
				}
			})
		})
		ui.Text(c, tl(s.Title)).FontSize(14).FontWeight(500).
			TextColor(onOff(card.Hovered(), pal.accent, pal.strong)).MaxLines(2)
		if sub := biliFirstNonEmpty(s.SeasonType, s.Areas); sub != "" {
			ui.Text(c, tl(sub)).FontSize(12).TextColor(pal.faint).SingleLine()
		}
	})
	if card.Clicked() {
		a.biliOpenPGC(s.SeasonID, 0, s.Title, s.Cover)
	}
	return card
}

// pgcEpisodeNo is the episode's number as B站 shows it, 第3话, or its
// title when it has no number (正片, SP).
func pgcEpisodeNo(ep bili.PGCEpisode) string {
	t := strings.TrimSpace(ep.Title)
	if isNumericEpTitle(t) {
		return "第" + t + "话"
	}
	return t
}

func pgcEpisodeLabel(ep bili.PGCEpisode) string {
	lt := strings.TrimSpace(ep.LongTitle)
	prefix := pgcEpisodeNo(ep)
	if prefix != "" && lt != "" && prefix != lt {
		return prefix + "  " + lt
	}
	if lt != "" {
		return lt
	}
	if prefix != "" {
		return prefix
	}
	return fmt.Sprintf("EP%d", ep.EPID)
}

func isNumericEpTitle(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r == '.' {
			continue
		}
		return false
	}
	return hasDigit
}
