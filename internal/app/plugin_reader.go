package app

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
	"douyin/internal/plugin"
)

// plugin_reader.go opens the books of reader plugins (manifest capability
// "reader", such as MyWXRead) in MyFanqie's reader: the plugin is plugged in
// as an fq external source ("plugin-<id>"), so paging, fonts, themes,
// auto-reading, bookmarks, in-book search and local progress are the ones
// MyFanqie readers already have. The reader draws full-canvas on the plugin's
// page, and progress also goes up to the plugin (the service's own record).

// pluginReaderOf answers the plugin instance as a chapter reader when the
// plugin both declares the reader capability and implements the contract.
func pluginReaderOf(p *pluginApp) plugin.ChapterReader {
	if p == nil || p.inst == nil || !p.hasCap(plugin.CapReader) {
		return nil
	}
	cr, _ := p.inst.(plugin.ChapterReader)
	return cr
}

func pluginBookSourceID(id string) string {
	return fq.ExternalSourcePrefix + id
}

// pluginOfSource is the loaded reader plugin behind an fq source, if any.
func (a *app) pluginOfSource(sourceID string) *pluginApp {
	if !fq.IsExternalSource(sourceID) || a.plugins == nil {
		return nil
	}
	return a.plugins[strings.TrimPrefix(sourceID, fq.ExternalSourcePrefix)]
}

// pluginBookSource serves a reader plugin's books to fq.Service.
type pluginBookSource struct {
	inst plugin.Instance
	cr   plugin.ChapterReader

	mu   sync.Mutex
	last plugin.ChapterContent // the chapter just resolved on open, served once to the reader
}

func (s *pluginBookSource) BookDetail(ctx context.Context, bookID string) (*fq.BookDetail, error) {
	d, err := s.inst.Detail(ctx, bookID)
	if err != nil {
		return nil, err
	}
	author := ""
	if len(d.Card.Actors) > 0 {
		author = d.Card.Actors[0]
	}
	return &fq.BookDetail{BookSummary: fq.BookSummary{
		BookID: bookID, SourceID: pluginBookSourceID(s.inst.ID()),
		Title: d.Card.Title, Author: author, Abstract: d.Description, CoverURL: d.Card.PosterURL,
	}}, nil
}

func (s *pluginBookSource) Directory(ctx context.Context, bookID string) (*fq.Directory, error) {
	eps, err := s.inst.AllEpisodes(ctx, bookID)
	if err != nil {
		return nil, err
	}
	src := pluginBookSourceID(s.inst.ID())
	dir := &fq.Directory{BookID: bookID, SourceID: src}
	for i, ep := range eps {
		id := pluginFirstNonEmpty(ep.ID, ep.Token)
		if id == "" {
			continue
		}
		dir.AllItemIDs = append(dir.AllItemIDs, id)
		dir.Chapters = append(dir.Chapters, fq.ChapterMeta{
			ItemID: id, BookID: bookID, SourceID: src, Title: pluginEpisodeLabel(ep, i), Order: i + 1,
		})
	}
	return dir, nil
}

func (s *pluginBookSource) Chapter(ctx context.Context, bookID, itemID string) (*fq.ChapterContent, error) {
	s.mu.Lock()
	ch := s.last
	s.last = plugin.ChapterContent{}
	s.mu.Unlock()
	if ch.BookID != bookID || ch.ItemID != itemID {
		var err error
		if ch, err = s.cr.ReadChapter(ctx, bookID, itemID); err != nil {
			return nil, err
		}
	}
	return &fq.ChapterContent{
		BookID: bookID, ItemID: ch.ItemID, SourceID: pluginBookSourceID(s.inst.ID()),
		Title: ch.Title, Order: ch.Index + 1, PrevItemID: ch.PrevID, NextItemID: ch.NextID,
		Paragraphs: ch.Paragraphs, Locked: ch.Locked, LockReason: ch.Notice,
		SourceName: s.inst.Manifest().Label,
	}, nil
}

// pluginRegisterBookSource plugs the plugin's current instance into the
// reader's service.
func (a *app) pluginRegisterBookSource(f *fqApp, p *pluginApp, cr plugin.ChapterReader) *pluginBookSource {
	bs := &pluginBookSource{inst: p.inst, cr: cr}
	f.svc.SetExternalSource(pluginBookSourceID(p.id), bs)
	return bs
}

// pluginOpenReaderWork opens card as a book in MyFanqie's reader on the
// plugin's page, at the plugin's record of it (weread.qq.com's progress from
// any device) or, where that names the chapter read here last, the finer
// local position MyFanqie keeps. Chapters are picked inside the reader (目录).
func (a *app) pluginOpenReaderWork(p *pluginApp, card plugin.CatalogCard) {
	cr := pluginReaderOf(p)
	bookID := strings.TrimSpace(card.ID)
	if cr == nil || bookID == "" {
		return
	}
	f := a.ensureFQ()
	if f == nil || f.svc == nil {
		a.toast = "阅读器还没准备好，请稍后重试"
		return
	}
	src := pluginBookSourceID(p.id)
	bs := a.pluginRegisterBookSource(f, p, cr)

	if top := p.top(); top != nil && top.kind == pluginPagePlayer && a.pluginPlayingFor(p) {
		a.pluginCheckpointFor(p, true)
		a.pluginStopPlayerFor(p)
	}
	pg := &pluginPage{kind: pluginPageReader, title: pluginFirstNonEmpty(card.Title, bookID), readerOpening: true}
	if top := p.top(); top != nil && top.kind == pluginPageReader {
		p.stack[len(p.stack)-1] = pg // another book from inside the reader
	} else {
		p.push(pg)
	}

	saved, hasSaved := f.shelfLookup(src, bookID)
	hasSaved = hasSaved && saved.LastItemID != ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), pluginRequestTimeout)
		ch, err := cr.ReadChapter(ctx, bookID, "")
		cancel()
		if err == nil {
			bs.mu.Lock()
			bs.last = ch
			bs.mu.Unlock()
		}
		a.post(func() {
			if !a.pluginAlive(p) || p.top() != pg {
				return
			}
			fresh := err == nil && (ch.Index > 0 || ch.Paragraph > 0) // the plugin has a record
			switch {
			case hasSaved && (!fresh || saved.LastItemID == ch.ItemID):
				pg.readerOpening = false
				a.fqOpenChapter(src, bookID, saved.LastItemID, saved.LastOrder)
			case err != nil:
				pg.readerErr = err.Error()
			default:
				pg.readerOpening = false
				a.fqOpenChapterAt(src, bookID, ch.ItemID, ch.Index+1, onOff(ch.Paragraph > 0, ch.Paragraph, -1), false, false)
			}
		})
	}()
}

