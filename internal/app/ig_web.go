package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	igsvc "douyin/internal/ig"
)

const (
	igHomeURL     = "https://www.instagram.com/reels/"
	igLoginURL    = "https://www.instagram.com/accounts/login/"
	igWebIdleInIG = 5 * time.Minute
	igWebIdleAway = 15 * time.Second
)

// igSniffJS runs before Instagram's own scripts in every document and records
// fetches and XHRs to Instagram's APIs, with the headers and bodies the page
// used. MyInstagram replays them from the same origin.
const igSniffJS = `(function () {
  if (window.__igSniffInstalled) return;
  window.__igSniffInstalled = true;
  var cap = 400, maxText = 400000;
  window.__igSniff = window.__igSniff || [];
  function interesting(u) {
    u = String(u || "");
    var same = (u.charAt(0) === "/" && u.charAt(1) !== "/");
    if (!same) {
      try {
        var parsed = new URL(u, location.origin);
        var h = parsed.hostname.toLowerCase();
        same = parsed.protocol === "https:" && (h === "instagram.com" || h.endsWith(".instagram.com"));
      } catch (e) { return false; }
    }
    if (!same) return false;
    return u.indexOf("/graphql/query") >= 0 || u.indexOf("/api/v1/") >= 0 || u.indexOf("/api/graphql") >= 0;
  }
  function normHeaders(h) {
    var out = {};
    try {
      if (!h) return out;
      if (typeof h.forEach === "function") { h.forEach(function (v, k) { out[k] = v; }); return out; }
      if (Array.isArray(h)) { h.forEach(function (p) { if (p && p.length === 2) out[p[0]] = p[1]; }); return out; }
      for (var k in h) { if (Object.prototype.hasOwnProperty.call(h, k)) out[k] = String(h[k]); }
    } catch (e) {}
    return out;
  }
  function record(o) {
    if (window.__igSniff.length >= cap) window.__igSniff.shift();
    window.__igSniff.push(o);
  }
  var of = window.fetch;
  if (of) {
    window.fetch = function (input, init) {
      var url = "", method = "GET", headers = {}, body = "";
      try {
        if (typeof input === "string") { url = input; }
        else if (input && input.url) { url = input.url; method = input.method || method; headers = normHeaders(input.headers); }
        if (init) {
          if (init.method) method = init.method;
          if (init.headers) headers = normHeaders(init.headers);
          if (typeof init.body === "string") body = init.body;
        }
        method = String(method || "GET").toUpperCase();
      } catch (e) {}
      var p = of.apply(this, arguments);
      if (interesting(url)) {
        p.then(function (r) {
          try {
            var ct = (r.headers && r.headers.get && r.headers.get("content-type")) || "";
            var base = { url: url, method: method, status: r.status, ct: ct,
                         body: body.slice(0, 4000), headers: headers, len: 0, text: "" };
            var ctLower = String(ct).toLowerCase();
            // Instagram's GraphQL answers come back as text/javascript, so the
            // URL decides too: a query's JSON is what the client replays.
            if (ctLower.indexOf("json") >= 0 || ctLower.indexOf("javascript") >= 0 || url.indexOf("/graphql") >= 0) {
              r.clone().text().then(function (t) {
                base.len = t.length;
                base.text = t.slice(0, maxText);
                record(base);
              }).catch(function () { record(base); });
            } else { record(base); }
          } catch (e) {}
        }).catch(function (e) {
          record({ url: url, method: method, status: 0, body: body.slice(0, 4000), headers: headers, error: String(e) });
        });
      }
      return p;
    };
  }
  var xo = XMLHttpRequest.prototype.open, xs = XMLHttpRequest.prototype.send;
  XMLHttpRequest.prototype.open = function (m, u) {
    this.__ig = { method: String(m || "GET").toUpperCase(), url: String(u || ""), headers: {} };
    return xo.apply(this, arguments);
  };
  XMLHttpRequest.prototype.setRequestHeader = (function (orig) {
    return function (k, v) {
      try { if (this.__ig) this.__ig.headers[k] = v; } catch (e) {}
      return orig.apply(this, arguments);
    };
  })(XMLHttpRequest.prototype.setRequestHeader);
  XMLHttpRequest.prototype.send = function (b) {
    var self = this, info = this.__ig;
    if (info && interesting(info.url)) {
      this.addEventListener("load", function () {
        try {
          var ct = self.getResponseHeader("content-type") || "";
          var text = "";
          var ctLower = String(ct).toLowerCase();
          if (ctLower.indexOf("json") >= 0 || ctLower.indexOf("javascript") >= 0 || info.url.indexOf("/graphql") >= 0) text = String(self.responseText || "").slice(0, maxText);
          record({ url: info.url, method: info.method, status: self.status, ct: ct,
                   body: (typeof b === "string" ? b : "").slice(0, 4000), headers: info.headers,
                   len: text.length, text: text });
        } catch (e) {}
      });
    }
    return xs.apply(this, arguments);
  };
})();`

