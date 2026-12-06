package app

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// 本地 (#273) is the videos of folders on this computer, flicked through as
// 抖音's are, and shown as cards. What each file played, 喜欢 and 收藏 is
// kept in local-videos.json beside the settings, by its path; the list puts
// the least played first, those played as often in a new order each time.

// A local video's dy.Video has its path as ID after localIDPrefix, and its
// file as PlayURL. It has no author: nothing of it goes to Douyin.
const localIDPrefix = "local:"

func isLocalVideo(v dy.Video) bool { return strings.HasPrefix(v.ID, localIDPrefix) }

func localVideoPath(v dy.Video) string { return strings.TrimPrefix(v.ID, localIDPrefix) }

// localVideoExts are the files 本地 lists. A file still downloading, as
// .part or .crdownload, has its own extension and is left out.
var localVideoExts = map[string]bool{
	".mp4": true, ".mov": true, ".m4v": true, ".mkv": true,
	".webm": true, ".avi": true, ".flv": true, ".ts": true,
}

// localStat is what is kept of one file. A file with nothing to keep has
// no entry.
type localStat struct {
	Plays int  `json:"plays,omitempty"`
	Liked bool `json:"liked,omitempty"`
	Saved bool `json:"saved,omitempty"`
}

func (s localStat) empty() bool { return s == localStat{} }

// localStore is local-videos.json.
type localStore struct {
	Folders []string             `json:"folders,omitempty"`
	Videos  map[string]localStat `json:"videos,omitempty"` // by the file's path
}

// localShelf is which of the videos 本地 shows: all, or those liked or saved.
type localShelf uint8

const (
	localAll localShelf = iota
	localLiked
	localSaved
)

var localShelfNames = [...]string{"全部", "喜欢", "收藏"}

// localFilter is what 本地 lists, its cards and the flicking through them.
type localFilter struct {
	shelf localShelf
}

func (f localFilter) keeps(st localStat) bool {
	switch f.shelf {
	case localLiked:
		return st.Liked
	case localSaved:
		return st.Saved
	}
	return true
}

// localVideos is 本地's state.
type localVideos struct {
	file    string // local-videos.json; "" keeps nothing
	store   localStore
	page    *page // 本地 in the dock
	filter  localFilter
	counted *slot // whose play was counted last: another plays before it counts again
	picking bool  // the folder dialog is open
	files   localFileServer
}

// loadLocalVideos reads local-videos.json and makes 本地's page.
func (a *app) loadLocalVideos() {
	l := &a.lv
	if a.settingsFile != "" {
		l.file = filepath.Join(filepath.Dir(a.settingsFile), "local-videos.json")
		if raw, err := os.ReadFile(l.file); err == nil {
			if err := json.Unmarshal(raw, &l.store); err != nil {
				log.Printf("local: read %s: %v", l.file, err)
				l.store = localStore{}
			}
		}
	}
	p := &page{title: "本地", grid: true, covers: portraitCovers}
	p.restart = a.localPager
	p.next = p.restart()
	l.page = p
}

func (l *localVideos) save() {
	if l.file == "" {
		return
	}
	raw, err := json.Marshal(l.store)
	if err == nil {
		err = writeFileAtomic(filepath.Dir(l.file), l.file, raw)
	}
	if err != nil {
		log.Printf("local: save: %v", err)
	}
}

func (l *localVideos) put(path string, st localStat) {
	if st.empty() {
		delete(l.store.Videos, path)
	} else {
		if l.store.Videos == nil {
			l.store.Videos = map[string]localStat{}
		}
		l.store.Videos[path] = st
	}
	l.save()
}

// localPager lists the folders' videos as they are now, once: the folders
// are read and the list ordered off the frame, from what is kept as the
// list starts.
func (a *app) localPager() dy.Pager[dy.Video] {
	l := &a.lv
	folders, stats, filter := slices.Clone(l.store.Folders), cloneLocalStats(l.store.Videos), l.filter
	rng := mrand.New(mrand.NewPCG(mrand.Uint64(), mrand.Uint64()))
	served := false
	return func() ([]dy.Video, error) {
		if served || len(folders) == 0 {
			return nil, nil
		}
		served = true
		files, err := scanLocal(folders)
		if err != nil {
			log.Printf("local: %v", err)
			if len(files) == 0 {
				return nil, err
			}
		}
		files = orderLocal(files, stats, filter, rng)
		vs := make([]dy.Video, len(files))
		for i, f := range files {
			vs[i] = f.video(stats[f.path], l.files.playURL(f.path))
		}
		return vs, nil
	}
}

