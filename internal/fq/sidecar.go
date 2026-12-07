// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"douyin/internal/netproxy"
)

const (
	defaultSidecarChapterPath = "/api/chapter?book_id={book_id}&item_id={item_id}"
	defaultSidecarHealthPath  = "/health"
	defaultSidecarTimeoutSec  = 10
	maxSidecarTimeoutSec      = 60
	maxHTTPRedirects          = 5
)

var (
	cgnatPrefix      = netip.MustParsePrefix("100.64.0.0/10")
	awsIPv6Metadata  = netip.MustParseAddr("fd00:ec2::254")
	cloudIPv4MetaAlt = netip.MustParseAddr("100.100.100.200")
)

func isAlwaysBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	return addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr == awsIPv6Metadata ||
		addr == cloudIPv4MetaAlt
}

func isSidecarIPAllowed(addr netip.Addr, allowRemote bool) bool {
	if isAlwaysBlockedIP(addr) {
		return false
	}
	addr = addr.Unmap()
	if !allowRemote {
		return addr.IsLoopback()
	}
	return true
}

func isSourceIPAllowed(addr netip.Addr, allowLocal bool) bool {
	if isAlwaysBlockedIP(addr) {
		return false
	}
	addr = addr.Unmap()
	if !allowLocal {
		if addr.IsLoopback() || addr.IsPrivate() || cgnatPrefix.Contains(addr) {
			return false
		}
	}
	return true
}

func newGuardedDialContext(allowIP func(netip.Addr) bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if !allowIP(ip) {
				return nil, fmt.Errorf("%w: %s", ErrSSRFBlocked, ip.String())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("%w: no addresses for %s", ErrInvalidURL, host)
		}
		for _, ip := range ips {
			if !allowIP(ip) {
				return nil, fmt.Errorf("%w: %s resolved to %s", ErrSSRFBlocked, host, ip.String())
			}
		}
		var lastErr error
		for _, ip := range ips {
			conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
}

func validateSidecarURL(raw string, allowRemote bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("%w: malformed sidecar URL", ErrInvalidURL)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: sidecar scheme must be http or https", ErrInvalidURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo not allowed in sidecar URL", ErrInvalidURL)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: empty sidecar host", ErrInvalidURL)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isSidecarIPAllowed(ip, allowRemote) {
			return nil, fmt.Errorf("%w: sidecar host %s requires AllowRemote or is blocked", ErrSSRFBlocked, host)
		}
		return u, nil
	}
	if !allowRemote && !strings.EqualFold(host, "localhost") {
		return nil, fmt.Errorf("%w: non-loopback sidecar host %q requires AllowRemote", ErrSSRFBlocked, host)
	}
	return u, nil
}

// ValidateSidecarConfig checks SidecarConfig URL, loopback/SSRF policy, and token safety.
// An empty BaseURL is valid and represents a disabled sidecar.
func ValidateSidecarConfig(cfg SidecarConfig) error {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		return nil
	}
	if _, err := validateSidecarURL(base, cfg.AllowRemote); err != nil {
		return err
	}
	if cfg.Token != "" && !isPrintableASCIIHeader(cfg.Token) {
		return fmt.Errorf("%w: sidecar token contains invalid characters", ErrInvalidURL)
	}
	if cfg.ChapterPath != "" && !isPrintableASCIIHeader(cfg.ChapterPath) {
		return fmt.Errorf("%w: sidecar chapter_path contains invalid characters", ErrInvalidURL)
	}
	if cfg.HealthPath != "" && !isPrintableASCIIHeader(cfg.HealthPath) {
		return fmt.Errorf("%w: sidecar health_path contains invalid characters", ErrInvalidURL)
	}
	return nil
}

// SidecarClient talks to an optional external HTTP chapter resolver.
type SidecarClient struct {
	cfg        SidecarConfig
	baseURL    string
	httpClient *http.Client
	now        func() time.Time
}

// NewSidecarClient validates cfg and returns a SidecarClient.
func NewSidecarClient(cfg SidecarConfig, now func() time.Time) (*SidecarClient, error) {
	if now == nil {
		now = time.Now
	}
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.Token = strings.TrimSpace(cfg.Token)
	cfg.ChapterPath = strings.TrimSpace(cfg.ChapterPath)
	cfg.HealthPath = strings.TrimSpace(cfg.HealthPath)
	if err := ValidateSidecarConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" {
		return &SidecarClient{cfg: cfg, now: now}, nil
	}
	timeoutSec := cfg.TimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultSidecarTimeoutSec
	}
	if timeoutSec > maxSidecarTimeoutSec {
		timeoutSec = maxSidecarTimeoutSec
	}
	tr := netproxy.NewTransport(nil)
	tr.DialContext = newGuardedDialContext(func(ip netip.Addr) bool {
		return isSidecarIPAllowed(ip, cfg.AllowRemote)
	})
	hc := &http.Client{
		Transport: tr,
		Timeout:   time.Duration(timeoutSec) * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxHTTPRedirects {
				return fmt.Errorf("fq: too many redirects")
			}
			_, err := validateSidecarURL(req.URL.String(), cfg.AllowRemote)
			return err
		},
	}
	return &SidecarClient{
		cfg:        cfg,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		httpClient: hc,
		now:        now,
	}, nil
}

// Config returns a copy of the active SidecarConfig.
func (s *SidecarClient) Config() SidecarConfig {
	if s == nil {
		return SidecarConfig{}
	}
	return s.cfg
}

// Enabled reports whether the sidecar has a configured BaseURL.
func (s *SidecarClient) Enabled() bool {
	return s != nil && s.baseURL != "" && s.httpClient != nil
}

