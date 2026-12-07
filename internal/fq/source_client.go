// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"douyin/internal/netproxy"
)

// SourceClient executes declarative BookSource rules with strict SSRF protection,
// per-host QPS limiting, bounded 4 MiB responses, and mandatory HTML sanitization.
type SourceClient struct {
	limiter      *HostLimiter
	userAgent    string
	now          func() time.Time
	publicClient *http.Client
	localClient  *http.Client
}

// NewSourceClient creates a SourceClient with separate HTTP transports for public
// sources (private/loopback/link-local blocked at DNS+dial time) and explicitly
// local-allowed sources (link-local/metadata still blocked).
func NewSourceClient(limiter *HostLimiter, userAgent string, now func() time.Time) *SourceClient {
	if userAgent == "" {
		userAgent = defaultUserAgent
	}
	if now == nil {
		now = time.Now
	}
	return &SourceClient{
		limiter:      limiter,
		userAgent:    userAgent,
		now:          now,
		publicClient: buildGuardedSourceHTTPClient(false),
		localClient:  buildGuardedSourceHTTPClient(true),
	}
}

func buildGuardedSourceHTTPClient(allowLocal bool) *http.Client {
	tr := netproxy.NewTransport(nil)
	tr.DialContext = newGuardedDialContext(func(ip netip.Addr) bool {
		return isSourceIPAllowed(ip, allowLocal)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirects {
				return fmt.Errorf("fq: too many redirects")
			}
			_, err := validateSourceURL(req.URL.String(), allowLocal)
			return err
		},
	}
}

// CloseIdleConnections releases pooled sockets for both source transports.
func (sc *SourceClient) CloseIdleConnections() {
	if sc == nil {
		return
	}
	if sc.publicClient != nil {
		sc.publicClient.CloseIdleConnections()
	}
	if sc.localClient != nil {
		sc.localClient.CloseIdleConnections()
	}
}

func (sc *SourceClient) fetch(ctx context.Context, src BookSource, rawURL string) ([]byte, error) {
	resolved, err := resolveSourceURL(src.BaseURL, rawURL)
	if err != nil {
		return nil, err
	}
	if _, err := validateSourceURL(resolved, src.AllowLocal); err != nil {
		return nil, err
	}
	client := sc.publicClient
	if src.AllowLocal {
		client = sc.localClient
	}
	resp, body, err := DoWithRetry(ctx, client, sc.limiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, resolved, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", sc.userAgent)
		for k, v := range src.Headers {
			if !strings.EqualFold(k, "host") {
				req.Header.Set(k, v)
			}
		}
		return req, nil
	}, maxSourceBytes)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fq: source %s HTTP %d", src.ID, resp.StatusCode)
	}
	return body, nil
}

func resolveSourceURL(baseURL, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ErrInvalidURL
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Host == "" {
		return "", ErrInvalidURL
	}
	ref, err := url.Parse(target)
	if err != nil {
		return "", ErrInvalidURL
	}
	return base.ResolveReference(ref).String(), nil
}

func decodeJSONWithNumbers(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, err
	}
	return root, nil
}