func cloneLocalStats(m map[string]localStat) map[string]localStat {
	out := make(map[string]localStat, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// localFile is a video found in a folder.
type localFile struct {
	path string
	mod  time.Time
	size int64
}

func (f localFile) video(st localStat, playURL string) dy.Video {
	name := filepath.Base(f.path)
	return dy.Video{
		ID: localIDPrefix + f.path, Desc: strings.TrimSuffix(name, filepath.Ext(name)),
		PlayURL: playURL, Size: f.size, Created: f.mod, Liked: st.Liked, Saved: st.Saved,
	}
}

// scanLocal finds the videos in folders and those under them, each once
// where folders nest. Hidden files and folders are left out, and the
// recycle bin and system folders of a drive's root.
func scanLocal(folders []string) ([]localFile, error) {
	seen := map[string]bool{}
	var files []localFile
	var errs []error
	for _, root := range folders {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root {
					return err
				}
				return nil // a folder it cannot read: the rest still lists
			}
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || d.IsDir() && (strings.HasPrefix(name, "$") || name == "System Volume Information")) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !localVideoExts[strings.ToLower(filepath.Ext(name))] || seen[p] {
				return nil
			}
			info, err := os.Stat(p) // through a link, to the file
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			seen[p] = true
			files = append(files, localFile{path: p, mod: info.ModTime(), size: info.Size()})
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return files, errors.Join(errs...)
}

// orderLocal is the videos filter keeps, the least played first, those
// played as often shuffled by rng.
func orderLocal(files []localFile, stats map[string]localStat, filter localFilter, rng *mrand.Rand) []localFile {
	kept := make([]localFile, 0, len(files))
	for _, f := range files {
		if filter.keeps(stats[f.path]) {
			kept = append(kept, f)
		}
	}
	rng.Shuffle(len(kept), func(i, j int) { kept[i], kept[j] = kept[j], kept[i] })
	slices.SortStableFunc(kept, func(x, y localFile) int { return cmp.Compare(stats[x.path].Plays, stats[y.path].Plays) })
	return kept
}

// watchLocal counts s played once it played watchedAfter, as 抖音's are
// counted watched, and again once another played or it looped.
func (a *app) watchLocal(s *slot, at time.Duration, looped bool) {
	l := &a.lv
	if looped && l.counted == s {
		l.counted = nil
	}
	if at < watchedAfter || l.counted == s {
		return
	}
	l.counted = s
	path := localVideoPath(s.v)
	st := l.store.Videos[path]
	st.Plays++
	l.put(path, st)
}

// toggleLocal likes s's video, or saves it, or takes that back.
func (a *app) toggleLocal(s *slot, save bool) {
	path := localVideoPath(s.v)
	st := a.lv.store.Videos[path]
	if save {
		st.Saved = !st.Saved
		s.v.Saved = st.Saved
	} else {
		st.Liked = !st.Liked
		s.v.Liked = st.Liked
	}
	a.lv.put(path, st)
}

// localKeys are the 抖音 keys that work over a local video: the rest ask
// Douyin about it.
var localKeys = map[keyActionID]bool{actLike: true, actCollect: true, actAutoNext: true}

func (a *app) setLocalFilter(f localFilter) {
	if a.lv.filter == f {
		return
	}
	a.lv.filter = f
	a.refresh(a.lv.page)
}

// pickLocalFolders asks for folders to add to 本地.
func (a *app) pickLocalFolders() {
	if a.lv.picking {
		return
	}
	a.lv.picking = true
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: tl("选择本地视频文件夹"), ButtonLabel: tl("添加"), Directory: true, Multiple: true}
	go func() {
		paths, _ := mygo.Dialog.Open(opts)
		a.post(func() {
			a.lv.picking = false
			a.addLocalFolders(paths)
		})
	}()
}