// igWeb is MyInstagram's instagram.com page. It is never the interface: it
// keeps the sign-in and asks Instagram's own endpoints from inside the
// origin, so their bot checks see the browser that signed in. It shows only
// as the login overlay, and tears down when idle or when leaving MyInstagram.
type igWeb struct {
	a       *app
	v       *mygo.WebView
	idle    *time.Timer
	idleGen int
	busy    int
	closed  atomic.Bool
}

// ensure makes the page on the UI thread, loading Instagram's home.
func (w *igWeb) ensure() error {
	if w.closed.Load() {
		return errors.New("窗口已关闭")
	}
	defer w.touch()
	if w.v != nil {
		return nil
	}
	if w.a == nil || w.a.win == nil {
		return errors.New("窗口还没打开")
	}
	// The page is never on screen but must keep asking Instagram; a throttled
	// hidden page would leave the timeline waiting.
	opts := mygo.PageOptions{PreloadScript: igSniffJS, BackgroundThrottling: mygo.ThrottlingOff}
	if runtime.GOOS == "darwin" {
		opts.UserAgentSuffix = safariUA
	}
	v, err := w.a.win.NewWebView(mygo.WebViewOptions{URL: igHomeURL, Page: opts})
	if err != nil {
		return err
	}
	v.Page().SetAudioMuted(true)
	v.Page().SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if w.a.ig == nil || !w.a.ig.login || !allowIGPopup(req.URL) {
			return nil
		}
		width, height := req.Width, req.Height
		if width < 360 || width > 1200 {
			width = 520
		}
		if height < 420 || height > 1000 {
			height = 680
		}
		return &mygo.WindowOptions{Title: "Instagram", Width: width, Height: height, Page: opts}
	})
	w.v = v
	return nil
}

func (w *igWeb) idleTimeout() time.Duration {
	if w.a != nil && w.a.mode == modeInstagram {
		return igWebIdleInIG
	}
	return igWebIdleAway
}

func (w *igWeb) touch() {
	w.idleGen++
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if w.v == nil || w.closed.Load() || w.a == nil {
		return
	}
	gen := w.idleGen
	w.idle = time.AfterFunc(w.idleTimeout(), func() {
		w.a.post(func() { w.expire(gen) })
	})
}

func (w *igWeb) expire(gen int) {
	if gen != w.idleGen || w.v == nil {
		return
	}
	if w.busy > 0 || (w.a != nil && w.a.ig != nil && w.a.ig.login) {
		w.touch()
		return
	}
	w.destroy()
}

func (w *igWeb) warmIdle() bool {
	return w != nil && w.v != nil && !w.closed.Load() && w.busy == 0 && (w.a == nil || w.a.ig == nil || !w.a.ig.login)
}

func (w *igWeb) use() (func(), error) {
	if w.closed.Load() {
		return nil, errors.New("窗口已关闭")
	}
	var err error
	w.a.call(func() {
		if w.closed.Load() {
			err = errors.New("窗口已关闭")
			return
		}
		w.busy++
		w.touch()
	})
	if err != nil {
		return nil, err
	}
	return func() {
		if w.closed.Load() {
			return
		}
		w.a.call(func() {
			if w.busy > 0 {
				w.busy--
			}
			w.touch()
		})
	}, nil
}

func allowIGNavigation(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "instagram.com" || strings.HasSuffix(host, ".instagram.com")
}

