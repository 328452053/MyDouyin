package ig

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestParseTimelinePicksVideos(t *testing.T) {
	raw := `{
	  "data": {
	    "xdt_api__v1__feed__timeline__connection": {
	      "edges": [
	        {"node": {"media": {
	          "pk": "111", "code": "AAA", "media_type": 2, "taken_at": 1700000000,
	          "like_count": 12, "comment_count": 3,
	          "video_duration": 12.5,
	          "video_versions": [{"width": 640, "height": 1138, "url": "https://scontent.cdninstagram.com/v1/low.mp4"},
	                            {"width": 1080, "height": 1920, "url": "https://scontent.cdninstagram.com/v1/high.mp4"}],
	          "image_versions2": {"candidates": [{"width": 320, "height": 568, "url": "https://scontent.cdninstagram.com/v1/s.jpg"},
	                                             {"width": 1080, "height": 1920, "url": "https://scontent.cdninstagram.com/v1/l.jpg"}]},
	          "user": {"pk": "9", "username": "alice", "full_name": "Alice", "is_verified": true},
	          "caption": {"text": "hello"},
	          "has_liked": true
	        }}},
	        {"node": {"media": {"pk": "222", "media_type": 1,
	          "image_versions2": {"candidates": [{"width": 1080, "height": 1350, "url": "https://x/p.jpg"}]}}}},
	        {"node": {"explore_story": {"media": {
	          "pk": "333", "code": "CCC", "media_type": 2,
	          "video_versions": [{"width": 720, "height": 1280, "url": "https://scontent.cdninstagram.com/v1/story.mp4"}],
	          "image_versions2": {"candidates": [{"width": 720, "height": 1280, "url": "https://x/story.jpg"}]},
	          "user": {"pk": "10", "username": "bob"}
	        }}}},
	        {"node": {"media": {"pk": "444", "media_type": 8,
	          "carousel_media": [
	            {"media_type": 1, "image_versions2": {"candidates": [{"width": 640, "height": 800, "url": "https://x/c.jpg"}]}},
	            {"media_type": 2, "video_versions": [{"width": 720, "height": 1280, "url": "https://scontent.cdninstagram.com/v1/carousel.mp4"}], "video_duration": 7}
	          ],
	          "image_versions2": {"candidates": [{"width": 640, "height": 800, "url": "https://x/cover.jpg"}]},
	          "user": {"pk": "11", "username": "carol"}}}}
	      ],
	      "page_info": {"end_cursor": "CUR1", "has_next_page": true}
	    }
	  }
	}`
	page, err := parseTimeline([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 4 {
		t.Fatalf("items = %d, want 4 (photos kept)", len(page.Items))
	}
	first := page.Items[0]
	if first.ID != "111" || first.VideoURL != "https://scontent.cdninstagram.com/v1/high.mp4" {
		t.Fatalf("first = %+v", first)
	}
	if first.Width != 1080 || first.Height != 1920 || first.Duration != 12.5 {
		t.Fatalf("first size/duration = %dx%d %.1f", first.Width, first.Height, first.Duration)
	}
	if first.CoverURL != "https://scontent.cdninstagram.com/v1/l.jpg" {
		t.Fatalf("cover = %q", first.CoverURL)
	}
	if !first.Liked || first.Author.Username != "alice" || first.Caption != "hello" {
		t.Fatalf("meta = %+v", first)
	}
	if page.Cursor != "CUR1" || !page.More {
		t.Fatalf("cursor/more = %q/%v", page.Cursor, page.More)
	}
	photo := page.Items[1]
	if photo.ID != "222" || photo.VideoURL != "" || photo.ImageURL != "https://x/p.jpg" || photo.CoverURL != "https://x/p.jpg" {
		t.Fatalf("photo = %+v", photo)
	}
	if page.Items[2].ID != "333" {
		t.Fatalf("explore story id = %q", page.Items[2].ID)
	}
	carousel := page.Items[3]
	if carousel.VideoURL != "https://scontent.cdninstagram.com/v1/carousel.mp4" || carousel.Duration != 7 {
		t.Fatalf("carousel = %+v", carousel)
	}
}

func TestParseSearch(t *testing.T) {
	raw := `{"users":[{"id":"123","username":"alice","full_name":"Alice","avatar":"https://x/a.jpg","verified":true},
	  {"id":"456","username":"bob"}],
	  "posts":[
	    {"pk":"111","code":"AAA","media_type":2,"video":"https://x/v.mp4","image":"https://x/v.jpg",
	     "like_count":7,"comment_count":2,"view_count":99,"caption":"hello","w":1080,"h":1920,
	     "taken_at":1700000000,"user":{"id":"123","username":"alice","avatar":"https://x/a.jpg"}},
	    {"pk":"222","code":"BBB","media_type":1,"image":"https://x/p.jpg","w":1080,"h":1350,
	     "user":{"id":"123","username":"alice"}}]}`
	got, err := parseSearch([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Users) != 2 || got.Users[0].ID != "123" || !got.Users[0].Verified || got.Users[1].Username != "bob" {
		t.Fatalf("users = %+v", got.Users)
	}
	if len(got.Posts) != 2 {
		t.Fatalf("posts = %+v", got.Posts)
	}
	if got.Posts[0].VideoURL != "https://x/v.mp4" || got.Posts[0].LikeCount != 7 || got.Posts[0].PlayCount != 99 ||
		got.Posts[0].Caption != "hello" || got.Posts[0].Author.Username != "alice" {
		t.Fatalf("video = %+v", got.Posts[0])
	}
	if got.Posts[1].VideoURL != "" || got.Posts[1].ImageURL != "https://x/p.jpg" {
		t.Fatalf("photo = %+v", got.Posts[1])
	}
	if _, err := parseSearch([]byte(`{"error":"bad"}`)); err != ErrUnavailable {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestParseProfileAnswer(t *testing.T) {
	raw := `{"user":{"id":"9","username":"alice","full_name":"Alice","avatar":"https://x/a.jpg","verified":true,
	  "followers":12,"following":34,"posts":2,"followed":true},
	  "items":[{"pk":"111","code":"AAA","video":"https://x/v.mp4","image":"https://x/v.jpg","like_count":7,"caption":"hi"}],
	  "cursor":"CUR","more":true}`
	p, err := parseProfileAnswer([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if p.User.Username != "alice" || !p.User.Followed || p.Posts != 2 || p.Followers != 12 || p.Following != 34 ||
		!p.More || p.Cursor != "CUR" {
		t.Fatalf("profile = %+v", p)
	}
	if len(p.Items) != 1 || p.Items[0].VideoURL != "https://x/v.mp4" || p.Items[0].LikeCount != 7 {
		t.Fatalf("items = %+v", p.Items)
	}
	if _, err := parseProfileAnswer([]byte(`{"error":"bad"}`)); err != ErrUnavailable {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestParseProfilePosts(t *testing.T) {
	raw := `{"items":[{"pk":"111","image":"https://x/p.jpg"}],"cursor":"NEXT","more":true}`
	page, err := parseProfilePosts([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ImageURL != "https://x/p.jpg" || page.Cursor != "NEXT" || !page.More {
		t.Fatalf("page = %+v", page)
	}
}

func TestParseTimelineWithoutData(t *testing.T) {
	if _, err := parseTimeline([]byte(`{"data":{}}`)); err != ErrNoFeed {
		t.Fatalf("err = %v, want ErrNoFeed", err)
	}
}

func TestParseComments(t *testing.T) {
	raw := `{"comments":[{"pk":"1","text":"nice","created_at":1700000001,"comment_like_count":4,
	  "user":{"pk":"7","username":"dave","full_name":"Dave"}}],
	  "next_max_id":"NEXT","has_more_comments":true}`
	page, err := parseComments([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Text != "nice" || page.Items[0].Likes != 4 {
		t.Fatalf("items = %+v", page.Items)
	}
	if page.Cursor != "NEXT" || !page.More {
		t.Fatalf("cursor/more = %q/%v", page.Cursor, page.More)
	}
}

func TestParseCommentsWithNumericIDs(t *testing.T) {
	raw := `{"comments":[{"pk":123,"text":"nice","created_at":1700000001,
	  "user":{"pk":456,"username":"dave"}}]}`
	page, err := parseComments([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != "123" || page.Items[0].User.ID != "456" {
		t.Fatalf("items = %+v", page.Items)
	}
}

func TestTemplateBodyForRewritesCursor(t *testing.T) {
	vars, _ := json.Marshal(map[string]any{"after": nil, "before": nil, "first": 3, "data": map[string]any{"device_id": "abc"}})
	params := url.Values{}
	params.Set("doc_id", "29328421913490394")
	params.Set("variables", string(vars))
	tmpl := &gqlTemplate{Params: params}

	body, err := tmpl.bodyFor("CURSOR2", 12)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.ParseQuery(body)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Get("doc_id") != "29328421913490394" {
		t.Fatalf("doc_id lost: %q", parsed.Get("doc_id"))
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(parsed.Get("variables")), &got); err != nil {
		t.Fatal(err)
	}
	if got["after"] != "CURSOR2" || got["first"].(float64) != 12 {
		t.Fatalf("variables = %v", got)
	}
	if !strings.Contains(body, "Polaris") && !strings.Contains(parsed.Get("variables"), "device_id") {
		t.Fatalf("body lost data fields: %s", body)
	}
}
