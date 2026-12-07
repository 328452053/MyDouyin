// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebSearchFiltersAudiobooksAndStripsEm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/novel/channel/homepage/search/search/v1/" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("aid") != "13" || r.URL.Query().Get("q") != "斩神" {
			t.Errorf("unexpected query: %s", r.URL.RawQuery)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"has_more": true,
				"offset":   10,
				"ret_data": []map[string]any{
					{
						"book_id":             "6982529841564224526",
						"title":               "我在精神病院学<em>斩神</em>",
						"author":              "三九音域",
						"abstract":            "你是否想过，在霓虹璀璨的都市之下<em>潜藏</em>着危机。",
						"category":            "都市高武",
						"creation_status":     "0",
						"genre":               "0",
						"thumb_url":           "https://img.example/1.jpg",
						"score":               "9.8",
						"add_bookshelf_count": "1200000",
						"page_url":            "https://fanqienovel.com/page/6982529841564224526",
					},
					{
						"book_id": "9999999",
						"title":   "<em>斩神</em>（多人有声剧）",
						"author":  "某主播",
						"genre":   "4",
					},
				},
			},
		})
	}))
	defer srv.Close()

	cfg := DefaultConfig(t.TempDir())
	cfg.SearchBaseURL = srv.URL
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 20

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	res, err := svc.Search(context.Background(), "斩神", 0, 10)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("got %d items, want 1 (audiobook genre==4 filtered)", len(res.Items))
	}
	it := res.Items[0]
	if it.BookID != "6982529841564224526" || it.Title != "我在精神病院学斩神" {
		t.Fatalf("unexpected item: %+v", it)
	}
	if strings.Contains(it.Abstract, "<em>") {
		t.Fatalf("abstract kept raw HTML: %q", it.Abstract)
	}
	if !res.HasMore || res.Offset != 10 {
		t.Fatalf("unexpected pagination: has_more=%v offset=%d", res.HasMore, res.Offset)
	}
}