// allowIGPopup permits Meta's and its sign-in partners' popups, so a login
// started in one completes inside the app.
func allowIGPopup(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range []string{
		"instagram.com",
		"facebook.com",
		"fbcdn.net",
		"google.com",
		"googleusercontent.com",
		"apple.com",
	} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// Load takes the page to u on the UI thread.
func (w *igWeb) Load(u string) error {
	if !allowIGNavigation(u) {
		return errors.New("invalid instagram url")
	}
	if err := w.ensure(); err != nil {
		return err
	}
	w.touch()
	return w.v.Page().LoadURL(u)
}

// Navigate takes the page to url, which the client does before reading the
// search and profile pages it asks for.
func (w *igWeb) Navigate(ctx context.Context, u string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !allowIGNavigation(u) {
		return errors.New("invalid instagram url")
	}
	done, err := w.use()
	if err != nil {
		return err
	}
	defer done()
	var loadErr error
	w.a.call(func() { loadErr = w.Load(u) })
	return loadErr
}

func (w *igWeb) evalPage(ctx context.Context, p *mygo.Page, js string) ([]byte, error) {
	v, err := p.EvalContext(ctx, "return JSON.stringify(await (async () => {\n"+js+"\n})())")
	if err != nil {
		return nil, err
	}
	s, _ := v.(string)
	if s == "" {
		return []byte("null"), nil
	}
	return []byte(s), nil
}

// Eval runs js in the page and returns its JSON result.
func (w *igWeb) Eval(ctx context.Context, js string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	done, err := w.use()
	if err != nil {
		return nil, err
	}
	defer done()
	var p *mygo.Page
	w.a.call(func() {
		if w.v != nil && !w.closed.Load() {
			w.touch()
			p = w.v.Page()
		}
	})
	if p == nil {
		return nil, errors.New("Instagram 页面还没打开")
	}
	return w.evalPage(ctx, p, js)
}

// Ready makes sure the page is signed in and has asked for its timeline.
// The client waits for that request before it replays one.
//
// The page is heavy and keeps loading videos and pictures long after its
// scripts run, so Ready watches for the timeline request itself rather than
// for document.readyState: a settled page is not needed, only one that asked.
func (w *igWeb) Ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done, err := w.use()
	if err != nil {
		return err
	}
	defer done()
	var p *mygo.Page
	var openErr error
	w.a.call(func() {
		openErr = w.ensure()
		if openErr == nil && w.v != nil {
			p = w.v.Page()
		}
	})
	if openErr != nil {
		return openErr
	}
	if p == nil {
		return errors.New("窗口还没打开")
	}
	reloadHome := func() {
		if w.closed.Load() {
			return
		}
		w.a.call(func() {
			if w.v != nil && !w.closed.Load() {
				_ = w.v.Page().LoadURL(igHomeURL)
			}
		})
	}
	// Let the document run for a moment before asking it anything: an Eval
	// during a navigation waits for the new document.
	if !sleepCtx(ctx, 5*time.Second) {
		return ctx.Err()
	}
	start := time.Now()
	reloaded := false
	sessionChecked := false
	loginChecked := false
	for {
		has := w.hasTemplateOn(ctx, p)
		elapsed := time.Since(start)
		if has {
			return nil
		}
		if !sessionChecked && elapsed > 8*time.Second {
			sessionChecked = true
			if loggedIn, err := w.loggedInOn(ctx, p); err == nil && !loggedIn {
				// The page can be the sign-in page it was left on, with a
				// session that would restore it from home: ask for home before
				// calling the session dead.
				reloaded = true
				reloadHome()
			}
		}
		if !reloaded && elapsed > 12*time.Second {
			// Opened at some other address: the home page asks for the
			// timeline, and that is the request the client replays.
			reloaded = true
			reloadHome()
		}
		if !loginChecked && elapsed > 22*time.Second {
			loginChecked = true
			if loggedIn, err := w.loggedInOn(ctx, p); err == nil && !loggedIn {
				return igsvc.ErrNeedLogin
			}
		}
		if elapsed > 45*time.Second {
			if loggedIn, err := w.loggedInOn(ctx, p); err == nil && !loggedIn {
				return igsvc.ErrNeedLogin
			}
			return nil // the client reports the missing feed
		}
		if !sleepCtx(ctx, 700*time.Millisecond) {
			return ctx.Err()
		}
	}
}