// Search executes src's declarative search rule.
func (sc *SourceClient) Search(ctx context.Context, src BookSource, query string, page int) (*SearchResult, error) {
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if strings.TrimSpace(src.SearchURL) == "" {
		return nil, fmt.Errorf("%w: source %s has no search_url", ErrInvalidSource, src.ID)
	}
	if page <= 0 {
		page = 1
	}
	target := expandTemplateURL(src.SearchURL, map[string]string{
		"query": query,
		"page":  strconv.Itoa(page),
	})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	var items []BookSummary
	hasMore := false
	switch strings.ToLower(src.SearchMode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s search json: %w", src.ID, err)
		}
		if src.Search.HasMore != "" {
			hasMore = jsonValueBool(evalJSONPath(root, src.Search.HasMore))
		}
		listVal := evalJSONPath(root, src.Search.List)
		rows, ok := listVal.([]any)
		if !ok {
			return &SearchResult{SourceName: src.ID}, nil
		}
		items = make([]BookSummary, 0, len(rows))
		for _, row := range rows {
			id := strings.TrimSpace(evalJSONString(row, src.Search.BookID))
			title := StripHTMLText(evalJSONString(row, src.Search.Title))
			if id == "" || title == "" {
				continue
			}
			items = append(items, BookSummary{
				BookID:   id,
				SourceID: src.ID,
				Title:    title,
				Author:   StripHTMLText(evalJSONString(row, src.Search.Author)),
				Abstract: StripHTMLText(evalJSONString(row, src.Search.Abstract)),
				Category: StripHTMLText(evalJSONString(row, src.Search.Category)),
				CoverURL: maybeResolveURL(src.BaseURL, evalJSONString(row, src.Search.CoverURL)),
				PageURL:  maybeResolveURL(src.BaseURL, evalJSONString(row, src.Search.PageURL)),
				Score:    strings.TrimSpace(evalJSONString(row, src.Search.Score)),
			})
		}

	case RuleModeRegex:
		text := string(body)
		blocks := []string{text}
		if src.Search.List != "" {
			blocks = evalRegexAll(text, src.Search.List)
		}
		if src.Search.HasMore != "" {
			hasMore = evalRegexFirst(text, src.Search.HasMore) != ""
		}
		items = make([]BookSummary, 0, len(blocks))
		for _, blk := range blocks {
			id := strings.TrimSpace(evalRegexFirst(blk, src.Search.BookID))
			title := StripHTMLText(evalRegexFirst(blk, src.Search.Title))
			if id == "" || title == "" {
				continue
			}
			items = append(items, BookSummary{
				BookID:   id,
				SourceID: src.ID,
				Title:    title,
				Author:   StripHTMLText(evalRegexFirst(blk, src.Search.Author)),
				Abstract: StripHTMLText(evalRegexFirst(blk, src.Search.Abstract)),
				Category: StripHTMLText(evalRegexFirst(blk, src.Search.Category)),
				CoverURL: maybeResolveURL(src.BaseURL, evalRegexFirst(blk, src.Search.CoverURL)),
				PageURL:  maybeResolveURL(src.BaseURL, evalRegexFirst(blk, src.Search.PageURL)),
				Score:    strings.TrimSpace(evalRegexFirst(blk, src.Search.Score)),
			})
		}
	default:
		return nil, fmt.Errorf("%w: unsupported search_mode %q", ErrInvalidSource, src.SearchMode)
	}

	return &SearchResult{
		Items:      items,
		Offset:     page,
		Cursor:     strconv.Itoa(page + 1),
		HasMore:    hasMore,
		SourceName: src.ID,
	}, nil
}

