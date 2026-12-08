package core

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"douyin/internal/xm"
)

func TestModeXimalayaVerticalSliceAndEndpoints(t *testing.T) {
	cdn := fakeCDN(t)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/lite-mobile/index/v1/subPages/"):
			_, _ = io.WriteString(w, `{"ret":0,"data":{"subPages":[{"pageId":11,"title":"有声书","categoryId":3}]}}`)
		case strings.HasPrefix(r.URL.Path, "/lite-mobile/index/v1/modules/"):
			_, _ = io.WriteString(w, `{"ret":0,"data":{"modules":{"list":[
				{"moduleType":"pageTab","tabs":[{"tabId":1,"title":"男频"},{"tabId":2,"title":"女频"}]},
				{"moduleType":"contentPool","moduleId":"pool-1","title":"重磅推荐","albums":[{"albumId":12580785,"albumTitle":"三体（全集）","albumUserNickName":"729声工场","albumCoverPath":"//imagev2.xmcdn.com/group1/santi.jpg","albumTrackCount":3,"albumPlayCount":980000,"isFinished":2}]},
				{"moduleType":"feedStream","list":[{"itemType":"ALBUM","albumId":12580786,"title":"流浪地球","nickname":"边江工作室","coverPath":"group2/earth.jpg","tracks":12}]}
			]}}}`)
		case r.URL.Path == "/revision/category/v2/allCategory":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"categories":[{"id":3,"name":"youshengshu","title":"有声书","parentId":0,"isDisplay":true}]}}`)
		case r.URL.Path == "/revision/category/v2/albums":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"total":40,"albums":[{"albumId":12580785,"albumTitle":"三体（全集）","albumUserNickName":"729声工场","albumCoverPath":"//imagev2.xmcdn.com/group1/santi.jpg","albumTrackCount":3}]}}`)
		case r.URL.Path == "/revision/rank/v3/cluster":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"clusters":[{"typeId":1,"title":"热播榜","clusters":[{"clusterId":100,"title":"总榜"}]}]}}`)
		case r.URL.Path == "/revision/rank/v3/element":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"rankList":[{"albumId":12580785,"albumTitle":"三体（全集）","albumUserNickName":"729声工场"}]}}`)
		case r.URL.Path == "/hotWordBillboard/list/2.0":
			_, _ = io.WriteString(w, `{"hotWordList":[{"word":"三体"},{"word":"剑来"}]}`)
		case r.URL.Path == "/revision/search":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"result":{"response":{"numFound":1,"totalPage":1,"docs":[{"albumId":12580785,"title":"<em>三体</em>（全集）","nickname":"729声工场","cover_path":"group1/santi.jpg","tracks":3,"is_finished":true}]}}}}`)
		case r.URL.Path == "/mobile/v1/album/info":
			_, _ = io.WriteString(w, `{"ret":0,"data":{"albumId":12580785,"title":"三体（全集）","nickname":"729声工场","coverLarge":"group1/santi.jpg","intro":"刘慈欣科幻巨著","categoryName":"有声书","tracks":3,"playTimes":980000,"isFinished":2,"isRecordDesc":false}}`)
		case strings.HasPrefix(r.URL.Path, "/fmobile-album/album/rec/detail/"):
			_, _ = io.WriteString(w, `{"ret":0,"data":{"albumInfo":{"albumId":12580785,"title":"三体（全集）","intro":"刘慈欣硬核科幻广播剧全集","score":9.8}}}`)
		case r.URL.Path == "/mobile/v1/album/track/v2":
			_, _ = io.WriteString(w, `{"ret":0,"data":{"pageId":1,"pageSize":200,"totalCount":3,"maxPageId":1,"list":[
				{"trackId":9001,"albumId":12580785,"title":"第一集 科学边界","orderNo":1,"duration":1200},
				{"trackId":9002,"albumId":12580785,"title":"第二集 台球","orderNo":2,"duration":1350},
				{"trackId":9003,"albumId":12580785,"title":"第三集 射手与农场主","orderNo":3,"duration":1410}
			]}}`)
		case r.URL.Path == "/mobile/track/9002":
			_, _ = io.WriteString(w, `{"ret":0,"trackId":9002,"albumId":12580785,"albumTitle":"三体（全集）","title":"第二集 台球","duration":1350,"playPathHq":"`+cdn.URL+`/ok/xm-9002.m4a"}`)
		case strings.HasPrefix(r.URL.Path, "/comment-mobile/v1/track/comment/"):
			if r.URL.Query().Get("trackId") != "9002" {
				t.Errorf("comment trackId = %q, want active playing track 9002", r.URL.Query().Get("trackId"))
			}
			_, _ = io.WriteString(w, `{"ret":0,"data":{"comments":{"pageId":1,"maxPageId":2,"list":[{"id":701,"nickname":"叶文洁","content":"不要回答！","likes":99,"createdAt":1700000000}]}}}`)
		case r.URL.Path == "/web/qrCode/gen":
			_, _ = io.WriteString(w, `{"ret":0,"qrId":"qr-tv-1","img":"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="}`)
		case strings.HasPrefix(r.URL.Path, "/web/qrCode/check/qr-tv-1/"):
			w.Header().Add("Set-Cookie", "1&_token=334455%26tv_tok; Path=/")
			_, _ = io.WriteString(w, `{"ret":0,"msg":"ok"}`)
		case r.URL.Path == "/revision/user/basic":
			_, _ = io.WriteString(w, `{"ret":200,"data":{"uid":334455,"nickName":"客厅听友","isVip":true}}`)
		case strings.HasPrefix(r.URL.Path, "/fsubscribe-web/subscribe/comprehensive/rank/"):
			_, _ = io.WriteString(w, `{"ret":0,"data":{"albumsInfo":[]}}`)
		case r.URL.Path == "/subscribe/album-subscribe/and/ask-anchor-info", r.URL.Path == "/subscribe/album/subscribe/delete":
			_, _ = io.WriteString(w, `{"ret":0}`)
		case r.URL.Path == "/nyx/v1/history/merge/android":
			_, _ = io.WriteString(w, `{"ret":0}`)
		case strings.HasPrefix(r.URL.Path, "/fmobile-playhistory/playhistory/queryByUid/"):
			_, _ = io.WriteString(w, `{"ret":0,"data":{"list":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	bases := map[string]string{
		xm.HostMobile:    upstream.URL,
		xm.HostMobwsa:    upstream.URL,
		xm.HostMpaywsa:   upstream.URL,
		xm.HostPassport:  upstream.URL,
		xm.HostWWW:       upstream.URL,
		xm.HostPC:        upstream.URL,
		xm.HostSearch:    upstream.URL,
		xm.HostM:         upstream.URL,
		xm.HostCollector: upstream.URL,
	}
	swap(t, &newXMService, func(cfg xm.Config) xm.Service {
		cfg.Client = upstream.Client()
		cfg.BaseURLs = bases
		return xm.New(cfg)
	})

	c := startCore(t, Config{})

	var chResp struct {
		Channels []ChannelTab `json:"channels"`
	}
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/channels", nil, &chResp); st != http.StatusOK {
		t.Fatalf("channels status = %d", st)
	}
	if len(chResp.Channels) != 5 || chResp.Channels[0].ID != "home" || chResp.Channels[1].ID != "hc:11" || chResp.Channels[4].ID != "mine" {
		t.Fatalf("channels = %+v", chResp.Channels)
	}

	var homeFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/feed?channel=home", nil, &homeFeed); st != http.StatusOK || len(homeFeed.Shelves) < 2 {
		t.Fatalf("home feed: st=%d shelves=%+v", st, homeFeed.Shelves)
	}
	if homeFeed.Shelves[0].Aspect != Aspect3x4 || homeFeed.Shelves[0].Items[0].ID != "12580785" {
		t.Fatalf("home shelf[0] = %+v", homeFeed.Shelves[0])
	}

	var filterFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/feed?channel=filter&filter=category%3D3%26sort%3D2", nil, &filterFeed); st != http.StatusOK || len(filterFeed.Items) != 1 || !filterFeed.HasMore {
		t.Fatalf("filter feed: st=%d page=%+v", st, filterFeed)
	}

	var rankFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/feed?channel=rank", nil, &rankFeed); st != http.StatusOK || len(rankFeed.Items) != 1 || rankFeed.Items[0].Badge != "1" {
		t.Fatalf("rank feed: st=%d page=%+v", st, rankFeed)
	}

	var det Detail
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/detail?id=12580785", nil, &det); st != http.StatusOK {
		t.Fatalf("detail status = %d", st)
	}
	if len(det.Routes) != 1 || len(det.Routes[0].Episodes) != 3 || !det.CanCollect || det.Collected {
		t.Fatalf("detail = %+v", det)
	}

	var acts PlayActions
	if st := call(t, c, "POST", "/api/v1/play/interact", Interaction{Source: ModeXimalaya, ID: "12580785", Action: "collect", On: true}, &acts); st != http.StatusOK || !acts.Collected {
		t.Fatalf("interact collect: st=%d acts=%+v", st, acts)
	}

	var mineFeed FeedPage
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/feed?channel=mine", nil, &mineFeed); st != http.StatusOK || len(mineFeed.Shelves) == 0 || len(mineFeed.Shelves[0].Items) != 1 {
		t.Fatalf("signed-out mine feed: st=%d shelves=%+v", st, mineFeed.Shelves)
	}

	sess, body := playAndFetch(t, c, PlayRequest{
		Source:       ModeXimalaya,
		ID:           "12580785",
		EpisodeIndex: 1,
	})
	if body != "FAKE-VIDEO:/ok/xm-9002.m4a" {
		t.Fatalf("stream proxy body = %q", body)
	}
	if sess.StreamType != "progressive" || sess.CurrentEpisodeIndex != 1 || sess.DurationSec != 1350 || !sess.Actions.Collected {
		t.Fatalf("play session = %+v", sess)
	}

	var cmts CommentPage
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/comments?id=12580785", nil, &cmts); st != http.StatusOK || len(cmts.Items) != 1 || cmts.Items[0].Text != "不要回答！" || !cmts.HasMore {
		t.Fatalf("comments: st=%d page=%+v", st, cmts)
	}

	var sug map[string][]string
	if st := call(t, c, "GET", "/api/v1/search/suggest?mode=ximalaya", nil, &sug); st != http.StatusOK || len(sug["hot"]) != 2 {
		t.Fatalf("suggest hot: st=%d sug=%+v", st, sug)
	}
	var sp searchPage
	if st := call(t, c, "GET", "/api/v1/search?mode=ximalaya&q=三体", nil, &sp); st != http.StatusOK || len(sp.Sections) != 1 || len(sp.Sections[0].Items) != 1 || sp.Sections[0].Items[0].Title != "三体（全集）" {
		t.Fatalf("search: st=%d sp=%+v", st, sp)
	}

	if st := call(t, c, "POST", "/api/v1/play/progress", ProgressReport{
		Source:       ModeXimalaya,
		ID:           "12580785",
		EpisodeIndex: 1,
		Ref:          9002,
		PositionSec:  420,
		DurationSec:  1350,
		Card:         det.Card,
	}, nil); st != http.StatusOK {
		t.Fatalf("progress status = %d", st)
	}
	var hist struct {
		Items []MediaCard `json:"items"`
	}
	if st := call(t, c, "GET", "/api/v1/hub/history?limit=5", nil, &hist); st != http.StatusOK || len(hist.Items) != 1 || hist.Items[0].Subtitle != "听到第 2 集" || hist.Items[0].Aspect != Aspect3x4 {
		t.Fatalf("hub history = %+v", hist.Items)
	}

	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/detail?id=12580785", nil, &det); st != http.StatusOK || det.ResumeEpisodeIndex != 1 || det.ResumePositionSec != 420 {
		t.Fatalf("detail resume = ep:%d pos:%d", det.ResumeEpisodeIndex, det.ResumePositionSec)
	}

	var qrs QRStart
	if st := call(t, c, "POST", "/api/v1/auth/ximalaya/qr/start", nil, &qrs); st != http.StatusOK || qrs.SessionID != "qr-tv-1" || !strings.HasPrefix(qrs.QRURL, "data:image/png;base64,") {
		t.Fatalf("qr start: st=%d qrs=%+v", st, qrs)
	}
	var qrp QRPoll
	if st := call(t, c, "GET", "/api/v1/auth/ximalaya/qr/poll?sessionId=qr-tv-1", nil, &qrp); st != http.StatusOK || qrp.Status != QRConfirmed || qrp.Account != "客厅听友" {
		t.Fatalf("qr poll: st=%d qrp=%+v", st, qrp)
	}
	if st := call(t, c, "POST", "/api/v1/auth/ximalaya/logout", nil, nil); st != http.StatusOK {
		t.Fatalf("logout status = %d", st)
	}
	var imported AuthState
	if st := call(t, c, "POST", "/api/v1/auth/ximalaya/import", []map[string]string{{"name": "1&_token", "value": "334455%26imp_tok"}}, &imported); st != http.StatusOK || !imported.SignedIn || imported.Account != "客厅听友" {
		t.Fatalf("import auth: st=%d state=%+v", st, imported)
	}

	var soundDet Detail
	if st := call(t, c, "GET", "/api/v1/modes/ximalaya/detail?id=sound:9002", nil, &soundDet); st != http.StatusOK || soundDet.Card.ID != "12580785" || soundDet.ResumeEpisodeIndex != 1 {
		t.Fatalf("sound:9002 detail: st=%d det=%+v", st, soundDet)
	}
}

