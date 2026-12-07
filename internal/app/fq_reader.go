// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// fqReaderState holds active chapter-reader state inside fqApp.
type fqReaderState struct {
	sourceID string
	bookID   string
	itemID   string
	order    int
	chapter  *fq.ChapterContent
	loading  bool
	err      string
	gen      int
	list     ui.ListState
}

// fqOpenChapter opens itemID of (sourceID, bookID) in the chapter reader.
func (a *app) fqOpenChapter(sourceID, bookID, itemID string, order int) {
	f := a.ensureFQ()
	if f == nil || itemID == "" {
		return
	}
	srcID := fqNormSource(sourceID)
	if top := f.top(); top == nil || top.kind != fqPageReader {
		f.push(&fqPage{kind: fqPageReader, title: "阅读"})
	}
	rd := &f.reader
	rd.gen++
	gen := rd.gen
	rd.sourceID = srcID
	rd.bookID = bookID
	rd.itemID = itemID
	rd.order = order
	rd.chapter = nil
	rd.err = ""
	rd.list = ui.ListState{}
	if f.svc == nil {
		rd.loading = false
		rd.err = fqFirstNonEmpty(f.err, "番茄小说服务未就绪")
		return
	}
	rd.loading = true
	svc := f.svc
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), fqRequestTimeout)
		defer cancel()
		ch, err := svc.Chapter(ctx, srcID, bookID, itemID, false)
		a.post(func() {
			if a.fq != f || f.reader.gen != gen {
				return
			}
			f.reader.loading = false
			if err != nil {
				f.reader.err = err.Error()
				return
			}
			f.reader.chapter = ch
			effOrder := order
			if effOrder <= 0 {
				effOrder = fqChapterOrder(ch.Order, ch.RealOrder, 0)
			}
			f.reader.order = effOrder
			if a.fqRecordHistoryEnabled() && bookID != "" {
				a.fqRecordReadProgress(srcID, bookID, itemID, ch.Title, effOrder, 0, 0)
			}
			if f.svc != nil {
				f.cacheStats = f.svc.CacheStats()
			}
		})
	}()
}

// fqReaderView renders the active chapter inside a full-canvas pane.
func (a *app) fqReaderView(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	rd := &f.reader
	winW, _ := a.roomSize(c)
	pageW := min(float32(a.fqPageWidthValue()), max(360, winW-64))
	sidePad := max(20, (winW-pageW)/2)
	fontSize := float32(a.fqFontSizeValue())
	lineH := a.fqLineHeightFloat()

	prevID, prevOrder, nextID, nextOrder := f.fqNeighborChapters(rd.sourceID, rd.bookID, rd.itemID, rd.chapter)

	ui.Column(c.Key("fq-reader-root")).Fill().Background(pal.bg).Children(func() {
		ui.Row(c.Key("fq-reader-bar")).Height(topBarHeight).Padding(0, 20, 0, brandBarLeft()).Gap(8).
			AlignItems(ui.Center).DragWindow().Children(func() {
			if iconButton(c.Key("fq-reader-back"), iconBack, 18, pal.muted, "返回").Clicked() {
				a.fqPop()
			}
			if rd.chapter != nil && rd.chapter.Title != "" {
				rawText(c, rd.chapter.Title).FontSize(14.5).FontWeight(600).TextColor(pal.strong).
					SingleLine().Grow(1).Shrink(1).MinWidth(0)
			} else {
				ui.Text(c, tl("阅读")).FontSize(14.5).FontWeight(600).TextColor(pal.strong).Grow(1)
			}
			if rd.chapter != nil && rd.chapter.BookName != "" {
				rawText(c, rd.chapter.BookName).FontSize(12).TextColor(pal.muted).SingleLine().MaxWidth(220)
			}
		})
		ui.Box(c).Height(1).Background(pal.hairline)

		if rd.loading {
			ui.Column(c.Key("fq-reader-loading")).Fill().Center().Gap(8).Children(func() {
				ui.Text(c, tl("正在加载章节…")).FontSize(13.5).TextColor(pal.muted)
			})
			return
		}
		if rd.err != "" {
			ui.Column(c.Key("fq-reader-err")).Fill().Center().Gap(10).Padding(24).Children(func() {
				a.fqErrorBanner(c, "reader", rd.err, func() {
					a.fqOpenChapter(rd.sourceID, rd.bookID, rd.itemID, rd.order)
				})
			})
			return
		}
		ch := rd.chapter
		if ch == nil {
			ui.Column(c.Key("fq-reader-empty")).Fill().Center().Children(func() {
				ui.Text(c, tl("暂无章节内容")).FontSize(13.5).TextColor(pal.muted)
			})
			return
		}

		nParas := len(ch.Paragraphs)
		total := nParas + 2
		rd.list.KeepOffset = true
		rd.list.Key = func(i int) any {
			switch {
			case i == 0:
				return "hdr:" + ch.ItemID
			case i == total-1:
				return "foot:" + ch.ItemID
			default:
				return fmt.Sprintf("p:%s:%d", ch.ItemID, i-1)
			}
		}
		ui.List(c.Key("fq-reader-list:"+ch.ItemID), &rd.list, total, func(i int) {
			switch {
			case i == 0:
				ui.Column(c).Padding(28, sidePad, 18, sidePad).Gap(10).Children(func() {
					if ch.Title != "" {
						rawText(c, ch.Title).FontSize(fontSize + 6).FontWeight(700).TextColor(pal.strong).LineHeight(1.35)
					}
					if ch.Locked {
						ui.Row(c).Padding(10, 14).Gap(8).Radius(10).AlignItems(ui.Center).
							Background(pal.accent.Alpha(0.10)).Border(1, pal.accent.Alpha(0.28)).Children(func() {
							ui.Icon(c, fqIconLock).Size(14, 14).TextColor(pal.accent)
							ui.Text(c, tl("当前为试读或受限章节，完整正文需登录网页账号或配置外部解析服务")).
								FontSize(12.5).TextColor(pal.text).Grow(1).Shrink(1).MinWidth(0)
						})
					}
				})
			case i == total-1:
				ui.Row(c).Padding(24, sidePad, 48, sidePad).Gap(12).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					if ui.Button(c.Key("fq-prev-ch"), tl("上一章")).Disabled(prevID == "").Clicked() {
						a.fqOpenChapter(rd.sourceID, rd.bookID, prevID, prevOrder)
					}
					if ui.Button(c.Key("fq-toc-back"), tl("返回目录")).Clicked() {
						a.fqPop()
					}
					if ui.Button(c.Key("fq-next-ch"), tl("下一章")).Disabled(nextID == "").Clicked() {
						a.fqOpenChapter(rd.sourceID, rd.bookID, nextID, nextOrder)
					}
				})
			default:
				p := strings.TrimSpace(ch.Paragraphs[i-1])
				if p == "" {
					ui.Box(c).Height(fontSize * 0.5)
					return
				}
				ui.Box(c).Padding(0, sidePad, fontSize*0.65, sidePad).Children(func() {
					rawText(c, p).FontSize(fontSize).LineHeight(lineH).TextColor(pal.text)
				})
			}
		}).Grow(1)
	})
}

func (a *app) fqReaderEscape() bool { return false }

func (a *app) fqReaderCheckpoint() {}

func (a *app) fqReaderHasOverlay() bool { return false }

func (f *fqApp) fqReaderInputFocused(c *ui.Context) bool { return false }
