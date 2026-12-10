package ig

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubWeb struct {
	navigated []string
	evalCalls int
	evalResp  []byte
	evalErr   error
}

func (s *stubWeb) Ready(context.Context) error { return nil }
func (s *stubWeb) Eval(_ context.Context, _ string) ([]byte, error) {
	s.evalCalls++
	return s.evalResp, s.evalErr
}
func (s *stubWeb) Navigate(_ context.Context, u string) error {
	s.navigated = append(s.navigated, u)
	return nil
}

func TestValidateIGRequestURL(t *testing.T) {
	allowed := []string{
		"/api/graphql",
		"/graphql/query",
		"/api/v1/media/123/comments/",
		"https://instagram.com/graphql/query",
		"https://www.instagram.com/api/v1/feed/timeline/",
		"https://i.instagram.com/api/v1/users/1/info/",
	}
	for _, u := range allowed {
		if _, err := validateIGRequestURL(u); err != nil {
			t.Errorf("validateIGRequestURL(%q) = %v, want nil", u, err)
		}
	}
	blocked := []string{
		"",
		"//evil.example/api/graphql",
		"http://www.instagram.com/api/graphql",
		"https://evil.example/api/graphql",
		"https://notinstagram.com/api/graphql",
		"https://instagram.com.evil.example/api/graphql",
		"javascript:alert(1)",
		"/api/graphql\r\nX-Injected: 1",
	}
	for _, u := range blocked {
		if _, err := validateIGRequestURL(u); err == nil {
			t.Errorf("validateIGRequestURL(%q) = nil, want error", u)
		}
	}
}

func TestImageRejectsLocalAndNonHTTPSchemes(t *testing.T) {
	c := New(Config{})
	blocked := []string{
		"",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://localhost/cover.jpg",
		"http://127.0.0.1:8080/cover.jpg",
		"http://[::1]/cover.jpg",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal.jpg",
		"http://192.168.1.1/internal.jpg",
	}
	for _, u := range blocked {
		if _, err := c.Image(context.Background(), u); !errors.Is(err, ErrNotFound) {
			t.Errorf("Image(%q) err = %v, want ErrNotFound", u, err)
		}
	}
}

func TestReplayJSUnicodeEncodingAndOriginGuard(t *testing.T) {
	tpl := &gqlMutation{
		URL:  "/api/graphql",
		Body: "variables=%7B%7D",
	}
	js, err := searchReplayJS(tpl, "cats 🐱 \"quote\"\u2028line")
	if err != nil {
		t.Fatalf("searchReplayJS error: %v", err)
	}
	if strings.Contains(js, `\U`) {
		t.Fatalf("searchReplayJS emitted Go \\U escape invalid in JS: %s", js)
	}
	if !strings.Contains(js, `const q = "cats 🐱 \"quote\"\u2028line";`) {
		t.Fatalf("unexpected encoded query literal in JS: %s", js)
	}

	badTpl := &gqlMutation{URL: "https://evil.example/api/graphql", Body: "variables=%7B%7D"}
	if _, err := searchReplayJS(badTpl, "nasa"); err == nil {
		t.Fatal("searchReplayJS allowed cross-origin template URL")
	}
	if _, err := postsMoreJS(badTpl, "CUR"); err == nil {
		t.Fatal("postsMoreJS allowed cross-origin template URL")
	}
}

func TestUserProfileRejectsInvalidUsernames(t *testing.T) {
	w := &stubWeb{}
	c := New(Config{})
	c.SetWeb(w)

	for _, bad := range []string{"", " ", ".", "..", "accounts/logout", "alice?x=1", "bad user"} {
		if _, err := c.UserProfile(context.Background(), bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("UserProfile(%q) err = %v, want ErrNotFound", bad, err)
		}
	}
	if len(w.navigated) != 0 {
		t.Fatalf("invalid usernames should not navigate WebView, got %v", w.navigated)
	}
}

func TestClientCallRejectsCrossOriginURL(t *testing.T) {
	w := &stubWeb{}
	c := New(Config{})
	c.SetWeb(w)

	if _, err := c.call(context.Background(), "https://evil.example/api/v1/test", "GET", nil, ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("call cross-origin err = %v, want ErrUnavailable", err)
	}
	if w.evalCalls != 0 {
		t.Fatalf("cross-origin call executed Eval %d times, want 0", w.evalCalls)
	}
}
