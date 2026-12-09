package ig

import (
	"encoding/json"
	"strings"
)

// apiID is an Instagram id, which its endpoints send as a number or a string.
type apiID string

func (id *apiID) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" {
		*id = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*id = apiID(v)
		return nil
	}
	*id = apiID(s)
	return nil
}

// apiUser is Instagram's user object.
type apiUser struct {
	PK            apiID  `json:"pk"`
	Username      string `json:"username"`
	FullName      string `json:"full_name"`
	ProfilePicURL string `json:"profile_pic_url"`
	IsVerified    bool   `json:"is_verified"`
}

type apiVideo struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}

type apiImage struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	URL    string `json:"url"`
}

// apiMedia is one post as the timeline returns it.
type apiMedia struct {
	PK            apiID      `json:"pk"`
	ID            apiID      `json:"id"`
	Code          string     `json:"code"`
	MediaType     int        `json:"media_type"`
	ProductType   string     `json:"product_type"`
	VideoVersions []apiVideo `json:"video_versions"`
	ImageVersions struct {
		Candidates []apiImage `json:"candidates"`
	} `json:"image_versions2"`
	User    apiUser `json:"user"`
	Caption *struct {
		Text string `json:"text"`
	} `json:"caption"`
	LikeCount      int        `json:"like_count"`
	CommentCount   int        `json:"comment_count"`
	PlayCount      int        `json:"play_count"`
	TakenAt        int64      `json:"taken_at"`
	VideoDuration  float64    `json:"video_duration"`
	HasLiked       bool       `json:"has_liked"`
	HasViewerSaved bool       `json:"has_viewer_saved"`
	TrackingToken  string     `json:"tracking_token"`
	CarouselMedia  []apiMedia `json:"carousel_media"`
}

// timelineResponse is the feed query's envelope.
type timelineResponse struct {
	Data map[string]json.RawMessage `json:"data"`
}

