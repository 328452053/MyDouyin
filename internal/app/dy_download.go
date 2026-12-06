package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"douyin/internal/dy"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// A save to Downloads of a 抖音 or TikTok post is a job of 下载列表 (#272):
// a video's file, or a 图文 post's folder of pictures. The list is kept in
// douyin-downloads.json beside the settings; a job that was running as the
// app quit comes back 已中断, to retry.

const (
	platformDouyin = "抖音"
	platformTikTok = "TikTok"
)

type dyDownloadJob struct {
	Platform  string // platformDouyin or platformTikTok: whose client fetches it
	ID        string
	Author    string
	Title     string
	Album     bool
	Dst       string // the file, or a 图文 post's folder
	Completed bool
	Error     string

	v      *dy.Video // the post as its page loaded it, nil to read it again
	s      *slot     // the post on screen, whose s.saved tells how it went
	cancel context.CancelFunc
	status string
}

type dyDownloads struct {
	jobs []*dyDownloadJob
	open bool
	file string // "" without a settings file, as in tests
}

func (a *app) loadDyDownloads() {
	d := &a.dl
	if a.settingsFile == "" {
		return
	}
	d.file = filepath.Join(filepath.Dir(a.settingsFile), "douyin-downloads.json")
	raw, err := os.ReadFile(d.file)
	if err != nil {
		return
	}
	var jobs []*dyDownloadJob
	if err := json.Unmarshal(raw, &jobs); err != nil {
		log.Printf("douyin: read download history: %v", err)
		return
	}
	for _, j := range jobs {
		if j != nil && j.ID != "" && filepath.IsAbs(j.Dst) && (j.Platform == platformDouyin || j.Platform == platformTikTok) {
			d.jobs = append(d.jobs, j)
		}
	}
}

func (a *app) persistDownloads() {
	d := &a.dl
	if d.file == "" {
		return
	}
	raw, err := json.Marshal(d.jobs)
	if err == nil {
		err = writeFileAtomic(filepath.Dir(d.file), d.file, raw)
	}
	if err != nil {
		a.toast = "无法保存下载任务：" + err.Error()
	}
}

func (d *dyDownloads) find(platform, id string) *dyDownloadJob {
	i := slices.IndexFunc(d.jobs, func(j *dyDownloadJob) bool { return j.Platform == platform && j.ID == id })
	if i < 0 {
		return nil
	}
	return d.jobs[i]
}

// add puts v at the top of the list, as a new job or its old one again.
func (d *dyDownloads) add(platform string, v dy.Video) (*dyDownloadJob, error) {
	dir, err := downloadsDir()
	if err != nil {
		return nil, err
	}
	dst := filepath.Join(dir, fileName(platform, v))
	if v.IsAlbum() {
		dst = filepath.Join(dir, albumDir(platform, v))
	}
	d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return j.Platform == platform && j.ID == v.ID })
	j := &dyDownloadJob{Platform: platform, ID: v.ID, Author: v.Author, Title: v.Desc, Album: v.IsAlbum(), Dst: dst, v: &v}
	d.jobs = append(d.jobs, j)
	return j, nil
}

// save downloads s to Downloads at the quality chosen, as a job of 下载列表,
// from 更多's 下载 and the 下载 key. A toast tells how far it is, then what it
// came to. A post already downloading is left to go on.
func (a *app) save(s *slot) {
	if s.v.Live != nil {
		return
	}
	platform := onOff(a.isTikTok(), platformTikTok, platformDouyin)
	if j := a.dl.find(platform, s.v.ID); j != nil && j.cancel != nil {
		a.toast = "已在下载列表中"
		return
	}
	j, err := a.dl.add(platform, s.v)
	if err != nil {
		s.saved = "下载失败：" + err.Error()
		return
	}
	j.s = s
	a.runDownload(j)
}

// downloadKey is the 下载 key: the post showing saved, once its video has
// loaded.
func (a *app) downloadKey(s *slot) {
	switch {
	case s.v.Live != nil:
		a.indicate("直播不能下载", "")
	case s.saved == "保存中…":
		a.toast = "已在下载列表中"
	case !canSave(s):
		a.indicate("视频还没加载好", "")
	default:
		a.save(s)
	}
}

// dyClient is what a job fetches through: its platform's client.
type dyClient struct {
	video    func(id string) (dy.Video, error)
	download func(ctx context.Context, u, dst string, progress func(done, total int64)) error
	image    func(u string) ([]byte, error)
}

func (a *app) dyClient(platform string) (dyClient, error) {
	if platform == platformTikTok {
		c := a.tt
		if c == nil {
			return dyClient{}, errors.New("TikTok 还没打开，切到 TikTok 后再重试")
		}
		// TikTok's client takes no context: a job cancelled goes on to the
		// end, and runDownload removes what it saved.
		download := func(_ context.Context, u, dst string, progress func(done, total int64)) error {
			return c.Download(u, dst, progress)
		}
		return dyClient{c.Video, download, c.Image}, nil
	}
	if a.c == nil {
		return dyClient{}, errors.New("抖音还没准备好")
	}
	return dyClient{a.c.Video, a.c.DownloadContext, a.c.Image}, nil
}