// CloseIdleConnections releases idle pooled sockets held by the sidecar transport.
func (s *SidecarClient) CloseIdleConnections() {
	if s != nil && s.httpClient != nil {
		s.httpClient.CloseIdleConnections()
	}
}

// Health probes the configured sidecar health endpoint.
func (s *SidecarClient) Health(ctx context.Context) SidecarStatus {
	if !s.Enabled() {
		return SidecarStatus{Enabled: false}
	}
	hp := s.cfg.HealthPath
	if hp == "" {
		hp = defaultSidecarHealthPath
	}
	target := joinBaseAndPath(s.baseURL, hp)
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return SidecarStatus{Enabled: true, BaseURL: s.baseURL, Error: err.Error()}
	}
	if s.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	}
	resp, err := s.httpClient.Do(req)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return SidecarStatus{Enabled: true, BaseURL: s.baseURL, LatencyMs: elapsed, Error: err.Error()}
	}
	_, _ = readBodyBounded(resp.Body, 64<<10)
	_ = resp.Body.Close()
	st := SidecarStatus{
		Enabled:    true,
		Healthy:    resp.StatusCode == http.StatusOK,
		BaseURL:    s.baseURL,
		StatusCode: resp.StatusCode,
		LatencyMs:  elapsed,
	}
	if !st.Healthy {
		st.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return st
}

// FetchChapter queries the sidecar for a chapter and sanitizes the returned content.
func (s *SidecarClient) FetchChapter(ctx context.Context, bookID, itemID string) (*ChapterContent, error) {
	if !s.Enabled() {
		return nil, ErrSidecarDisabled
	}
	tpl := s.cfg.ChapterPath
	if tpl == "" {
		tpl = defaultSidecarChapterPath
	}
	expanded := expandTemplateURL(tpl, map[string]string{
		"book_id": bookID,
		"item_id": itemID,
	})
	target := joinBaseAndPath(s.baseURL, expanded)
	if _, err := validateSidecarURL(target, s.cfg.AllowRemote); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if s.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	body, readErr := readBodyBounded(resp.Body, maxChapterBytes)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fq: sidecar HTTP %d", resp.StatusCode)
	}
	return decodeSidecarChapter(bookID, itemID, body, s.now())
}

type sidecarPayload struct {
	Title      string     `json:"title"`
	BookName   string     `json:"book_name"`
	Author     string     `json:"author"`
	Content    string     `json:"content"`
	Paragraphs []string   `json:"paragraphs"`
	Locked     flexBool   `json:"locked"`
	LockReason string     `json:"lock_reason"`
	PrevID     flexString `json:"prev_id"`
	PrevItemID flexString `json:"prev_item_id"`
	PreItemID  flexString `json:"pre_item_id"`
	NextID     flexString `json:"next_id"`
	NextItemID flexString `json:"next_item_id"`
	Order      flexInt    `json:"order"`
}

func decodeSidecarChapter(bookID, itemID string, body []byte, now time.Time) (*ChapterContent, error) {
	var env struct {
		Code    *flexInt        `json:"code"`
		Message string          `json:"message"`
		Msg     string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("fq: parse sidecar json: %w", err)
	}
	if env.Code != nil && env.Code.Int() != 0 {
		return nil, fmt.Errorf("fq: sidecar error code %d: %s", env.Code.Int(), firstNonEmpty(env.Message, env.Msg))
	}

	rawPayload := body
	if trimmed := bytes.TrimSpace(env.Data); len(trimmed) > 0 && trimmed[0] == '{' {
		rawPayload = trimmed
	}
	var p sidecarPayload
	if err := json.Unmarshal(rawPayload, &p); err != nil {
		return nil, fmt.Errorf("fq: parse sidecar chapter payload: %w", err)
	}

	var paras []string
	if len(p.Paragraphs) > 0 {
		paras = make([]string, 0, len(p.Paragraphs))
		for _, raw := range p.Paragraphs {
			paras = append(paras, SanitizeChapterHTML(raw)...)
		}
	} else if p.Content != "" {
		paras = SanitizeChapterHTML(p.Content)
	}
	if len(paras) == 0 && !p.Locked.Bool() {
		return nil, fmt.Errorf("fq: sidecar returned empty chapter")
	}

	return &ChapterContent{
		BookID:     bookID,
		ItemID:     itemID,
		SourceID:   BuiltinSourceID,
		Title:      StripHTMLText(p.Title),
		BookName:   StripHTMLText(p.BookName),
		Author:     StripHTMLText(p.Author),
		Order:      p.Order.Int(),
		PrevItemID: firstNonEmpty(p.PrevID.String(), p.PrevItemID.String(), p.PreItemID.String()),
		NextItemID: firstNonEmpty(p.NextID.String(), p.NextItemID.String()),
		Paragraphs: paras,
		Locked:     p.Locked.Bool(),
		LockReason: strings.TrimSpace(p.LockReason),
		SourceName: SourceSidecar,
		FetchedAt:  now.UTC(),
	}, nil
}

func joinBaseAndPath(base, rel string) string {
	rel = strings.TrimSpace(rel)
	if strings.HasPrefix(rel, "http://") || strings.HasPrefix(rel, "https://") {
		return rel
	}
	if !strings.HasPrefix(rel, "/") {
		rel = "/" + rel
	}
	return strings.TrimRight(base, "/") + rel
}

func expandTemplateURL(tpl string, vars map[string]string) string {
	pathPart, queryPart, hasQuery := strings.Cut(tpl, "?")
	for k, v := range vars {
		placeholder := "{" + k + "}"
		pathPart = strings.ReplaceAll(pathPart, placeholder, url.PathEscape(v))
		if hasQuery {
			queryPart = strings.ReplaceAll(queryPart, placeholder, url.QueryEscape(v))
		}
	}
	if hasQuery {
		return pathPart + "?" + queryPart
	}
	return pathPart
}
