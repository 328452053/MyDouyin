// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreAtomicBookmarksAndExportImportMerge(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	now := base

	st, err := NewStore(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddToShelf(ShelfItem{BookID: "b1", Title: "书一", Author: "甲"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, shelfFileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("shelf file mode = %o, want 0600", perm)
	}

	now = base.Add(time.Minute)
	if _, err := st.SetProgress(ShelfItem{BookID: "b1", LastItemID: "c5", LastTitle: "第五章", LastOrder: 5, ParagraphIndex: 12}); err != nil {
		t.Fatal(err)
	}
	bm, err := st.AddBookmark(Bookmark{BookID: "b1", ItemID: "c5", ParagraphIndex: 12, Snippet: "关键伏笔", Note: "记住"})
	if err != nil || bm.ID == "" {
		t.Fatalf("AddBookmark failed: bm=%+v err=%v", bm, err)
	}

	exported, err := st.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}

	// Build a second store with one older and one newer entry for merge verification.
	dir2 := t.TempDir()
	st2, err := NewStore(dir2, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	now = base.Add(10 * time.Minute)
	if _, err := st2.AddToShelf(ShelfItem{BookID: "b1", Title: "书一（更新）", LastItemID: "c9", LastOrder: 9}); err != nil {
		t.Fatal(err)
	}
	// Importing older b1 from exported should NOT overwrite newer b1 in st2,
	// while new bookmark bm SHOULD be imported.
	nItems, nBms, err := st2.ImportJSON(exported)
	if err != nil {
		t.Fatal(err)
	}
	if nItems != 0 || nBms != 1 {
		t.Fatalf("import counts = (%d, %d), want (0, 1)", nItems, nBms)
	}
	gotB1, _ := st2.GetShelfItem("", "b1")
	if gotB1.LastItemID != "c9" {
		t.Fatalf("older import overwrote newer progress: %+v", gotB1)
	}

	// Remove from shelf preserves recent reading history.
	if err := st.RemoveFromShelf("", "b1"); err != nil {
		t.Fatal(err)
	}
	if len(st.ListShelf()) != 0 {
		t.Fatalf("expected empty shelf after removal")
	}
	if rec := st.ListRecent(10); len(rec) != 1 || rec[0].BookID != "b1" {
		t.Fatalf("expected b1 preserved in ListRecent, got %+v", rec)
	}

	if err := st.DeleteBookmark(bm.ID); err != nil {
		t.Fatal(err)
	}
	if len(st.ListBookmarks("", "b1")) != 0 {
		t.Fatal("expected bookmark deleted")
	}

	// Reload from disk.
	reloaded, err := NewStore(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.ListRecent(10)) != 1 {
		t.Fatal("reloaded store lost recent history")
	}

	// Invalid schema version rejected.
	if _, _, err := st.ImportJSON([]byte(`{"version":99,"items":[]}`)); err == nil {
		t.Fatal("expected unsupported version error")
	}
}

func TestDiskCacheLRUEvictionPathTraversalAndInBookSearch(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// Measure one encoded chapter size so we set a tight 2.5x limit.
	sample := &ChapterContent{
		BookID:     "7001",
		ItemID:     "1",
		Title:      "第一章",
		Order:      1,
		Paragraphs: []string{strings.Repeat("风起云涌", 50) + " 特殊关键词 " + strings.Repeat("云淡风轻", 20)},
	}
	raw, _ := json.Marshal(sample)
	limit := int64(len(raw)*2 + len(raw)/2)

	c, err := NewDiskCache(dir, limit, DefaultDirectoryTTL, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}

	// Path traversal rejected strictly on built-in IDs.
	for _, bad := range []string{"", "../secret", "a/b", `a\b`, "bad\x00id", "123.json"} {
		if err := c.PutChapter("", bad, "1", sample); !errors.Is(err, ErrInvalidID) {
			t.Fatalf("bookID %q: got err=%v, want ErrInvalidID", bad, err)
		}
		if err := c.PutChapter("", "7001", bad, sample); !errors.Is(err, ErrInvalidID) {
			t.Fatalf("itemID %q: got err=%v, want ErrInvalidID", bad, err)
		}
	}

	// Custom source non-alphanumeric ID hashes safely to sha256 without error (unless containing '..').
	if err := c.PutChapter("my_src", "novel:abc?id=1", "ch:1", sample); err != nil {
		t.Fatalf("custom source sha256 key failed: %v", err)
	}
	if err := c.Clear(); err != nil {
		t.Fatal(err)
	}

	// Write c1 (t=0), c2 (t=1), touch c1 (t=2), write c3 (t=3) -> c2 must be evicted, c1 & c3 kept.
	c1 := *sample
	c2 := *sample
	c2.ItemID, c2.Order, c2.Title = "2", 2, "第二章"
	c3 := *sample
	c3.ItemID, c3.Order, c3.Title = "3", 3, "第三章"
	c3.Paragraphs = []string{strings.Repeat("云海翻腾", 50) + " 第三章特殊关键词 " + strings.Repeat("山高水长", 20)}

	if err := c.PutChapter("", "7001", "1", &c1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if err := c.PutChapter("", "7001", "2", &c2); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, ok, err := c.GetChapter("", "7001", "1"); err != nil || !ok {
		t.Fatalf("expected c1 hit: ok=%v err=%v", ok, err)
	}
	now = now.Add(time.Second)
	if err := c.PutChapter("", "7001", "3", &c3); err != nil {
		t.Fatal(err)
	}

	if _, ok, _ := c.GetChapter("", "7001", "2"); ok {
		t.Fatal("expected c2 (LRU) to be evicted")
	}
	if _, ok, _ := c.GetChapter("", "7001", "1"); !ok {
		t.Fatal("expected touched c1 to survive LRU eviction")
	}
	if _, ok, _ := c.GetChapter("", "7001", "3"); !ok {
		t.Fatal("expected newest c3 to survive")
	}
	st := c.Stats()
	if !st.Enabled || st.Files != 2 || st.Bytes > limit {
		t.Fatalf("unexpected cache stats: %+v (limit=%d)", st, limit)
	}

	// In-book search across cached chapters via Service.
	svc := &Service{cache: c}
	hits, err := svc.SearchCachedBook("", "7001", "特殊关键词", 10)
	if err != nil || len(hits) != 2 || hits[0].ItemID != "1" || hits[1].ItemID != "3" {
		t.Fatalf("SearchCachedBook = %+v, err=%v", hits, err)
	}

	// CacheLimitMB == 0 disables disk cache.
	disabledCfg := DefaultConfig(t.TempDir())
	disabledCfg.CacheLimitMB = 0
	disabledCfg.DisableOHG = true
	dsvc, err := NewService(disabledCfg)
	if err != nil {
		t.Fatal(err)
	}
	defer dsvc.Close()
	if dsvc.CacheStats().Enabled {
		t.Fatal("expected CacheLimitMB=0 to disable disk cache")
	}
}

func TestAuthCookieValidationSecretStoreAndVerify(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/reader/user/info" {
			http.NotFound(w, r)
			return
		}
		if mode == "expired" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.Contains(r.Header.Get("Cookie"), "sessionid=tok123") {
			t.Errorf("missing cookie header: %q", r.Header.Get("Cookie"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"user_id":    "u888",
				"nickname":   "书虫一号",
				"avatar_url": "https://img/u.png",
				"is_vip":     true,
			},
		})
	}))
	defer srv.Close()

	secrets := NewMemorySecretStore()
	am, err := NewAuthManager(secrets, srv.Client(), nil, srv.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Reject CRLF / control chars / non-ASCII / zero allowlisted cookies.
	for _, bad := range []string{
		"sessionid=abc\r\nX-Injected: 1",
		"sessionid=abc\nfoo=bar",
		"sessionid=中文",
		"unknown_cookie=123",
		"",
	} {
		if _, err := am.SetCookieString(bad); !errors.Is(err, ErrInvalidCookie) {
			t.Fatalf("cookie %q: got err=%v, want ErrInvalidCookie", bad, err)
		}
	}

	status, err := am.SetCookieString("Cookie: sid_tt=s1; evil=dropme; sessionid=tok123")
	if err != nil {
		t.Fatal(err)
	}
	if !status.Authenticated || status.CookieCount != 2 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if hdr := am.CookieHeader(); hdr != "sessionid=tok123; sid_tt=s1" {
		t.Fatalf("unexpected header: %q", hdr)
	}
	// Verify Status JSON never leaks raw secret values.
	statusJSON, _ := json.Marshal(status)
	if strings.Contains(string(statusJSON), "tok123") || strings.Contains(string(statusJSON), "s1") {
		t.Fatalf("AuthStatus leaked cookie value: %s", string(statusJSON))
	}

	verified, err := am.VerifyWebSession(context.Background())
	if err != nil || verified.Nickname != "书虫一号" || !verified.IsVIP || verified.UserID != "u888" {
		t.Fatalf("VerifyWebSession failed: status=%+v err=%v", verified, err)
	}

	// Reload from same SecretStore.
	reloaded, err := NewAuthManager(secrets, srv.Client(), nil, srv.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status().Nickname != "书虫一号" {
		t.Fatalf("reloaded auth status lost user info: %+v", reloaded.Status())
	}

	// 401 marks session expired and stops sending cookies.
	mode = "expired"
	expStatus, err := reloaded.VerifyWebSession(context.Background())
	if !errors.Is(err, ErrSessionExpired) || !expStatus.Expired || expStatus.Authenticated {
		t.Fatalf("expected expired status: status=%+v err=%v", expStatus, err)
	}
	if reloaded.CookieHeader() != "" {
		t.Fatal("expired session must not emit CookieHeader")
	}

	if err := reloaded.Clear(); err != nil {
		t.Fatal(err)
	}
	if reloaded.Status().CookieCount != 0 {
		t.Fatal("Clear did not remove cookies")
	}
}

func TestSidecarLoopbackGuardShapesAndWebFallback(t *testing.T) {
	// Guard tests.
	for _, cfg := range []SidecarConfig{
		{BaseURL: "http://example.com:8080"},
		{BaseURL: "http://192.168.1.50:8080"},
		{BaseURL: "http://169.254.169.254/latest"},
		{BaseURL: "http://169.254.169.254/latest", AllowRemote: true},
		{BaseURL: "http://[fe80::1]:8080", AllowRemote: true},
		{BaseURL: "http://[fd00:ec2::254]/", AllowRemote: true},
		{BaseURL: "http://0.0.0.0:8080", AllowRemote: true},
	} {
		if err := ValidateSidecarConfig(cfg); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("cfg %+v: got err=%v, want ErrSSRFBlocked", cfg, err)
		}
	}
	for _, cfg := range []SidecarConfig{
		{BaseURL: "http://127.0.0.1:8080"},
		{BaseURL: "http://[::1]:8080"},
		{BaseURL: "http://localhost:8080"},
		{BaseURL: "https://sidecar.example.com", AllowRemote: true},
	} {
		if err := ValidateSidecarConfig(cfg); err != nil {
			t.Fatalf("expected valid sidecar cfg %+v, got %v", cfg, err)
		}
	}

	var scMode string
	sidecarSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Errorf("Fanqie web cookies leaked to sidecar: %q", r.Header.Get("Cookie"))
		}
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		switch scMode {
		case "unwrapped":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":   "第一章（Sidecar）",
				"content": "<p>完整正文<script>bad()</script></p><p>第二段</p>",
				"next_id": "102",
			})
		case "wrapped":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"title":      "第二章（Wrapped）",
					"paragraphs": []string{"<b>段落一</b>", "段落二"},
					"prev_id":    "101",
				},
			})
		default:
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer sidecarSrv.Close()

	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><script>window.__INITIAL_STATE__ = {"reader":{"chapterData":{"bookId":"b1","itemId":"103","title":"第三章（Web回退）","content":"<p>Web SSR 回退内容</p>"}}};</script></html>`)
	}))
	defer webSrv.Close()

	cfg := DefaultConfig(t.TempDir())
	cfg.WebBaseURL = webSrv.URL
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 50
	cfg.Sidecar = SidecarConfig{BaseURL: sidecarSrv.URL, Token: "secret-tok"}
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	_, _ = svc.SetAuthCookieString("sessionid=must-not-leak")

	health := svc.TestSidecar(context.Background())
	if !health.Enabled || !health.Healthy || health.StatusCode != 200 {
		t.Fatalf("unexpected sidecar health: %+v", health)
	}

	scMode = "unwrapped"
	ch1, err := svc.Chapter(context.Background(), "", "b1", "101", false)
	if err != nil || ch1.SourceName != SourceSidecar || len(ch1.Paragraphs) != 2 || ch1.Paragraphs[0] != "完整正文" || ch1.NextItemID != "102" {
		t.Fatalf("unexpected unwrapped sidecar chapter: ch=%+v err=%v", ch1, err)
	}

	scMode = "wrapped"
	ch2, err := svc.Chapter(context.Background(), "", "b1", "102", false)
	if err != nil || ch2.SourceName != SourceSidecar || len(ch2.Paragraphs) != 2 || ch2.Paragraphs[0] != "段落一" || ch2.PrevItemID != "101" {
		t.Fatalf("unexpected wrapped sidecar chapter: ch=%+v err=%v", ch2, err)
	}

	// Sidecar failure falls back transparently to Web SSR.
	scMode = "fail"
	ch3, err := svc.Chapter(context.Background(), "", "b1", "103", false)
	if err != nil || ch3.SourceName != SourceWeb || len(ch3.Paragraphs) != 1 || ch3.Paragraphs[0] != "Web SSR 回退内容" {
		t.Fatalf("expected Web SSR fallback: ch=%+v err=%v", ch3, err)
	}
}

func TestCustomBookSourcesJSONRegexAndSSRFBlock(t *testing.T) {
	// SSRF blocks private, loopback, and link-local hosts when AllowLocal == false.
	for _, raw := range []string{
		"http://127.0.0.1:9000",
		"http://[::1]:9000",
		"http://localhost:9000",
		"http://10.0.0.5",
		"http://172.16.0.5",
		"http://192.168.1.5",
		"http://169.254.169.254",
		"http://100.64.0.1",
	} {
		err := ValidateBookSource(BookSource{
			ID:      "evil",
			Name:    "Evil",
			BaseURL: raw,
			Enabled: true,
		})
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("URL %q: got err=%v, want ErrSSRFBlocked", raw, err)
		}
	}

	// Link-local metadata stays blocked even with AllowLocal == true.
	if err := ValidateBookSource(BookSource{
		ID:         "meta",
		Name:       "Meta",
		BaseURL:    "http://169.254.169.254",
		AllowLocal: true,
	}); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected metadata IP blocked even when AllowLocal=true, got %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Errorf("Fanqie cookies leaked to custom source")
		}
		switch r.URL.Path {
		case "/api/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"has_more": true,
					"items": []map[string]any{
						{"id": "sb1", "title": "<em>自定义</em>JSON书", "author": "作者A", "cover": "/img/1.png"},
					},
				},
			})
		case "/api/dir/sb1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"chapters": []map[string]any{{"cid": "sc1", "name": "序章"}},
			})
		case "/api/ch/sb1/sc1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":   "序章",
				"content": "<p>JSON正文<script>x()</script></p><p>第二行</p>",
			})
		case "/html/search":
			fmt.Fprint(w, `<div class="book"><a data-id="hb1">正则书名</a><span class="author">作者B</span></div>`)
		case "/html/book/hb1":
			fmt.Fprint(w, `<h1>正则书名</h1><div class="desc">简介文本</div><li data-cid="hc1">第一回</li>`)
		case "/html/ch/hc1":
			fmt.Fprint(w, `<h2>第一回</h2><article><p>正则正文一</p><div class="ads">广告</div><p>正则正文二</p></article>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := DefaultConfig(dir)
	cfg.DisableOHG = true
	cfg.QPS = 100
	cfg.Burst = 50
	svc, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	_, _ = svc.SetAuthCookieString("sessionid=fanqie-only")

	jsonSrc := BookSource{
		ID:         "json_demo",
		Name:       "JSON Demo",
		BaseURL:    srv.URL,
		Enabled:    true,
		AllowLocal: true,
		SearchURL:  "/api/search?q={query}&p={page}",
		SearchMode: RuleModeJSON,
		Search: SearchRule{
			List:     "data.items",
			BookID:   "id",
			Title:    "title",
			Author:   "author",
			CoverURL: "cover",
			HasMore:  "data.has_more",
		},
		Directory: &DirectoryRule{
			URL:    "/api/dir/{book_id}",
			Mode:   RuleModeJSON,
			List:   "chapters",
			ItemID: "cid",
			Title:  "name",
		},
		Chapter: &ChapterRule{
			URL:     "/api/ch/{book_id}/{item_id}",
			Mode:    RuleModeJSON,
			Title:   "title",
			Content: "content",
		},
	}
	regexSrc := BookSource{
		ID:         "regex_demo",
		Name:       "Regex Demo",
		BaseURL:    srv.URL,
		Enabled:    true,
		AllowLocal: true,
		SearchURL:  "/html/search?q={query}",
		SearchMode: RuleModeRegex,
		Search: SearchRule{
			List:   `(?s)<div class="book">(.*?)</div>`,
			BookID: `data-id="([^"]+)"`,
			Title:  `data-id="[^"]+">([^<]+)</a>`,
			Author: `<span class="author">([^<]+)</span>`,
		},
		Detail: &DetailRule{
			URL:      "/html/book/{book_id}",
			Mode:     RuleModeRegex,
			Title:    `<h1>([^<]+)</h1>`,
			Abstract: `<div class="desc">([^<]+)</div>`,
		},
		Directory: &DirectoryRule{
			URL:    "/html/book/{book_id}",
			Mode:   RuleModeRegex,
			List:   `<li data-cid="[^"]+">[^<]+</li>`,
			ItemID: `data-cid="([^"]+)"`,
			Title:  `>([^<]+)</li>`,
		},
		Chapter: &ChapterRule{
			URL:     "/html/ch/{item_id}",
			Mode:    RuleModeRegex,
			Title:   `<h2>([^<]+)</h2>`,
			Content: `(?s)<article>(.*?)</article>`,
		},
	}

	if err := svc.SaveSource(jsonSrc); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveSource(regexSrc); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, sourcesFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("sources file perm = %v err=%v, want 0600", info, err)
	}

	// JSON source flow.
	jsRes, err := svc.SearchSource(context.Background(), "json_demo", "测试", 1)
	if err != nil || len(jsRes.Items) != 1 || jsRes.Items[0].Title != "自定义JSON书" || jsRes.Items[0].CoverURL != srv.URL+"/img/1.png" || !jsRes.HasMore {
		t.Fatalf("unexpected json search: res=%+v err=%v", jsRes, err)
	}
	jsDir, err := svc.Directory(context.Background(), "json_demo", "sb1", false)
	if err != nil || len(jsDir.Chapters) != 1 || jsDir.Chapters[0].ItemID != "sc1" {
		t.Fatalf("unexpected json dir: dir=%+v err=%v", jsDir, err)
	}
	jsCh, err := svc.Chapter(context.Background(), "json_demo", "sb1", "sc1", false)
	if err != nil || len(jsCh.Paragraphs) != 2 || jsCh.Paragraphs[0] != "JSON正文" {
		t.Fatalf("unexpected json chapter: ch=%+v err=%v", jsCh, err)
	}

	// Regex source flow.
	rxRes, err := svc.SearchSource(context.Background(), "regex_demo", "测试", 1)
	if err != nil || len(rxRes.Items) != 1 || rxRes.Items[0].BookID != "hb1" || rxRes.Items[0].Author != "作者B" {
		t.Fatalf("unexpected regex search: res=%+v err=%v", rxRes, err)
	}
	rxDet, err := svc.BookDetail(context.Background(), "regex_demo", "hb1")
	if err != nil || rxDet.Title != "正则书名" || rxDet.Abstract != "简介文本" {
		t.Fatalf("unexpected regex detail: det=%+v err=%v", rxDet, err)
	}
	rxDir, err := svc.Directory(context.Background(), "regex_demo", "hb1", false)
	if err != nil || len(rxDir.Chapters) != 1 || rxDir.Chapters[0].ItemID != "hc1" {
		t.Fatalf("unexpected regex dir: dir=%+v err=%v", rxDir, err)
	}
	rxCh, err := svc.Chapter(context.Background(), "regex_demo", "hb1", "hc1", false)
	if err != nil || len(rxCh.Paragraphs) != 2 || rxCh.Paragraphs[0] != "正则正文一" || rxCh.Paragraphs[1] != "正则正文二" {
		t.Fatalf("unexpected regex chapter: ch=%+v err=%v", rxCh, err)
	}

	// Verify dial-time guard rejects loopback directly even if called directly.
	sc := NewSourceClient(nil, "", nil)
	_, err = sc.publicClient.Get(srv.URL + "/api/search")
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("expected dial-time ErrSSRFBlocked on publicClient -> loopback, got %v", err)
	}
}
