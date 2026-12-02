package dy

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// albumImage is images[i] as /aweme/v1/web/ lists send it (2026-12-02).
func albumImage(n string, w, h int, extra string) string {
	b, _ := json.Marshal(map[string]any{
		"width": w, "height": h, "uri": "tos-cn-i-0813/" + n,
		"url_list": []string{
			"https://p3-pc-sign.douyinpic.com/tos-cn-i-0813/" + n + "~tplv-dy-aweme-images-v2:3000:3000:q75.webp?x=1",
			"https://p26-pc-sign.douyinpic.com/tos-cn-i-0813/" + n + "~tplv-dy-aweme-images-v2:3000:3000:q75.webp?x=2",
			"https://p3-pc-sign.douyinpic.com/tos-cn-i-0813/" + n + "~tplv-dy-aweme-images-v2:3000:3000:q75.jpeg?x=3",
		},
		"download_url_list": []string{"https://p3-pc-sign.douyinpic.com/" + n + "~tplv-dy-water-v10:abc:3000:3000:q75.webp"},
	})
	if extra != "" {
		return strings.TrimSuffix(string(b), "}") + "," + extra + "}"
	}
	return string(b)
}

const silentPlaceholder = "https://lf3-static.bytednsdoc.com/obj/eden-cn/images_no_sound_volume_audio_file.mp3"

func TestVideosAlbum(t *testing.T) {
	for _, tc := range []struct {
		name, item string
		photos     int
		music      string
		start, end time.Duration
		title      string
	}{
		{"one picture, mp3 music",
			`{"aweme_id":"1","aweme_type":68,"media_type":2,"images":[` + albumImage("a", 1080, 1440, "") + `],
			  "music":{"title":"夜曲","play_url":{"url_list":["https://sf5-hl-cdn-tos.douyinstatic.com/obj/ies-music/a.mp3"]}},
			  "video":{"play_addr":{"url_list":["https://sf5-hl-cdn-tos.douyinstatic.com/obj/ies-music/a.mp3"]}}}`,
			1, "https://sf5-hl-cdn-tos.douyinstatic.com/obj/ies-music/a.mp3", 0, 0, "夜曲"},
		{"nine pictures, extensionless m4a, its part",
			`{"aweme_id":"2","aweme_type":68,"images":[` + strings.TrimSuffix(strings.Repeat(albumImage("b", 2712, 3357, "")+",", 9), ",") + `],
			  "music":{"title":"原声","play_url":{"url_list":["https://v3-dy-o.zjcdn.com/abc/?mime_type=audio_mp4"]}},
			  "image_album_music_info":{"begin_time":12000,"end_time":42000,"volume":100}}`,
			9, "https://v3-dy-o.zjcdn.com/abc/?mime_type=audio_mp4", 12 * time.Second, 42 * time.Second, "原声"},
		{"legacy type 2, no music: the silent placeholder is no music",
			`{"aweme_id":"3","aweme_type":2,"images":[` + albumImage("c", 800, 600, "") + `,` + albumImage("d", 800, 600, "") + `],
			  "music":null,"video":{"play_addr":{"url_list":["` + silentPlaceholder + `"]}},
			  "image_album_music_info":{"begin_time":0,"end_time":30000}}`,
			2, "", 0, 0, ""},
		{"music whose only address is the placeholder",
			`{"aweme_id":"4","aweme_type":68,"images":[` + albumImage("e", 800, 600, "") + `],
			  "music":{"title":"静音","play_url":{"url_list":["` + silentPlaceholder + `"]}}}`,
			1, "", 0, 0, "静音"},
	} {
		var list []aweme
		if err := json.Unmarshal([]byte("["+tc.item+"]"), &list); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		vs := videos(list)
		if len(vs) != 1 || !vs[0].IsAlbum() {
			t.Fatalf("%s: got %+v", tc.name, vs)
		}
		v, al := vs[0], vs[0].Album
		if len(al.Photos) != tc.photos || al.MusicURL != tc.music || al.MusicStart != tc.start || al.MusicEnd != tc.end || al.MusicTitle != tc.title {
			t.Errorf("%s: album %+v", tc.name, *al)
		}
		p := al.Photos[0]
		if !strings.Contains(p.URL, ".webp?x=1") || !strings.Contains(p.FallbackURL, ".jpeg?x=3") || p.DownloadURL != p.FallbackURL || p.W == 0 || p.H == 0 {
			t.Errorf("%s: photo %+v", tc.name, p)
		}
		// Without video.cover the first picture stands for it.
		if v.Cover != p.URL || v.Poster != p.URL || v.PlayURL != "" || v.Duration != 0 || v.W != p.W || v.H != p.H {
			t.Errorf("%s: video %+v", tc.name, v)
		}
		if !strings.HasSuffix(v.PageURL(), "/note/"+v.ID) {
			t.Errorf("%s: page %s", tc.name, v.PageURL())
		}
	}
}