func (a *app) addLocalFolders(paths []string) {
	l := &a.lv
	added := false
	for _, p := range paths {
		if abs, err := filepath.Abs(p); err == nil && !slices.Contains(l.store.Folders, abs) {
			l.store.Folders = append(l.store.Folders, abs)
			added = true
		}
	}
	if added {
		l.save()
		a.reloadLocal()
	}
}

func (a *app) removeLocalFolder(dir string) {
	l := &a.lv
	l.store.Folders = slices.DeleteFunc(l.store.Folders, func(f string) bool { return f == dir })
	l.save()
	a.reloadLocal()
}

// reloadLocal reads the folders again: at once where 本地 shows, else once
// it does.
func (a *app) reloadLocal() {
	p := a.lv.page
	if len(a.pages) > 0 && a.cur() == p {
		a.refresh(p)
	} else {
		a.empty(p)
	}
}

// localHeader is atop 本地's cards: what they show, flicking through them,
// and adding folders.
func (a *app) localHeader(c *ui.Context) {
	l := &a.lv
	p := l.page
	ui.Row(c.Key("local-head")).Height(40+barGutter).Padding(0, barGutter+16, barGutter, 24).Gap(22).AlignItems(ui.Center).Children(func() {
		for i, name := range localShelfNames {
			f := localFilter{shelf: localShelf(i)}
			if localTab(c, "local-shelf-"+name, name, l.filter == f) {
				a.setLocalFilter(f)
			}
		}
		ui.Box(c).Grow(1)
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			if len(p.list) > 0 && ui.Button(c.Key("local-play"), tl("开始刷播")).Clicked() {
				a.play(p, 0)
			}
			if ui.Button(c.Key("local-add"), tl("添加文件夹")).Disabled(l.picking).Clicked() {
				a.pickLocalFolders()
			}
			if len(l.store.Folders) > 0 && ui.Button(c.Key("local-folders"), tl("管理文件夹")).Clicked() {
				a.openSettings(settingsPlay)
			}
		})
	})
}

// localTab is a tab of localHeader, as 精选's.
func localTab(c *ui.Context, key, label string, on bool) bool {
	b := ui.ButtonBase(c.Key(key)).Column().Gap(5).AlignItems(ui.Center).FocusRing(false).Label(tl(label))
	b.Children(func() {
		color := pal.muted
		switch {
		case on:
			color = pal.strong
		case b.Hovered():
			color = pal.text
		}
		ui.Text(c, tl(label)).FontSize(15).FontWeight(onOff(on, 700, 500)).TextColor(color).SingleLine()
		bar := ui.Box(c).Width(16).Height(3).Radius(2)
		if on {
			bar.Background(pal.accent)
		}
	})
	return b.Clicked()
}

// localGrid is 本地's cards, or how to fill it while it has none.
func (a *app) localGrid(c *ui.Context, p *page) {
	l := &a.lv
	if len(p.list) == 0 {
		text := "这些文件夹里没有视频"
		switch {
		case len(l.store.Folders) == 0:
			text = "把电脑里的视频文件夹加进来，像刷抖音一样刷本地视频"
		case p.fetching || !p.done:
			text = "正在读取文件夹…"
		case p.msg != "":
			text = p.msg
		case l.filter.shelf == localLiked:
			text = "还没有喜欢的本地视频"
		case l.filter.shelf == localSaved:
			text = "还没有收藏的本地视频"
		}
		ui.Column(c.Key("local-empty")).Grow(1).Center().Gap(14).Padding(0, barGutter, 80, 0).Children(func() {
			ui.Icon(c, iconFolder).Size(40, 40).TextColor(pal.faint)
			ui.Text(c, tl(text)).FontSize(14).TextColor(pal.muted)
			if len(l.store.Folders) == 0 && ui.Button(c.Key("local-empty-add"), tl("添加文件夹")).Disabled(l.picking).Clicked() {
				a.pickLocalFolders()
			}
		})
		return
	}
	w, _ := a.roomSize(c)
	inner := w - contentLeft - 24 - barGutter - 16
	cols := max(2, int((inner+16)/(180+16)))
	rows := (len(p.list) + cols - 1) / cols
	p.gridList.KeepOffset = true
	ui.List(c.Key("local-grid"), &p.gridList, rows+1, func(row int) {
		if row == rows {
			ui.Row(c.Key("local-foot")).Padding(24, 0, 32, 0).Justify(ui.Center).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("共 %d 个视频", len(p.list)))).FontSize(12.5).TextColor(pal.faint)
			})
			return
		}
		ui.Row(c).Padding(0, barGutter, 26, 24).Gap(16).AlignItems(ui.Start).Children(func() {
			for j := range cols {
				if i := row*cols + j; i < len(p.list) {
					a.localCard(c.Key(fmt.Sprint(i)), p, i, p.list[i]).Grow(1).Basis(0).MinWidth(0)
				} else {
					ui.Box(c).Grow(1).Basis(0).MinWidth(0)
				}
			}
		})
	}).Grow(1).Padding(4, 0, 0, 0)
}