// sleepCtx waits d, or returns false once ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// loggedInOn reports whether p holds an Instagram session and is not
// showing its sign-in form. A stale ds_user_id cookie can outlive a signed-out
// session, and Instagram sends such a page to /accounts/login/.
func (w *igWeb) loggedInOn(ctx context.Context, p *mygo.Page) (bool, error) {
	raw, err := w.evalPage(ctx, p, `const ck = (n) => { const m = document.cookie.match(new RegExp("(?:^|; )" + n + "=([^;]*)")); return m ? decodeURIComponent(m[1]) : ""; };
return {ds: ck("ds_user_id") !== "", login: location.pathname.indexOf("/accounts/login") === 0};`)
	if err != nil {
		return false, err
	}
	var st struct {
		DS    bool `json:"ds"`
		Login bool `json:"login"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return false, err
	}
	return st.DS && !st.Login, nil
}

// hasTemplateOn reports whether p has asked for its timeline.
func (w *igWeb) hasTemplateOn(ctx context.Context, p *mygo.Page) bool {
	// A page still navigating can hold an Eval; don't let one hold the loop.
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	raw, err := w.evalPage(cctx, p, `return (window.__igSniff || []).some(function (e) {
  return e && String(e.body || "").indexOf("PolarisFeedTimelineRootV2Query") >= 0;
});`)
	if err != nil {
		return false
	}
	var found bool
	return json.Unmarshal(raw, &found) == nil && found
}

// Session reports the page's sign-in for the login overlay. A stale
// ds_user_id cookie on the sign-in page is not a session.
func (w *igWeb) Session(ctx context.Context) (igsvc.Session, error) {
	raw, err := w.Eval(ctx, `const ck = (n) => { const m = document.cookie.match(new RegExp("(?:^|; )" + n + "=([^;]*)")); return m ? decodeURIComponent(m[1]) : ""; };
const html = document.documentElement ? document.documentElement.innerHTML : "";
const rh = html.match(/"rollout_hash":"([^"]+)"/);
const lsd = (html.match(/"lsd":"([^"]+)"/) || [])[1] || "";
return {ds: ck("ds_user_id"), login: location.pathname.indexOf("/accounts/login") === 0, ajax: rh ? rh[1] : "", lsd: lsd};`)
	if err != nil {
		return igsvc.Session{}, err
	}
	var out struct {
		DS    string `json:"ds"`
		Login bool   `json:"login"`
		AJAX  string `json:"ajax"`
		LSD   string `json:"lsd"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return igsvc.Session{}, err
	}
	return igsvc.Session{LoggedIn: out.DS != "" && !out.Login, UserID: out.DS}, nil
}

// destroy releases the page so it can be lazily recreated later.
func (w *igWeb) destroy() {
	if w.v != nil {
		w.v.Destroy()
		w.v = nil
	}
	if w.a != nil && w.a.ig != nil && w.a.ig.svc != nil {
		w.a.ig.svc.ResetTemplate()
	}
	w.touch()
}

// close permanently shuts down the page on window close.
func (w *igWeb) close() {
	w.closed.Store(true)
	w.destroy()
}

// igOpenLogin shows Instagram's own login in the page, and puts the overlay
// away once a session exists.
func (a *app) igOpenLogin() {
	ig := a.ensureIG()
	if ig.login {
		return
	}
	ig.login = true
	// The page is about to leave the timeline: its captured request is not
	// this page's any more.
	ig.svc.ResetTemplate()
	if err := ig.web.Load(igLoginURL); err != nil {
		ig.login = false
		a.toast = "Instagram 登录页打不开：" + err.Error()
		return
	}
	a.igPollLogin(ig)
}

// igCloseLogin puts the login overlay away without signing in.
func (a *app) igCloseLogin() {
	if a.ig == nil {
		return
	}
	a.ig.login = false
	if a.ig.web != nil {
		a.ig.web.touch()
	}
}

// igPollLogin watches the login page for a session, then loads the timeline.
func (a *app) igPollLogin(ig *igApp) {
	if ig.loginBusy {
		return
	}
	ig.loginBusy = true
	baseCtx := ig.baseCtx()
	go func() {
		defer func() {
			if baseCtx.Err() == nil && !ig.web.closed.Load() {
				a.post(func() {
					ig.loginBusy = false
				})
			}
		}()
		deadline := time.Now().Add(5 * time.Minute)
		for time.Now().Before(deadline) {
			if !sleepCtx(baseCtx, 900*time.Millisecond) {
				return
			}
			if ig.web.closed.Load() {
				return
			}
			var open bool
			a.call(func() { open = ig.login && !ig.closed })
			if !open {
				return
			}
			ctx, cancel := context.WithTimeout(baseCtx, 6*time.Second)
			sess, err := ig.web.Session(ctx)
			cancel()
			if err == nil && sess.LoggedIn {
				a.post(func() {
					if ig.closed || a.ig != ig {
						return
					}
					ig.login = false
					ig.loaded = false
					// A request made before the sign-in no longer counts.
					ig.gen++
					ig.busy = false
					a.toast = "Instagram 已登录"
					// The sign-in page stays behind: take the page to the
					// timeline that the client replays, and drop the request
					// captured before the sign-in.
					_ = ig.web.Load(igHomeURL)
					ig.svc.ResetTemplate()
					a.igRefresh()
				})
				return
			}
		}
		if baseCtx.Err() == nil && !ig.web.closed.Load() {
			a.post(func() {
				if ig.login && !ig.closed {
					ig.login = false
					a.toast = "Instagram 登录超时，可再试一次"
				}
			})
		}
	}()
}