func TestDirectoryParseAnd24hTTLCache(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"allItemIds":     []string{"101", "102", "103"},
				"volumeNameList": []string{"第一卷"},
				"chapterListWithVolume": [][]map[string]any{
					{
						{"itemId": "101", "title": "第一章 开端", "needPay": 0, "isChapterLock": false, "volume_name": "第一卷", "realChapterOrder": 1, "firstPassTime": "1700000001"},
						{"itemId": "102", "title": "第二章 锁章", "needPay": 0, "isChapterLock": true, "volume_name": "第一卷", "realChapterOrder": 2, "firstPassTime": "1700000002"},
						{"itemId": "103", "title": "第三章 付费", "needPay": 1, "isChapterLock": false, "volume_name": "第一卷", "realChapterOrder": 3, "firstPassTime": "1700000003"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 20
	cfg.Now = func() time.Time { return now }

	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	dir1, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if dir1.Cached || len(dir1.Chapters) != 3 {
		t.Fatalf("unexpected first dir: cached=%v len=%d", dir1.Cached, len(dir1.Chapters))
	}
	if dir1.Chapters[1].LockReason != LockReasonWebSVIP || dir1.Chapters[2].LockReason != LockReasonPaid {
		t.Fatalf("unexpected lock classification: ch2=%+v ch3=%+v", dir1.Chapters[1], dir1.Chapters[2])
	}

	// Within 24h TTL -> served from disk cache.
	now = now.Add(23 * time.Hour)
	dir2, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if !dir2.Cached || hits.Load() != 1 {
		t.Fatalf("expected cache hit within 24h: cached=%v hits=%d", dir2.Cached, hits.Load())
	}

	// Past 24h TTL -> refetches from network.
	now = now.Add(2 * time.Hour)
	dir3, err := svc.Directory(context.Background(), "", "710001", false)
	if err != nil {
		t.Fatal(err)
	}
	if dir3.Cached || hits.Load() != 2 {
		t.Fatalf("expected refetch past 24h TTL: cached=%v hits=%d", dir3.Cached, hits.Load())
	}
}

func TestSSRBookDetailChapterLocksFontRotationAndRanks(t *testing.T) {
	headData := make([]byte, 54)
	binary.BigEndian.PutUint32(headData[0:4], 0x00010000)
	woffBytes := buildTestWOFF(t, 0x00010000, map[string][]byte{
		"head": headData,
		"name": bytes.Repeat([]byte("RotatedFont"), 8),
	}, true)

	var fontHits atomic.Int32
	var gotReaderCookie atomic.Value
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page/710001":
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"page":{"bookId":"710001","bookName":"\uE3E9\uE3EC\uE3EE","author":"作者\uE3E8","abstract":"简介<br>内容","thumbUri":"https://img/c.jpg","category":"玄幻","creationStatus":"1","status":"1","wordNumber":"123456","readCount":"99万","chapterTotal":2,"lastChapterItemId":"202","lastChapterTitle":"第二章","volumeNameList":["第一卷"],"chapterListWithVolume":[[{"itemId":"201","title":"第一章"}]]}};</script></html>`, srvURL, DefaultFontID)
		case "/reader/201":
			gotReaderCookie.Store(r.Header.Get("Cookie"))
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"201","title":"第一章 \uE3E9\uE3EC","bookName":"书名","author":"作者","order":1,"realChapterOrder":1,"nextItemId":"202","isChapterLock":false,"needPay":0,"content":"<p>\uE3E8\uE3E9\uE3EA<script>evil()</script></p><p>正常段落</p>"}}};</script></html>`, srvURL, DefaultFontID)
		case "/reader/202":
			// Locked web preview (SVIP required).
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"202","title":"第二章","order":2,"isChapterLock":true,"needPay":0,"content":"<p>前200字试读...</p><p>扫码下载APP免费读，SVIP网页畅读</p>"}}};</script></html>`)
		case "/reader/203":
			// Paid publication chapter.
			fmt.Fprintf(w, `<html><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"203","title":"第三章","order":3,"isChapterLock":false,"needPay":0,"isPaidPublication":true,"content":"<p>付费试读</p>"}}};</script></html>`)
		case "/reader/204":
			// Rotated font ID (must NOT map with dc027189e0ba4cd!).
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/aabbccdd11223344.woff") format("woff")}</style><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"710001","itemId":"204","title":"第四章","order":4,"content":"<p>\uE3E8\uE3E9</p>"}}};</script></html>`, srvURL)
		case "/awesome-font/c/aabbccdd11223344.woff":
			fontHits.Add(1)
			_, _ = w.Write(woffBytes)
		case "/rank":
			fmt.Fprintf(w, `<html><style>@font-face{src:url("%s/awesome-font/c/%s.woff")}</style><script>window.__INITIAL_STATE__ = {"rank":{"book_list":[{"book_id":"710001","book_name":"\uE3E9\uE3EC","author":"\uE3E8作者"}],"readRankList":[{"book_id":"710002","book_name":"第二本","author":"乙"}],"newRankList":[],"rankCategoryTypeList":[{"id":"1","name":"男频\uE3E9","type":1}]}};</script></html>`, srvURL, DefaultFontID)
		case "/api/rank/recommend/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"has_more":  false,
					"book_list": []map[string]any{{"book_id": "710009", "book_name": "推荐小说", "author": "丙"}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = srv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 50
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if _, err := svc.SetAuthCookieString("sessionid=abc123; ignored=xyz"); err != nil {
		t.Fatal(err)
	}

	detail, err := svc.BookDetail(context.Background(), "", "710001")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Title != "在家然" || detail.Author != "作者D" || detail.FontUnmapped || detail.WordCount != 123456 {
		t.Fatalf("unexpected detail: %+v", detail)
	}

	ch1, err := svc.Chapter(context.Background(), "", "710001", "201", false)
	if err != nil {
		t.Fatal(err)
	}
	if gotReaderCookie.Load() != "sessionid=abc123" {
		t.Fatalf("reader cookie = %v, want sessionid=abc123", gotReaderCookie.Load())
	}
	if ch1.FontUnmapped || ch1.Title != "第一章 在家" || len(ch1.Paragraphs) != 2 || ch1.Paragraphs[0] != "D在主" {
		t.Fatalf("unexpected ch1: %+v", ch1)
	}

	ch2, err := svc.Chapter(context.Background(), "", "710001", "202", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch2.Locked || ch2.LockReason != LockReasonWebSVIP {
		t.Fatalf("expected web_svip_required, got %+v", ch2)
	}
	// Verify locked chapter is not persisted in disk cache.
	if _, ok, _ := svc.cache.GetChapter("", "710001", "202"); ok {
		t.Fatal("locked preview should not be cached on disk")
	}

	ch3, err := svc.Chapter(context.Background(), "", "710001", "203", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch3.Locked || ch3.LockReason != LockReasonPaid {
		t.Fatalf("expected paid lock reason, got %+v", ch3)
	}

	ch4, err := svc.Chapter(context.Background(), "", "710001", "204", false)
	if err != nil {
		t.Fatal(err)
	}
	if !ch4.FontUnmapped || ch4.Paragraphs[0] != "\uE3E8\uE3E9" || !strings.HasSuffix(ch4.RawFontURL, "aabbccdd11223344.woff") {
		t.Fatalf("unexpected rotated font chapter: %+v", ch4)
	}

	ttf1, err := svc.FetchFontTTF(context.Background(), ch4.FontID, ch4.RawFontURL)
	if err != nil || !isRawSFNT(ttf1) {
		t.Fatalf("FetchFontTTF failed: err=%v len=%d", err, len(ttf1))
	}
	ttf2, err := svc.FetchFontTTF(context.Background(), ch4.FontID, ch4.RawFontURL)
	if err != nil || !bytes.Equal(ttf1, ttf2) || fontHits.Load() != 1 {
		t.Fatalf("expected cached TTF on second fetch: hits=%d err=%v", fontHits.Load(), err)
	}

	ranks, err := svc.Ranks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ranks.FontUnmapped || len(ranks.Boards) != 2 || ranks.Boards[0].Items[0].Title != "在家" || ranks.Boards[0].Items[0].Author != "D作者" {
		t.Fatalf("unexpected ranks: %+v", ranks)
	}

	// Discover falls back cleanly to web RecommendList when OHG is disabled.
	disc, err := svc.Discover(context.Background(), "")
	if err != nil || len(disc.Items) != 1 || disc.Items[0].Title != "推荐小说" {
		t.Fatalf("unexpected discover fallback: res=%+v err=%v", disc, err)
	}
}

func TestLimiterAndRetry429(t *testing.T) {
	// Token bucket burst=2, qps=20 => 3rd wait should take ~50ms.
	lim := NewHostLimiter(20, 2)
	ctx := context.Background()
	start := time.Now()
	for i := 0; i < 3; i++ {
		if err := lim.Wait(ctx, "example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 35*time.Millisecond {
		t.Fatalf("expected rate-limit sleep >= 35ms, got %v", elapsed)
	}

	// Context cancel interrupts wait immediately.
	slow := NewHostLimiter(0.1, 1)
	_ = slow.Wait(ctx, "slow.example")
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := slow.Wait(cctx, "slow.example"); err == nil {
		t.Fatal("expected deadline exceeded on cancelled Wait")
	}

	// parseRetryAfter honors seconds and caps at 10s.
	now := time.Now()
	if d := parseRetryAfter("3", now, maxRetryAfter); d != 3*time.Second {
		t.Fatalf("Retry-After 3s = %v", d)
	}
	if d := parseRetryAfter("999", now, maxRetryAfter); d != maxRetryAfter {
		t.Fatalf("Retry-After 999s not capped: %v", d)
	}

	// 429 then 503 then 200 succeeds within 2 retries.
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch attempts.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()

	resp, body, err := doWithRetryOpts(
		context.Background(),
		srv.Client(),
		nil,
		func() (*http.Request, error) {
			return http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
		},
		1024,
		retryOptions{maxRetries: 2, baseDelay: 5 * time.Millisecond, maxRetry: 50 * time.Millisecond},
	)
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok" || attempts.Load() != 3 {
		t.Fatalf("retry test failed: err=%v status=%v body=%q attempts=%d", err, resp, string(body), attempts.Load())
	}
}
