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

// Wave 3 extension seams for modeFanqie (#293).
// Each section below belongs to a dedicated Wave 3 file (fq_reader.go,
// fq_auth.go, fq_hg_link.go) so those features can be developed and landed
// independently without modifying fq_state.go, fq_ui.go, or mode.go.

// --- Reader seams (owned by Wave 3 fq_reader.go) ---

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
// Minimal fallback implementation until Wave 3 replaces it in fq_reader.go.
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
// Minimal readable fallback until Wave 3 replaces it in fq_reader.go.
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
		// Minimal top bar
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

		// Rows: header + paragraphs + footer nav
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

// fqReaderEscape closes any in-reader overlay (TOC drawer, settings, search,
// bookmarks) and reports whether Escape was consumed.
func (a *app) fqReaderEscape() bool { return false }

// fqReaderCheckpoint flushes the current paragraph/scroll offset before suspend
// or exit.
func (a *app) fqReaderCheckpoint() {}

// fqReaderHasOverlay reports whether the reader currently shows an internal overlay.
func (a *app) fqReaderHasOverlay() bool { return false }

func (f *fqApp) fqReaderInputFocused(c *ui.Context) bool { return false }

// --- Auth, Sidecar & Sources seams (owned by Wave 3 fq_auth.go) ---

// fqAuthUIState holds modal/form state for web session login, sidecar, and
// custom book source management inside fqApp.
type fqAuthUIState struct{}

func (a *app) fqDialogs(c *ui.Context) {}

func (a *app) fqModalOpen() bool { return false }

func (a *app) fqCloseDialogs() {}

func (a *app) fqTopRight(c *ui.Context) {
	f := a.fq
	if f == nil {
		return
	}
	srcBtn := ui.ButtonBase(c.Key("fq-sources")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false).Label(tl("书源"))
	srcBtn.Background(onOff(srcBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, pal.pillBorder).Children(func() {
		ui.Icon(c, iconLayers).Size(14, 14).TextColor(pal.text)
		ui.Text(c, tl("书源")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
	})
	if srcBtn.Clicked() {
		a.fqOpenSourcesDialog()
	}

	acctLabel := "账号"
	if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
		acctLabel = f.authStatus.Nickname
	}
	acctBtn := ui.ButtonBase(c.Key("fq-auth")).Height(32).PaddingX(12).Gap(6).Radius(16).
		AlignItems(ui.Center).FocusRing(false)
	if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
		acctBtn.Label(rawStr(acctLabel))
	} else {
		acctBtn.Label(tl("账号"))
	}
	acctBtn.Background(onOff(acctBtn.Hovered(), pal.pillHoverBg, pal.pillBg)).
		Border(1, onOff(f.authStatus.Authenticated, pal.accent.Alpha(0.5), pal.pillBorder)).Children(func() {
		ui.Icon(c, iconUser).Size(14, 14).TextColor(onOff(f.authStatus.Authenticated, pal.accent, pal.text))
		if f.authStatus.Authenticated && f.authStatus.Nickname != "" {
			rawText(c, acctLabel).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine().MaxWidth(96)
		} else {
			ui.Text(c, tl("账号")).FontSize(12.5).FontWeight(500).TextColor(pal.text).SingleLine()
		}
	})
	if acctBtn.Clicked() {
		a.fqOpenAuthDialog()
	}
}

func (a *app) fqNewSecretStore() fq.SecretStore {
	return fq.NewMemorySecretStore()
}

func (a *app) fqSettingsExtra(c *ui.Context, group func(string, func()), row func(string, string, func())) {
}

func (a *app) fqExportShelfAction() {
	a.toast = "书架导出将在账号与扩展更新中提供"
}

func (a *app) fqImportShelfAction() {
	a.toast = "书架导入将在账号与扩展更新中提供"
}

func (a *app) fqOpenAuthDialog() {
	a.openSettings(settingsChannels)
	a.toast = "网页账号登录将在账号与扩展更新中提供"
}

func (a *app) fqOpenSourcesDialog() {
	a.openSettings(settingsChannels)
	a.toast = "自定义书源管理将在账号与扩展更新中提供"
}

func (f *fqApp) fqAuthInputFocused(c *ui.Context) bool { return false }

// --- Hub & Hongguo adaptation seams (owned by Wave 3 fq_hg_link.go) ---

// fqHGLinkState holds Hongguo short-drama adaptation lookup state inside fqApp.
type fqHGLinkState struct{}

func (a *app) fqRecordHubProgress(entry fq.ShelfItem) {}

func (a *app) fqRecordHubSearch(query string) {}

func (a *app) fqDetailAdaptationActions(c *ui.Context, d fq.BookDetail) {}

func (a *app) fqSweepImages() {
	if a.fq != nil && a.fq.img != nil {
		a.fq.img.sweep()
	}
}
