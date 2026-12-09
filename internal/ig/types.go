// Package ig reads Instagram's web app through a signed-in WebView page: the
// page itself asks Instagram's GraphQL and REST endpoints (same origin, its
// own browser identity), and this package replays and parses those answers
// for MyInstagram's native pages.
package ig

import (
	"context"
	"errors"
)

// ErrNeedLogin means the hidden page is not signed in (or was signed out).
var ErrNeedLogin = errors.New("instagram: 需要登录")

// ErrVerify means Instagram asks for a human check (a challenge page).
var ErrVerify = errors.New("instagram: 需要完成人机验证")

// ErrRateLimit means Instagram answered 429.
var ErrRateLimit = errors.New("instagram: 请求过于频繁")

// ErrNoFeed means the page has not requested its timeline yet.
var ErrNoFeed = errors.New("instagram: 还没拿到信息流")

// ErrNotFound means Instagram has no such post or comment.
var ErrNotFound = errors.New("instagram: 内容不存在")

// ErrUnavailable means Instagram answered an action with a page or an error
// instead of its JSON: the endpoint moved or the session is not allowed.
var ErrUnavailable = errors.New("instagram: 接口暂不可用")

// Config is MyInstagram's client configuration.
type Config struct {
	// ProfileDir holds nothing yet; kept for parity with the other modes.
	ProfileDir string
	// ProxyURL overrides the system proxy for media requests; "" auto-detects.
	ProxyURL string
}

// Web is the signed-in Instagram page MyInstagram asks, implemented by the
// app's hidden WebView.
type Web interface {
	// Ready makes sure a signed-in instagram.com page is loaded and has asked
	// for its timeline.
	Ready(ctx context.Context) error
	// Eval runs js in that page and returns its JSON result.
	Eval(ctx context.Context, js string) ([]byte, error)
	// Navigate takes the page to url, for the search and profile pages whose
	// answers the page itself asks for.
	Navigate(ctx context.Context, url string) error
}

// Author is an Instagram account.
type Author struct {
	ID       string
	Username string
	FullName string
	Avatar   string
	Verified bool
	Followed bool
}

// Reel is one post: a video (a Reel, or a carousel's first video) or a photo.
// VideoURL is empty for a photo, which shows ImageURL instead.
type Reel struct {
	ID           string
	Code         string
	VideoURL     string
	ImageURL     string
	CoverURL     string
	Width        int
	Height       int
	Duration     float64
	Caption      string
	LikeCount    int
	CommentCount int
	PlayCount    int
	Liked        bool
	Saved        bool
	Token        string // Instagram's tracking token, used by like and save
	Author       Author
	TakenAt      int64
}

// Page is a timeline page and its cursor.
type Page struct {
	Items  []Reel
	Cursor string
	More   bool
}

// User is an Instagram account as search finds it.
type User struct {
	ID       string
	Username string
	FullName string
	Avatar   string
	Verified bool
	Followed bool
}

// Search is what one keyword search found: accounts, and the posts and
// videos whose captions or tags match.
type Search struct {
	Users []User
	Posts []Reel
}

// Profile is an account and the first page of its posts.
type Profile struct {
	User      User
	Posts     int
	Followers int
	Following int
	Items     []Reel
	Cursor    string
	More      bool
}

// Comment is one comment under a post.
type Comment struct {
	ID        string
	Text      string
	CreatedAt int64
	Likes     int
	User      Author
}

// CommentPage is a page of comments and its cursor.
type CommentPage struct {
	Items  []Comment
	Cursor string
	More   bool
}

// Session is the hidden page's sign-in state.
type Session struct {
	LoggedIn bool
	UserID   string
}