type timelineConnection struct {
	Edges []struct {
		Node struct {
			Media        *apiMedia `json:"media"`
			ExploreStory *struct {
				Media *apiMedia `json:"media"`
			} `json:"explore_story"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo struct {
		EndCursor   string `json:"end_cursor"`
		HasNextPage bool   `json:"has_next_page"`
	} `json:"page_info"`
}

// parseTimeline turns the feed query's answer into video posts.
func parseTimeline(raw []byte) (Page, error) {
	var top timelineResponse
	if err := json.Unmarshal(raw, &top); err != nil {
		return Page{}, err
	}
	var conn timelineConnection
	found := false
	for key, body := range top.Data {
		if strings.Contains(key, "timeline") && strings.Contains(key, "connection") {
			if err := json.Unmarshal(body, &conn); err == nil {
				found = true
				break
			}
		}
	}
	if !found {
		return Page{}, ErrNoFeed
	}
	out := Page{Cursor: conn.PageInfo.EndCursor, More: conn.PageInfo.HasNextPage}
	for _, edge := range conn.Edges {
		m := edge.Node.Media
		if m == nil && edge.Node.ExploreStory != nil {
			m = edge.Node.ExploreStory.Media
		}
		if m == nil {
			continue
		}
		if reel, ok := m.reel(); ok {
			out.Items = append(out.Items, reel)
		}
	}
	return out, nil
}

// reel converts one post to a playable Reel, as a video or a photo.
func (m *apiMedia) reel() (Reel, bool) {
	video, width, height := pickVideo(m.VideoVersions)
	duration := m.VideoDuration
	image, imgW, imgH := pickImageSize(m.ImageVersions.Candidates)
	if video == "" {
		for i := range m.CarouselMedia {
			child := &m.CarouselMedia[i]
			if v, w, h := pickVideo(child.VideoVersions); v != "" {
				video, width, height = v, w, h
				duration = child.VideoDuration
				break
			}
		}
	}
	if image == "" {
		for i := range m.CarouselMedia {
			child := &m.CarouselMedia[i]
			if u, w, h := pickImageSize(child.ImageVersions.Candidates); u != "" {
				image, imgW, imgH = u, w, h
				break
			}
		}
	}
	if video == "" && image == "" {
		return Reel{}, false
	}
	if video == "" {
		// A photo post: it shows its still, and has no stream or length.
		width, height = imgW, imgH
	}
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 1920
	}
	caption := ""
	if m.Caption != nil {
		caption = m.Caption.Text
	}
	id := string(m.PK)
	if id == "" {
		id = string(m.ID)
	}
	return Reel{
		ID:           id,
		Code:         m.Code,
		VideoURL:     video,
		ImageURL:     image,
		CoverURL:     image,
		Width:        width,
		Height:       height,
		Duration:     duration,
		Caption:      caption,
		LikeCount:    m.LikeCount,
		CommentCount: m.CommentCount,
		PlayCount:    m.PlayCount,
		Liked:        m.HasLiked,
		Saved:        m.HasViewerSaved,
		Token:        m.TrackingToken,
		TakenAt:      m.TakenAt,
		Author: Author{
			ID:       string(m.User.PK),
			Username: m.User.Username,
			FullName: m.User.FullName,
			Avatar:   m.User.ProfilePicURL,
			Verified: m.User.IsVerified,
		},
	}, true
}

// pickVideo returns the largest progressive video and its size.
func pickVideo(list []apiVideo) (string, int, int) {
	best, width, height := "", 0, 0
	for _, v := range list {
		if v.URL == "" {
			continue
		}
		if v.Width*v.Height > width*height {
			best, width, height = v.URL, v.Width, v.Height
		}
	}
	return best, width, height
}

// pickImage returns the largest still.
func pickImage(list []apiImage) string {
	u, _, _ := pickImageSize(list)
	return u
}

// pickImageSize returns the largest still and its size.
func pickImageSize(list []apiImage) (string, int, int) {
	best, width, height, area := "", 0, 0, 0
	for _, im := range list {
		if im.URL == "" {
			continue
		}
		if im.Width*im.Height > area {
			best, width, height, area = im.URL, im.Width, im.Height, im.Width*im.Height
		}
	}
	return best, width, height
}

// commentsResponse is /api/v1/media/{id}/comments/.
type commentsResponse struct {
	Comments []struct {
		PK               apiID   `json:"pk"`
		Text             string  `json:"text"`
		CreatedAt        int64   `json:"created_at"`
		CommentLikeCount int     `json:"comment_like_count"`
		User             apiUser `json:"user"`
	} `json:"comments"`
	NextMaxID string `json:"next_max_id"`
	HasMore   bool   `json:"has_more_comments"`
}

// parseComments turns the comments endpoint's answer into comments.
func parseComments(raw []byte) (CommentPage, error) {
	var resp commentsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return CommentPage{}, err
	}
	out := CommentPage{Cursor: resp.NextMaxID, More: resp.HasMore}
	for _, c := range resp.Comments {
		out.Items = append(out.Items, Comment{
			ID:        string(c.PK),
			Text:      c.Text,
			CreatedAt: c.CreatedAt,
			Likes:     c.CommentLikeCount,
			User: Author{
				ID:       string(c.User.PK),
				Username: c.User.Username,
				FullName: c.User.FullName,
				Avatar:   c.User.ProfilePicURL,
				Verified: c.User.IsVerified,
			},
		})
	}
	return out, nil
}

// serpUser is an account as the search answer carries it.
type serpUser struct {
	ID       apiID  `json:"id"`
	Username string `json:"username"`
	FullName string `json:"full_name"`
	Avatar   string `json:"avatar"`
	Verified bool   `json:"verified"`
}

// serpItem is one post as the search and profile answers carry it.
type serpItem struct {
	PK           apiID     `json:"pk"`
	ID           apiID     `json:"id"`
	Code         string    `json:"code"`
	MediaType    int       `json:"media_type"`
	TakenAt      int64     `json:"taken_at"`
	LikeCount    int       `json:"like_count"`
	CommentCount int       `json:"comment_count"`
	ViewCount    int       `json:"view_count"`
	Caption      string    `json:"caption"`
	Width        int       `json:"w"`
	Height       int       `json:"h"`
	Video        string    `json:"video"`
	Image        string    `json:"image"`
	User         *serpUser `json:"user"`
}

// reel converts one search or profile post to a playable Reel.
func (m *serpItem) reel() (Reel, bool) {
	id := string(m.PK)
	if id == "" {
		id = string(m.ID)
	}
	if id == "" || (m.Video == "" && m.Image == "") {
		return Reel{}, false
	}
	width, height := m.Width, m.Height
	if width <= 0 {
		width = 1080
	}
	if height <= 0 {
		height = 1920
	}
	r := Reel{
		ID:           id,
		Code:         m.Code,
		VideoURL:     m.Video,
		ImageURL:     m.Image,
		CoverURL:     m.Image,
		Width:        width,
		Height:       height,
		Caption:      m.Caption,
		LikeCount:    m.LikeCount,
		CommentCount: m.CommentCount,
		PlayCount:    m.ViewCount,
		TakenAt:      m.TakenAt,
	}
	if m.User != nil {
		r.Author = Author{
			ID:       string(m.User.ID),
			Username: m.User.Username,
			FullName: m.User.FullName,
			Avatar:   m.User.Avatar,
			Verified: m.User.Verified,
		}
	}
	return r, true
}

// serpAnswer is the search page's answer, as the page shaped it.
type serpAnswer struct {
	Error string     `json:"error"`
	Users []serpUser `json:"users"`
	Posts []serpItem `json:"posts"`
}

// usersFromSerp turns the page's account summaries into Users.
func usersFromSerp(list []serpUser) []User {
	out := make([]User, 0, len(list))
	for _, u := range list {
		if u.ID == "" && u.Username == "" {
			continue
		}
		out = append(out, User{
			ID:       string(u.ID),
			Username: u.Username,
			FullName: u.FullName,
			Avatar:   u.Avatar,
			Verified: u.Verified,
		})
	}
	return out
}

// parseSearch turns the search answer into accounts and posts.
func parseSearch(raw []byte) (Search, error) {
	var ans serpAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return Search{}, err
	}
	if ans.Error != "" {
		return Search{}, ErrUnavailable
	}
	out := Search{Users: usersFromSerp(ans.Users)}
	for i := range ans.Posts {
		if r, ok := ans.Posts[i].reel(); ok {
			out.Posts = append(out.Posts, r)
		}
	}
	return out, nil
}

// profileAnswer is the account page's answer, as the page shaped it.
type profileAnswer struct {
	Error string `json:"error"`
	User  *struct {
		ID        apiID  `json:"id"`
		Username  string `json:"username"`
		FullName  string `json:"full_name"`
		Avatar    string `json:"avatar"`
		Verified  bool   `json:"verified"`
		Followers int    `json:"followers"`
		Following int    `json:"following"`
		Posts     int    `json:"posts"`
		Followed  bool   `json:"followed"`
	} `json:"user"`
	Items  []serpItem `json:"items"`
	Cursor string     `json:"cursor"`
	More   bool       `json:"more"`
}

// parseProfileAnswer turns an account page's answer into a profile.
func parseProfileAnswer(raw []byte) (Profile, error) {
	var ans profileAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return Profile{}, err
	}
	if ans.Error != "" {
		return Profile{}, ErrUnavailable
	}
	if ans.User == nil {
		return Profile{}, ErrNotFound
	}
	out := Profile{
		User: User{
			ID:       string(ans.User.ID),
			Username: ans.User.Username,
			FullName: ans.User.FullName,
			Avatar:   ans.User.Avatar,
			Verified: ans.User.Verified,
			Followed: ans.User.Followed,
		},
		Posts:     ans.User.Posts,
		Followers: ans.User.Followers,
		Following: ans.User.Following,
		Cursor:    ans.Cursor,
		More:      ans.More,
	}
	for i := range ans.Items {
		if r, ok := ans.Items[i].reel(); ok {
			out.Items = append(out.Items, r)
		}
	}
	return out, nil
}

// parseProfilePosts turns another page of an account's posts into posts.
func parseProfilePosts(raw []byte) (Page, error) {
	var ans struct {
		Error  string     `json:"error"`
		Items  []serpItem `json:"items"`
		Cursor string     `json:"cursor"`
		More   bool       `json:"more"`
	}
	if err := json.Unmarshal(raw, &ans); err != nil {
		return Page{}, err
	}
	if ans.Error != "" {
		return Page{}, ErrUnavailable
	}
	out := Page{Cursor: ans.Cursor, More: ans.More}
	for i := range ans.Items {
		if r, ok := ans.Items[i].reel(); ok {
			out.Items = append(out.Items, r)
		}
	}
	return out, nil
}