func TestParseOpenXimalayaLinks(t *testing.T) {
	cases := map[string]openTarget{
		"https://www.ximalaya.com/album/12580785":                {Source: ModeXimalaya, ID: "12580785", URL: "https://www.ximalaya.com/album/12580785"},
		"听书分享 https://m.ximalaya.com/album/12580785?from=pc 快来听": {Source: ModeXimalaya, ID: "12580785", URL: "https://m.ximalaya.com/album/12580785?from=pc"},
		"https://www.ximalaya.com/sound/98765432":                {Source: ModeXimalaya, ID: "sound:98765432", URL: "https://www.ximalaya.com/sound/98765432"},
		"https://m.xmly.com/sound/98765432":                      {Source: ModeXimalaya, ID: "sound:98765432", URL: "https://m.xmly.com/sound/98765432"},
		"https://www.ximalaya.com/album/12580785/sound/98765432": {Source: ModeXimalaya, ID: "12580785:98765432", URL: "https://www.ximalaya.com/album/12580785/sound/98765432"},
		"https://www.ximalaya.com/youshengshu/12580785/98765432": {Source: ModeXimalaya, ID: "12580785:98765432", URL: "https://www.ximalaya.com/youshengshu/12580785/98765432"},
		"https://www.ximalaya.com/youshengshu/12580785/":         {Source: ModeXimalaya, ID: "12580785", URL: "https://www.ximalaya.com/youshengshu/12580785/"},
	}
	for in, want := range cases {
		got, ok := parseOpen(in)
		if !ok || got != want {
			t.Errorf("parseOpen(%q) = %+v %v, want %+v", in, got, ok, want)
		}
	}
}