// runDownload starts j: the post read again if its page's copy is gone,
// then its video or pictures saved.
func (a *app) runDownload(j *dyDownloadJob) {
	if j.cancel != nil {
		return
	}
	client, clientErr := a.dyClient(j.Platform)
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel, j.status, j.Completed, j.Error = cancel, "正在准备下载…", false, ""
	s, v, quality, dst, id, album := j.s, j.v, a.quality, j.Dst, j.ID, j.Album
	toastID := "save:" + dst
	if s != nil {
		s.saved = "保存中…"
		if !album {
			a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl("下载中…"), Timeout: -1})
		}
	}
	a.persistDownloads()
	show := func(status string, toast bool) {
		a.post(func() {
			if j.cancel != nil {
				j.status = status
			}
			if toast && s != nil && s.saved == "保存中…" {
				a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(status), Timeout: -1})
			}
		})
	}
	go func() {
		defer cancel()
		saved := 0
		err := func() error {
			if clientErr != nil {
				return clientErr
			}
			if v == nil {
				got, err := client.video(id)
				if err != nil {
					return err
				}
				v = &got
			}
			if album {
				if !v.IsAlbum() {
					return errors.New("这个图文已经没有图片了")
				}
				ps := v.Album.Photos
				var err error
				saved, err = savePhotoFiles(ctx, client.image, dst, ps, len(ps), 0, func(n int) {
					show(fmt.Sprintf("已存 %d/%d 张", n, len(ps)), false)
				})
				return err
			}
			shown := ""
			err := client.download(ctx, videoQuality(*v, quality).URL, dst, func(done, total int64) {
				if title := downloadProgress(done, total); title != shown {
					shown = title
					show(title, true)
				}
			})
			if err == nil && ctx.Err() != nil {
				os.Remove(dst)
				return ctx.Err()
			}
			return err
		}()
		cancelled := err != nil && ctx.Err() != nil
		if err != nil {
			log.Printf("douyin: download %s %s: %v", j.Platform, id, err)
		}
		a.post(func() {
			j.cancel, j.status, j.v, j.s = nil, "", nil, nil
			j.Completed = err == nil
			if err != nil && !cancelled {
				j.Error = err.Error()
			}
			if s != nil {
				switch {
				case err == nil && album:
					s.saved = fmt.Sprintf("已存到 下载/%s（%d 张）", filepath.Base(dst), saved)
				case err == nil:
					s.saved = "已存到 下载/" + filepath.Base(dst)
				case cancelled:
					s.saved = ""
				default:
					s.saved = "下载失败：" + err.Error()
				}
				said := onOff(cancelled, "已取消下载", s.saved)
				if album {
					a.toast = said
				} else {
					a.saveToasts = append(a.saveToasts, ui.Toast{ID: toastID, Title: tl(said)})
				}
			}
			a.persistDownloads()
		})
	}()
}

// jobState is what 下载列表 says of j.
func (j *dyDownloadJob) state() string {
	switch {
	case j.cancel != nil:
		return j.status
	case j.Completed:
		return "已完成"
	case j.Error != "":
		return "下载失败：" + j.Error
	}
	return "已中断"
}

var revealLabel = onOff(runtime.GOOS == "darwin", "在访达中显示", "在资源管理器中显示")

// downloadsDialog is 下载列表: the jobs, the latest first, each to cancel,
// retry or show in its folder.
func (a *app) downloadsDialog(c *ui.Context) {
	d := &a.dl
	if !d.open {
		return
	}
	w, h := c.Size()
	ui.DialogBase(c.Key("dy-downloads"), &d.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.5))
		panel.Width(min(660, w-32)).Height(min(540, h-32)).Radius(16).Padding(20).Gap(10).Background(pal.popover).Label(tl("下载列表"))
		ui.Row(c.Key("dy-downloads-head")).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, tl("下载列表")).FontSize(17).FontWeight(700).TextColor(pal.strong).Grow(1)
			if slices.ContainsFunc(d.jobs, func(j *dyDownloadJob) bool { return j.cancel == nil }) &&
				ui.Button(c.Key("dy-downloads-clear"), tl("清除记录")).Clicked() {
				d.jobs = slices.DeleteFunc(d.jobs, func(j *dyDownloadJob) bool { return j.cancel == nil })
				a.persistDownloads()
			}
			if iconButton(c.Key("dy-downloads-close"), iconClose, 16, pal.muted, "关闭").Clicked() {
				d.open = false
			}
		})
		if len(d.jobs) == 0 {
			ui.Text(c, tl("还没有下载任务")).TextColor(pal.muted)
		}
		ui.Scroll(c.Key("dy-downloads-list")).Grow(1).MinHeight(0).Children(func() {
			for i := len(d.jobs) - 1; i >= 0; i-- {
				j := d.jobs[i]
				key := j.Platform + ":" + j.ID
				ui.Row(c.Key(key)).Gap(10).Padding(10, 0).AlignItems(ui.Center).Children(func() {
					ui.Column(c.Key("info")).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Text(c, tl(ytFirstNonEmpty(j.Title, j.Author, j.ID))).TextColor(pal.strong).SingleLine()
						ui.Text(c, tl(filepath.Base(j.Dst))).TextColor(pal.muted).FontSize(12).SingleLine()
						ui.Text(c, tl(j.state())).TextColor(pal.muted).FontSize(12).MaxLines(2)
					})
					switch {
					case j.cancel != nil:
						if ui.Button(c.Key(key+":cancel"), tl("取消")).Clicked() {
							j.cancel()
						}
					case j.Completed:
						if ui.Button(c.Key(key+":reveal"), tl(revealLabel)).Clicked() {
							mygo.Shell.ShowItemInFolder(j.Dst)
						}
					default:
						if ui.Button(c.Key(key+":retry"), tl("重试")).Clicked() {
							a.runDownload(j)
						}
					}
				})
			}
		})
	})
}