// pluginHostsReader: MyFanqie's reader shows this plugin's book.
func (a *app) pluginHostsReader(p *pluginApp) bool {
	f := a.fq
	if p == nil || f == nil {
		return false
	}
	top := f.top()
	return top != nil && top.kind == fqPageReader && f.reader.sourceID == pluginBookSourceID(p.id)
}

// fqHosted: the active mode is a reader plugin showing MyFanqie's reader,
// which then owns the keyboard, edge and focus rules MyFanqie's mode has.
func (a *app) fqHosted() bool {
	if !a.mode.isPlugin() {
		return false
	}
	p := a.activePlugin()
	if p == nil {
		return false
	}
	top := p.top()
	return top != nil && top.kind == pluginPageReader && !top.readerOpening && a.pluginHostsReader(p)
}

// pluginReaderView draws the plugin's reader page: MyFanqie's reader, the
// wait for the resume position, or its failure.
func (a *app) pluginReaderView(c *ui.Context, p *pluginApp, pg *pluginPage) {
	if pg.readerOpening {
		ui.Column(c.Key("pl-" + p.id + "-tr-open")).Fill().Center().Gap(12).Padding(24).Children(func() {
			if pg.readerErr == "" {
				ui.Text(c, tl("正在打开…")).FontSize(13.5).TextColor(pal.muted)
				return
			}
			rawText(c, pg.readerErr).FontSize(13).TextColor(pal.text).MaxLines(3)
			ui.Row(c).Gap(10).Children(func() {
				if ui.Button(c.Key("pl-"+p.id+"-tr-back"), tl("返回")).Clicked() {
					a.pluginPopFor(p)
				}
				if p.authInfo.SignedIn == false && (pluginQRCapable(p) || p.hasCap(plugin.CapCookieAuth)) {
					if ui.Button(c.Key("pl-"+p.id+"-tr-login"), tl("登录")).Clicked() {
						a.pluginOpenAuth(p)
					}
				}
			})
		})
		return
	}
	if book := pg.readerBook; book != "" && !a.pluginHostsReader(p) {
		// Back from another mode: reopen the book where it was left.
		pg.readerBook = ""
		src := pluginBookSourceID(p.id)
		f, cr := a.fq, pluginReaderOf(p)
		if saved, ok := f.shelfLookup(src, book); ok && saved.LastItemID != "" && cr != nil && f.svc != nil {
			a.pluginRegisterBookSource(f, p, cr)
			a.fqOpenChapter(src, book, saved.LastItemID, saved.LastOrder)
		}
	}
	if !a.pluginHostsReader(p) {
		// The reader was closed from inside (its back button): leave with it.
		a.post(func() {
			if p.top() == pg {
				a.pluginPopFor(p)
			}
		})
		return
	}
	a.fqReaderView(c)
}

// pluginCloseReader leaves MyFanqie's reader when the plugin's reader page
// goes; fqPop saves the position.
func (a *app) pluginCloseReader(p *pluginApp) {
	if a.pluginHostsReader(p) {
		a.fqPop()
	}
}

// pluginUploadReadProgress sends the reader's position in a plugin's book to
// the plugin (weread.qq.com's reading progress), on chapter switch and exit.
func (a *app) pluginUploadReadProgress(sourceID, bookID, itemID string, paragraph int) {
	id := strings.TrimPrefix(sourceID, fq.ExternalSourcePrefix)
	var p *pluginApp
	if a.plugins != nil {
		p = a.plugins[id]
	}
	cr := pluginReaderOf(p)
	if cr == nil || bookID == "" || itemID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := cr.SaveChapterProgress(ctx, plugin.ChapterProgress{BookID: bookID, ItemID: itemID, Paragraph: max(0, paragraph)})
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("%s: reading progress upload: %v", id, err)
		}
	}()
}

// pluginOpenAuth surfaces the mode's sign-in surface: the top-right account
// button, the login guidance on a failed chapter or a signed-out home.
func (a *app) pluginOpenAuth(p *pluginApp) {
	if p == nil {
		return
	}
	if p.hasCap(plugin.CapWebLogin) {
		a.pluginShowLogin(p)
		return
	}
	if pluginQRCapable(p) {
		p.authOpen = true
		if !p.authInfo.SignedIn {
			a.pluginStartQR(p)
		}
		a.pluginRefreshAuthFor(p)
		return
	}
	if p.hasCap(plugin.CapCookieAuth) {
		p.authOpen = true
		p.authErr = ""
		a.pluginRefreshAuthFor(p)
		return
	}
	a.toast = "请在浏览器登录 " + p.displayLabel() + " 后重试"
}
