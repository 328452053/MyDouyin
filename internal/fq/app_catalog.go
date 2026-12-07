// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package fq

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// app_catalog.go builds the table of contents from /reading/bookapi/directory/
// all_items/v. The app endpoint carries no web-reader lock flags — chapters
// that fanqienovel.com walls behind the app QR are plain entries here. Paid
// books are marked from book_info instead.

type appDirectoryRaw struct {
	ItemDataList []appDirectoryItem `json:"item_data_list"`
	BookInfo     *appDirectoryBook  `json:"book_info"`
}

type appDirectoryItem struct {
	ItemID            flexString `json:"item_id"`
	Title             string     `json:"title"`
	VolumeName        string     `json:"volume_name"`
	ChapterWordNumber flexInt    `json:"chapter_word_number"`
	ChapterType       flexString `json:"chapter_type"`
	ContentMD5        string     `json:"content_md5"`
	Version           string     `json:"version"`
	IsReview          bool       `json:"is_review"`
	FirstPassTime     flexInt    `json:"first_pass_time"`
}

type appDirectoryBook struct {
	BookID         flexString `json:"book_id"`
	BookName       string     `json:"book_name"`
	VipBook        flexInt    `json:"vip_book"`
	NeedPay        flexInt    `json:"need_pay"`
	SaleType       flexString `json:"sale_type"`
	CreationStatus flexInt    `json:"creation_status"`
	SerialCount    flexInt    `json:"serial_count"`
	CategoryV2     string     `json:"category_v2"`
	ThumbURL       string     `json:"thumb_url"`
	Author         string     `json:"author"`
	Abstract       string     `json:"abstract"`
	Genre          string     `json:"genre"`
	WordNumber     flexInt    `json:"word_number"`
	BookType       flexInt    `json:"book_type"`
	IsStory        flexInt    `json:"is_story"`
	Tags           string     `json:"tags"`
}

// Directory reads the table of contents through the anonymous app channel.
func (c *appClient) Directory(ctx context.Context, bookID string) (*Directory, error) {
	data, err := c.get(ctx, "/reading/bookapi/directory/all_items/v", [][2]string{
		{"book_id", bookID},
		{"need_book_info", "1"},
		{"tab_type", "0"},
	})
	if err != nil {
		return nil, err
	}
	var raw appDirectoryRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("fq: parse directory/all_items: %w", err)
	}
	if len(raw.ItemDataList) == 0 {
		return nil, ErrNotFound
	}

	// 整书层面的付费标记：vip_book 或 need_pay，出版类按 sale_type 粗判。
	bookPaid := false
	bookPaidStory := false
	if b := raw.BookInfo; b != nil {
		bookPaid = b.VipBook.Int() != 0 || b.NeedPay.Int() != 0
		bookPaidStory = b.IsStory.Int() != 0 && bookPaid
		if strings.EqualFold(b.SaleType.String(), "paid_publication") && b.BookType.Int() != 0 {
			bookPaid = true
		}
	}

	volumes := make([]Volume, 0, 4)
	chapters := make([]ChapterMeta, 0, len(raw.ItemDataList))
	volumeNames := []string{}
	allIDs := make([]string, 0, len(raw.ItemDataList))
	var vol *Volume
	seq := 0
	for _, item := range raw.ItemDataList {
		itemID := strings.TrimSpace(item.ItemID.String())
		if itemID == "" {
			continue
		}
		seq++
		volName := strings.TrimSpace(item.VolumeName)
		if vol == nil || vol.Name != volName {
			volumes = append(volumes, Volume{Name: volName})
			vol = &volumes[len(volumes)-1]
			if len(volumeNames) == 0 || volumeNames[len(volumeNames)-1] != volName {
				volumeNames = append(volumeNames, volName)
			}
		}
		locked, reason := false, ""
		if bookPaid {
			locked, reason = true, LockReasonPaid
		}
		cm := ChapterMeta{
			ItemID:          itemID,
			BookID:          bookID,
			SourceID:        BuiltinSourceID,
			Title:           strings.TrimSpace(item.Title),
			VolumeName:      vol.Name,
			Order:           seq,
			RealOrder:       seq,
			NeedPay:         0,
			Locked:          locked,
			LockReason:      reason,
			PaidPublication: bookPaid,
			PaidStory:       bookPaidStory,
			FirstPassTime:   strconv.Itoa(item.FirstPassTime.Int()),
		}
		vol.Chapters = append(vol.Chapters, cm)
		chapters = append(chapters, cm)
		allIDs = append(allIDs, itemID)
	}
	if len(chapters) == 0 {
		return nil, ErrNotFound
	}
	return &Directory{
		BookID:      bookID,
		SourceID:    BuiltinSourceID,
		AllItemIDs:  allIDs,
		VolumeNames: volumeNames,
		Volumes:     volumes,
		Chapters:    chapters,
		FetchedAt:   c.now().UTC(),
		SourceName:  SourceApp,
	}, nil
}