// localCardTints color a card by its folder: a file has no cover to show.
var localCardTints = [...][2]ui.Color{
	{ui.Hex("#3a4a6b"), ui.Hex("#1d2538")},
	{ui.Hex("#5b3a6b"), ui.Hex("#2b1d38")},
	{ui.Hex("#6b4a3a"), ui.Hex("#382419")},
	{ui.Hex("#2f5d55"), ui.Hex("#17302c")},
	{ui.Hex("#6b3a48"), ui.Hex("#381d25")},
	{ui.Hex("#4f5a2f"), ui.Hex("#292f17")},
}

func localTint(dir string) [2]ui.Color {
	h := fnv.New32a()
	h.Write([]byte(dir))
	return localCardTints[h.Sum32()%uint32(len(localCardTints))]
}

// localCard is a video of 本地's grid: its name over its folder's color,
// how often it played, and whether it is liked or saved. A click flicks
// through the list from it.
func (a *app) localCard(c *ui.Context, p *page, i int, s *slot) ui.Element {
	path := localVideoPath(s.v)
	dir := filepath.Base(filepath.Dir(path))
	st := a.lv.store.Videos[path]
	b := ui.ButtonBase(c).Column().AlignItems(ui.Stretch).Justify(ui.Start).Gap(8).FocusRing(false).Label(tl(s.v.Desc))
	b.Children(func() {
		tint := localTint(filepath.Dir(path))
		ui.Box(c).AspectRatio(portraitCovers.ratio()).Radius(10).Clip().Gradient(tint[0], tint[1], 160).Children(func() {
			ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Children(func() {
				ui.Icon(c, iconPlay).Size(30, 30).TextColor(white).Opacity(onOff[float32](b.Hovered(), 0.95, 0.6))
			})
			ui.Text(c, tl(strings.ToUpper(strings.TrimPrefix(filepath.Ext(path), ".")))).Absolute().Top(8).Left(10).
				FontSize(11).FontWeight(700).TextColor(ui.RGBA(255, 255, 255, 0.7))
			ui.Row(c).Absolute().Left(0).Right(0).Bottom(0).Padding(18, 10, 7, 10).Gap(6).AlignItems(ui.Center).
				Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180).Children(func() {
				ui.Text(c, tl(fmt.Sprintf("播放 %d 次", st.Plays))).FontSize(12).FontWeight(500).TextColor(white).Grow(1)
				if st.Liked {
					ui.Icon(c, iconHeartFill).Size(13, 13).TextColor(vid.accent)
				}
				if st.Saved {
					ui.Icon(c, iconStar).Size(13, 13).TextColor(starColor)
				}
			})
		})
		ui.Text(c, tl(s.v.Desc)).FontSize(14).TextColor(onOff(b.Hovered(), pal.strong, pal.text)).MaxLines(2)
		ui.Text(c, tl(dir)).FontSize(12).TextColor(pal.faint).SingleLine()
	})
	if b.Clicked() {
		a.play(p, i)
	}
	return b
}

