// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/beilunyang/openhongguo/adapters/filestore"
	"github.com/beilunyang/openhongguo/adapters/httptransport"
	"github.com/beilunyang/openhongguo/adapters/memstore"
	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

const ohgProfileFile = "fanqie-ohg-device.json"

// OHGCatalog wraps openhongguo's anonymous SDK for novel discovery, categories,
// rankings, and fallback search.
type OHGCatalog struct {
	client *sdk.Client
}

// OHGOptions configures OHGCatalog.
type OHGOptions struct {
	Dir                string
	Transport          sdk.Transport
	APIOrigin          string
	RegisterOrigin     string
	DistributionOrigin string
}

// NewOHGCatalog constructs an OHGCatalog backed by filestore when Dir != "" or
// memstore when Dir == "".
func NewOHGCatalog(opts OHGOptions) (*OHGCatalog, error) {
	transport := opts.Transport
	if transport == nil {
		transport = httptransport.New()
	}
	var store sdk.ProfileStore
	if dir := strings.TrimSpace(opts.Dir); dir != "" {
		store = filestore.New(filepath.Join(dir, ohgProfileFile))
	} else {
		store = memstore.New()
	}
	sc, err := sdk.NewClient(sdk.Options{
		Transport:          transport,
		ProfileStore:       store,
		APIOrigin:          strings.TrimSpace(opts.APIOrigin),
		RegisterOrigin:     strings.TrimSpace(opts.RegisterOrigin),
		DistributionOrigin: strings.TrimSpace(opts.DistributionOrigin),
		RetryAttempts:      2,
	})
	if err != nil {
		return nil, err
	}
	return &OHGCatalog{client: sc}, nil
}

// Discover fetches the openhongguo "小说" channel feed.
func (o *OHGCatalog) Discover(ctx context.Context, cursor string) (*SearchResult, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	page, err := o.client.Discover(ctx, sdk.DiscoverOptions{
		Channel: "小说",
		Cursor:  cursor,
	})
	if err != nil {
		return nil, err
	}
	return mapOHGPage(page), nil
}

// Search queries openhongguo's "小说" search tab.
func (o *OHGCatalog) Search(ctx context.Context, query, cursor string, pageSize int) (*SearchResult, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	page, err := o.client.Search(ctx, query, sdk.SearchOptions{
		Tab:      "小说",
		Cursor:   cursor,
		PageSize: pageSize,
	})
	if err != nil {
		return nil, err
	}
	return mapOHGPage(page), nil
}

// RankGroups returns available ranking channels from openhongguo.
func (o *OHGCatalog) RankGroups(ctx context.Context) ([]RankCategory, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	lists, err := o.client.RankGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RankCategory, 0, len(lists))
	for _, rl := range lists {
		out = append(out, RankCategory{
			ID:   strings.TrimSpace(rl.ID),
			Name: StripHTMLText(rl.Name),
			Type: rl.Type,
			Size: rl.Size,
		})
	}
	return out, nil
}

// RankRows fetches one ranking board page by cellID and offset.
func (o *OHGCatalog) RankRows(ctx context.Context, cellID string, offset int) (*RankBoard, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	r, err := o.client.RankRows(ctx, cellID, offset)
	if err != nil {
		return nil, err
	}
	items := make([]BookSummary, 0, len(r.Items))
	for _, it := range r.Items {
		if strings.TrimSpace(it.SeriesID) == "" && strings.TrimSpace(it.Title) == "" {
			continue
		}
		items = append(items, BookSummary{
			BookID:       strings.TrimSpace(it.SeriesID),
			SourceID:     BuiltinSourceID,
			Title:        StripHTMLText(it.Title),
			Author:       StripHTMLText(it.Actor),
			CoverURL:     strings.TrimSpace(it.CoverURL),
			Score:        strings.TrimSpace(it.Score),
			ChapterCount: it.EpisodeCount,
		})
	}
	return &RankBoard{
		ID:         cellID,
		Name:       StripHTMLText(r.ListName),
		Items:      items,
		HasMore:    r.HasMore,
		NextOffset: r.NextOffset,
		SourceName: SourceOHG,
	}, nil
}

// Categories returns novel category metadata and default rows.
func (o *OHGCatalog) Categories(ctx context.Context, categoryID string) (*CategoryPage, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	cp, err := o.client.Categories(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	return mapOHGCategoryPage(cp), nil
}

// CategoryLanding queries a filtered novel category page.
func (o *OHGCatalog) CategoryLanding(ctx context.Context, categoryID, tab string, filters map[string]string, cursor string) (*CategoryPage, error) {
	if o == nil || o.client == nil {
		return nil, ErrUnavailable
	}
	cp, err := o.client.CategoryLanding(ctx, categoryID, sdk.LandingOptions{
		Tab:     tab,
		Filters: filters,
		Cursor:  cursor,
	})
	if err != nil {
		return nil, err
	}
	return mapOHGCategoryPage(cp), nil
}

func mapOHGPage(page *sdk.Page[model.SeriesSummary]) *SearchResult {
	if page == nil {
		return &SearchResult{SourceName: SourceOHG}
	}
	items := make([]BookSummary, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, mapOHGSummary(it))
	}
	return &SearchResult{
		Items:      items,
		Cursor:     page.Cursor,
		HasMore:    page.HasMore,
		SourceName: SourceOHG,
	}
}

func mapOHGSummary(s model.SeriesSummary) BookSummary {
	return BookSummary{
		BookID:         strings.TrimSpace(s.ID),
		SourceID:       BuiltinSourceID,
		Title:          StripHTMLText(s.Title),
		Author:         StripHTMLText(s.Author),
		Abstract:       StripHTMLText(s.Description),
		Category:       StripHTMLText(s.Category),
		CoverURL:       strings.TrimSpace(s.CoverURL),
		CoverExpiresAt: s.CoverExpiresAt,
		WordCount:      s.Words,
		ChapterCount:   s.EpisodeCount,
	}
}

func mapOHGCategoryPage(cp *model.CategoryPage) *CategoryPage {
	if cp == nil {
		return &CategoryPage{SourceName: SourceOHG}
	}
	tabs := make([]FilterOption, 0, len(cp.Tabs))
	for _, t := range cp.Tabs {
		tabs = append(tabs, FilterOption{Name: t.Name, Value: t.Value})
	}
	groups := make([]FilterGroup, 0, len(cp.Filters))
	for _, fg := range cp.Filters {
		opts := make([]FilterOption, 0, len(fg.Options))
		for _, o := range fg.Options {
			opts = append(opts, FilterOption{Name: o.Name, Value: o.Value})
		}
		groups = append(groups, FilterGroup{Key: fg.Key, Options: opts})
	}
	items := make([]BookSummary, 0, len(cp.Items))
	for _, it := range cp.Items {
		items = append(items, mapOHGSummary(it))
	}
	return &CategoryPage{
		CategoryID:   strings.TrimSpace(cp.CategoryID),
		CategoryName: StripHTMLText(cp.CategoryName),
		Description:  StripHTMLText(cp.Description),
		Tabs:         tabs,
		DefaultTab:   cp.DefaultTab,
		Filters:      groups,
		Items:        items,
		HasMore:      cp.HasMore,
		NextOffset:   cp.NextOffset,
		SourceName:   SourceOHG,
	}
}