// A 实况 picture keeps its clip; one without stays a still. When Douyin
// gives watermark_free_download_url_list, DownloadURL prefers it over url_list.
func TestVideosAlbumLivePhoto(t *testing.T) {
	var list []aweme
	item := `{"aweme_id":"5","aweme_type":68,"images":[` +
		albumImage("f", 1080, 1920, `"watermark_free_download_url_list":["https://p3-pc-sign.douyinpic.com/f-clean.jpeg"],"video":{"duration":2500,"play_addr":{"url_list":["https://v26.douyinvod.com/live.mp4"]}}`) + `,` +
		albumImage("g", 1080, 1920, `"video":null`) + `]}`
	if err := json.Unmarshal([]byte("["+item+"]"), &list); err != nil {
		t.Fatal(err)
	}
	ps := videos(list)[0].Album.Photos
	if ps[0].LiveVideoURL != "https://v26.douyinvod.com/live.mp4" || ps[0].LiveDuration != 2500*time.Millisecond || ps[1].LiveVideoURL != "" {
		t.Fatalf("photos %+v", ps)
	}
	if ps[0].DownloadURL != "https://p3-pc-sign.douyinpic.com/f-clean.jpeg" || ps[1].DownloadURL != ps[1].FallbackURL {
		t.Fatalf("downloads %q, %q", ps[0].DownloadURL, ps[1].DownloadURL)
	}
}

// A video stays a video, its page /video/.
func TestVideosVideoNotAlbum(t *testing.T) {
	var list []aweme
	if err := json.Unmarshal([]byte(`[{"aweme_id":"6","aweme_type":0,"video":{"play_addr":{"url_list":["https://x/aweme/v1/play/?6"]}}}]`), &list); err != nil {
		t.Fatal(err)
	}
	vs := videos(list)
	if len(vs) != 1 || vs[0].IsAlbum() || vs[0].PlayURL == "" || !strings.HasSuffix(vs[0].PageURL(), "/video/6") {
		t.Fatalf("got %+v", vs)
	}
}

// Video reads a 图文 post as it reads a video, rather than finding nothing to play.
func TestVideoDetailAlbum(t *testing.T) {
	c, _ := fakeDouyin(func(r *http.Request) string {
		return `{"status_code":0,"aweme_detail":{"aweme_id":"7","aweme_type":68,"images":[` + albumImage("h", 1080, 1440, "") + `],
			"music":{"title":"m","play_url":{"url_list":["https://x/m.mp3"]}}}}`
	})
	v, err := c.Video("7")
	if err != nil || !v.IsAlbum() || v.Album.MusicURL != "https://x/m.mp3" || v.AwemeType != 68 {
		t.Fatalf("got %+v, %v", v, err)
	}
}

// Saving and watching tell Douyin the item's aweme_type: 68 for a 图文 post.
func TestWritesPassAwemeType(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	w := &fakeWeb{replies: []string{reply(`{"status_code":0}`)}}
	c := &Client{}
	c.SetWeb(w)
	if err := c.SetSaved("7", 68, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Watched("7", "u1", 68); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSaved("8", 0, false); err != nil {
		t.Fatal(err)
	}
	var collect, stats []url.Values
	for _, js := range w.scripts {
		for _, path := range []string{"/aweme/v1/web/aweme/collect/", "/aweme/v2/web/aweme/stats/"} {
			if !strings.Contains(js, path) {
				continue
			}
			q, err := scriptQuery(js)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			if path == "/aweme/v2/web/aweme/stats/" {
				stats = append(stats, q)
			} else {
				collect = append(collect, q)
			}
		}
	}
	if len(collect) != 2 || collect[0].Get("aweme_type") != "68" || collect[0].Get("aweme_id") != "7" || collect[1].Get("aweme_type") != "0" {
		t.Fatalf("collect: %v", collect)
	}
	if len(stats) != 1 || stats[0].Get("aweme_type") != "68" || stats[0].Get("item_id") != "7" {
		t.Fatalf("stats: %v", stats)
	}
}

// scriptQuery finds the form body or query a write script sends: the one
// string of its JSON arguments that parses as one with aweme_type.
func scriptQuery(js string) (url.Values, error) {
	for _, part := range strings.Split(js, `"`) {
		part = strings.ReplaceAll(part, `\u0026`, "&")
		if q, err := url.ParseQuery(part); err == nil && q.Has("aweme_type") {
			return q, nil
		}
	}
	return nil, errors.New("no aweme_type in the script")
}