// localCaption is over a local video in place of 抖音's: its name, its
// folder and how often it played.
func (a *app) localCaption(c *ui.Context, s *slot, alpha float32, active bool) bool {
	if alpha <= 0.01 && !active {
		return false
	}
	path := localVideoPath(s.v)
	col := ui.Column(c.Key("caption")).Absolute().Left(0).Right(0).Bottom(0).Padding(64, 96, 44+18+6, 18).Gap(6).
		Opacity(alpha).Translate(0, (1-alpha)*8).Gradient(ui.RGBA(0, 0, 0, 0), ui.RGBA(0, 0, 0, 0.55), 180)
	if !active {
		col.PassThrough()
	}
	shadow := ui.RGBA(0, 0, 0, 0.4)
	col.Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconFolder).Size(15, 15).TextColor(white)
			ui.Text(c, tl(filepath.Base(filepath.Dir(path)))).FontSize(16).FontWeight(700).TextColor(white).TextShadow(0, 1, 2, shadow).SingleLine().Shrink(1).MinWidth(0)
			ui.Text(c, tl(fmt.Sprintf("· 播放 %d 次", a.lv.store.Videos[path].Plays))).FontSize(12.5).TextColor(ui.RGBA(255, 255, 255, 0.6))
		})
		ui.Text(c, tl(s.v.Desc)).FontSize(14).TextColor(ui.RGBA(255, 255, 255, 0.88)).MaxLines(2).TextShadow(0, 1, 2, shadow).Selectable()
	})
	return col.Hovered()
}

// localRail is the rail beside a local video: 喜欢 and 收藏 kept here, and
// back to the cards.
func (a *app) localRail(c *ui.Context, s *slot, icon, gap, alpha float32, active bool) bool {
	col := ui.Column(c.Key("rail")).Absolute().Right(14).Bottom(64).Gap(gap).AlignItems(ui.Center).Opacity(alpha)
	if !active {
		col.PassThrough()
	}
	col.Children(func() {
		if railAction(c, "like", iconHeartFill, icon, onOff(s.v.Liked, "取消喜欢", "喜欢"), "喜欢", onOff(s.v.Liked, vid.accent, white)).Clicked() {
			a.toggleLocal(s, false)
		}
		if railAction(c, "collects", iconStar, icon, onOff(s.v.Saved, "取消收藏", "收藏"), "收藏", onOff(s.v.Saved, starColor, white)).Clicked() {
			a.toggleLocal(s, true)
		}
		if railAction(c, "local-overview", iconGrid, icon, "全部视频", "总览", white).Clicked() {
			a.back()
		}
	})
	return col.Hovered()
}

// localSettings is 本地's folders, in 设置 → 播放.
func (a *app) localSettings(c *ui.Context, group func(string, func()), row func(string, string, func())) {
	l := &a.lv
	group("本地视频", func() {
		for _, dir := range l.store.Folders {
			row(dir, "", func() {
				if ui.Button(c.Key("local-remove:"+dir), tl("移除")).Clicked() {
					a.removeLocalFolder(dir)
				}
			})
		}
		row("添加文件夹", "抖音左侧栏「本地」里刷这些文件夹（含子文件夹）的视频，优先放播放次数少的", func() {
			if ui.Button(c.Key("local-settings-add"), tl("选择…")).Disabled(l.picking).Clicked() {
				a.pickLocalFolders()
			}
		})
	})
}

// localFileServer serves 本地's files to AVFoundation on macOS over
// 127.0.0.1, as the proxy takes them: it remuxes the .mkv, .webm and .flv
// AVPlayer cannot open, from http alone. Each path is reachable at a token
// made of it and a secret of this run. Elsewhere the players open a path.
type localFileServer struct {
	once   sync.Once
	addr   string
	secret [32]byte
	mu     sync.Mutex
	paths  map[string]string // by token
}

func (f *localFileServer) playURL(path string) string {
	if runtime.GOOS != "darwin" {
		return path
	}
	f.once.Do(f.start)
	if f.addr == "" {
		return (&url.URL{Scheme: "file", Path: path}).String()
	}
	sum := sha256.Sum256(append(f.secret[:], path...))
	token := hex.EncodeToString(sum[:16])
	f.mu.Lock()
	f.paths[token] = path
	f.mu.Unlock()
	return "http://" + f.addr + "/" + token + "/" + url.PathEscape(filepath.Base(path))
}

func (f *localFileServer) start() {
	if _, err := rand.Read(f.secret[:]); err != nil {
		log.Printf("local: %v", err)
		return
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Printf("local: %v", err)
		return
	}
	f.paths, f.addr = map[string]string{}, ln.Addr().String()
	go func() { _ = http.Serve(ln, f) }()
}

func (f *localFileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	f.mu.Lock()
	path, ok := f.paths[token]
	f.mu.Unlock()
	if !ok || r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), file)
}