// BookDetail executes src's declarative detail rule.
func (sc *SourceClient) BookDetail(ctx context.Context, src BookSource, bookID string) (*BookDetail, error) {
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Detail == nil {
		return nil, fmt.Errorf("%w: source %s has no detail rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Detail.URL, map[string]string{"book_id": bookID})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}
	d := &BookDetail{
		BookSummary: BookSummary{
			BookID:   bookID,
			SourceID: src.ID,
			PageURL:  maybeResolveURL(src.BaseURL, target),
		},
		SourceName: src.ID,
	}
	switch strings.ToLower(src.Detail.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s detail json: %w", src.ID, err)
		}
		d.Title = StripHTMLText(evalJSONString(root, src.Detail.Title))
		d.Author = StripHTMLText(evalJSONString(root, src.Detail.Author))
		d.Abstract = StripHTMLText(evalJSONString(root, src.Detail.Abstract))
		d.Category = StripHTMLText(evalJSONString(root, src.Detail.Category))
		d.CoverURL = maybeResolveURL(src.BaseURL, evalJSONString(root, src.Detail.CoverURL))
		d.Status = StripHTMLText(evalJSONString(root, src.Detail.Status))
		d.LastChapterTitle = StripHTMLText(evalJSONString(root, src.Detail.LastChapterTitle))
		if wc, err := strconv.ParseInt(strings.TrimSpace(evalJSONString(root, src.Detail.WordCount)), 10, 64); err == nil {
			d.WordCount = wc
		}
	case RuleModeRegex:
		text := string(body)
		d.Title = StripHTMLText(evalRegexFirst(text, src.Detail.Title))
		d.Author = StripHTMLText(evalRegexFirst(text, src.Detail.Author))
		d.Abstract = StripHTMLText(evalRegexFirst(text, src.Detail.Abstract))
		d.Category = StripHTMLText(evalRegexFirst(text, src.Detail.Category))
		d.CoverURL = maybeResolveURL(src.BaseURL, evalRegexFirst(text, src.Detail.CoverURL))
		d.Status = StripHTMLText(evalRegexFirst(text, src.Detail.Status))
		d.LastChapterTitle = StripHTMLText(evalRegexFirst(text, src.Detail.LastChapterTitle))
		if wc, err := strconv.ParseInt(strings.TrimSpace(evalRegexFirst(text, src.Detail.WordCount)), 10, 64); err == nil {
			d.WordCount = wc
		}
	default:
		return nil, fmt.Errorf("%w: unsupported detail.mode %q", ErrInvalidSource, src.Detail.Mode)
	}
	return d, nil
}

// Directory executes src's declarative directory rule.
func (sc *SourceClient) Directory(ctx context.Context, src BookSource, bookID string) (*Directory, error) {
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Directory == nil {
		return nil, fmt.Errorf("%w: source %s has no directory rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Directory.URL, map[string]string{"book_id": bookID})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	var chapters []ChapterMeta
	var allIDs []string
	switch strings.ToLower(src.Directory.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s directory json: %w", src.ID, err)
		}
		rows, ok := evalJSONPath(root, src.Directory.List).([]any)
		if !ok {
			rows = nil
		}
		chapters = make([]ChapterMeta, 0, len(rows))
		allIDs = make([]string, 0, len(rows))
		for i, row := range rows {
			id := strings.TrimSpace(evalJSONString(row, src.Directory.ItemID))
			title := StripHTMLText(evalJSONString(row, src.Directory.Title))
			if id == "" || title == "" {
				continue
			}
			chapters = append(chapters, ChapterMeta{
				ItemID:     id,
				BookID:     bookID,
				SourceID:   src.ID,
				Title:      title,
				VolumeName: StripHTMLText(evalJSONString(row, src.Directory.VolumeName)),
				Order:      i + 1,
				RealOrder:  i + 1,
				URL:        maybeResolveURL(src.BaseURL, evalJSONString(row, src.Directory.ChapterURL)),
			})
			allIDs = append(allIDs, id)
		}
	case RuleModeRegex:
		text := string(body)
		blocks := evalRegexAll(text, src.Directory.List)
		chapters = make([]ChapterMeta, 0, len(blocks))
		allIDs = make([]string, 0, len(blocks))
		for i, blk := range blocks {
			id := strings.TrimSpace(evalRegexFirst(blk, src.Directory.ItemID))
			title := StripHTMLText(evalRegexFirst(blk, src.Directory.Title))
			if id == "" || title == "" {
				continue
			}
			chapters = append(chapters, ChapterMeta{
				ItemID:     id,
				BookID:     bookID,
				SourceID:   src.ID,
				Title:      title,
				VolumeName: StripHTMLText(evalRegexFirst(blk, src.Directory.VolumeName)),
				Order:      i + 1,
				RealOrder:  i + 1,
				URL:        maybeResolveURL(src.BaseURL, evalRegexFirst(blk, src.Directory.ChapterURL)),
			})
			allIDs = append(allIDs, id)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported directory.mode %q", ErrInvalidSource, src.Directory.Mode)
	}

	return &Directory{
		BookID:     bookID,
		SourceID:   src.ID,
		AllItemIDs: allIDs,
		Chapters:   chapters,
		FetchedAt:  sc.now().UTC(),
		SourceName: src.ID,
	}, nil
}

// Chapter executes src's declarative chapter rule and sanitizes extracted text.
func (sc *SourceClient) Chapter(ctx context.Context, src BookSource, bookID, itemID string) (*ChapterContent, error) {
	if err := ValidateBookSource(src); err != nil {
		return nil, err
	}
	if !src.Enabled {
		return nil, fmt.Errorf("%w: source %s disabled", ErrInvalidSource, src.ID)
	}
	if src.Chapter == nil {
		return nil, fmt.Errorf("%w: source %s has no chapter rule", ErrInvalidSource, src.ID)
	}
	target := expandTemplateURL(src.Chapter.URL, map[string]string{
		"book_id": bookID,
		"item_id": itemID,
	})
	body, err := sc.fetch(ctx, src, target)
	if err != nil {
		return nil, err
	}

	ch := &ChapterContent{
		BookID:     bookID,
		ItemID:     itemID,
		SourceID:   src.ID,
		SourceName: src.ID,
		FetchedAt:  sc.now().UTC(),
	}
	switch strings.ToLower(src.Chapter.Mode) {
	case RuleModeJSON:
		root, err := decodeJSONWithNumbers(body)
		if err != nil {
			return nil, fmt.Errorf("fq: source %s chapter json: %w", src.ID, err)
		}
		ch.Title = StripHTMLText(evalJSONString(root, src.Chapter.Title))
		ch.PrevItemID = strings.TrimSpace(evalJSONString(root, src.Chapter.PrevItemID))
		ch.NextItemID = strings.TrimSpace(evalJSONString(root, src.Chapter.NextItemID))
		if src.Chapter.Locked != "" {
			ch.Locked = jsonValueBool(evalJSONPath(root, src.Chapter.Locked))
		}
		if src.Chapter.Paragraphs != "" {
			if arr, ok := evalJSONPath(root, src.Chapter.Paragraphs).([]any); ok {
				for _, el := range arr {
					ch.Paragraphs = append(ch.Paragraphs, SanitizeChapterHTML(jsonValueString(el))...)
				}
			}
		}
		if len(ch.Paragraphs) == 0 && src.Chapter.Content != "" {
			ch.Paragraphs = SanitizeChapterHTML(evalJSONString(root, src.Chapter.Content))
		}
	case RuleModeRegex:
		text := string(body)
		ch.Title = StripHTMLText(evalRegexFirst(text, src.Chapter.Title))
		ch.PrevItemID = strings.TrimSpace(evalRegexFirst(text, src.Chapter.PrevItemID))
		ch.NextItemID = strings.TrimSpace(evalRegexFirst(text, src.Chapter.NextItemID))
		if src.Chapter.Locked != "" {
			ch.Locked = evalRegexFirst(text, src.Chapter.Locked) != ""
		}
		if src.Chapter.Paragraphs != "" {
			for _, p := range evalRegexAll(text, src.Chapter.Paragraphs) {
				ch.Paragraphs = append(ch.Paragraphs, SanitizeChapterHTML(p)...)
			}
		}
		if len(ch.Paragraphs) == 0 && src.Chapter.Content != "" {
			ch.Paragraphs = SanitizeChapterHTML(evalRegexFirst(text, src.Chapter.Content))
		}
	default:
		return nil, fmt.Errorf("%w: unsupported chapter.mode %q", ErrInvalidSource, src.Chapter.Mode)
	}
	return ch, nil
}

func maybeResolveURL(base, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := resolveSourceURL(base, raw); err == nil {
		return u
	}
	return raw
}
