package ig

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"douyin/internal/netproxy"
)

const (
	igAppID     = "936619743392459"
	igASBDID    = "359341"
	igHomeURL   = "https://www.instagram.com/"
	igUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36"
	// templateTTL bounds how long a captured GraphQL request is replayed; the
	// page's doc_id and tokens belong to the session that captured them.
	templateTTL = 10 * time.Minute
	csrfTTL     = 10 * time.Minute
)

// Client reads Instagram through a signed-in WebView page.
type Client struct {
	cfg      Config
	web      Web
	resolver *netproxy.Resolver
	media    *http.Client

	mu          sync.Mutex
	tmpl        *gqlTemplate
	csrf        string
	csrfExpires time.Time
	claim       string
	ajax        string
	lsd         string
	ds          string
	likeTpl     *gqlMutation
	unlikeTpl   *gqlMutation
	saveTpl     *gqlMutation
	unsaveTpl   *gqlMutation
	postsTpl    *gqlMutation
	captureMu   sync.Mutex
}

// gqlMutation is one of Instagram's own GraphQL requests, copied as a template
// so the client can send the same call for another post.
type gqlMutation struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

// sniffEntry is one API request the page made, as the app's page recorder saw
// it (see igSniffJS in the app).
type sniffEntry struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Status  int               `json:"status"`
	CT      string            `json:"ct"`
	Body    string            `json:"body"`
	Headers map[string]string `json:"headers"`
}

// webAnswer is what one in-page fetch returned.
type webAnswer struct {
	Status int    `json:"status"`
	URL    string `json:"url"`
	CT     string `json:"ct"`
	Text   string `json:"text"`
}

// gqlTemplate is a captured timeline GraphQL request, replayed with a new
// cursor so MyInstagram pages like the page itself would.
type gqlTemplate struct {
	URL     string
	Headers map[string]string
	Params  url.Values
	At      time.Time
}

// New makes a client; SetWeb supplies the signed-in page.
func New(cfg Config) *Client {
	c := &Client{cfg: cfg, resolver: &netproxy.Resolver{}}
	_ = c.resolver.Set(cfg.ProxyURL)
	c.media = &http.Client{Transport: netproxy.NewTransport(c.resolver.Proxy)}
	return c
}

// SetWeb points the client at the signed-in page.
func (c *Client) SetWeb(w Web) { c.web = w }

// ResetTemplate forgets the captured timeline request, so the next feed reads
// the page's latest one: an answer that came back empty may belong to a
// request the page made before its timeline settled.
func (c *Client) ResetTemplate() {
	c.mu.Lock()
	c.tmpl = nil
	c.mu.Unlock()
}

// SetProxy updates the proxy used to fetch media, "" for auto-detection.
func (c *Client) SetProxy(raw string) error {
	if err := c.resolver.Set(raw); err != nil {
		return err
	}
	c.media.CloseIdleConnections()
	return nil
}

// validateIGRequestURL ensures credential-bearing in-page fetches only target
// Instagram's own origin (either a root-relative path or https://*.instagram.com).
func validateIGRequestURL(rawURL string) (string, error) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return "", ErrUnavailable
	}
	if strings.HasPrefix(s, "/") {
		if strings.HasPrefix(s, "//") || strings.ContainsAny(s, "\r\n") {
			return "", ErrUnavailable
		}
		return s, nil
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return "", ErrUnavailable
	}
	host := strings.ToLower(u.Hostname())
	if host != "instagram.com" && !strings.HasSuffix(host, ".instagram.com") {
		return "", ErrUnavailable
	}
	return u.String(), nil
}

// validateMediaURL rejects non-HTTP(S) schemes and loopback/private/link-local
// literal hosts before fetching remote cover/avatar images.
func validateMediaURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ErrNotFound
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return ErrNotFound
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ErrNotFound
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return ErrNotFound
		}
	}
	return nil
}

// jsJSON serializes v as a JavaScript-safe JSON literal (unlike strconv.Quote,
// it handles non-BMP Unicode/emoji without invalid \U escapes and escapes U+2028/U+2029).
func jsJSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// MediaHeaders are what Instagram's CDN wants for a video or cover URL.
func (c *Client) MediaHeaders() map[string]string {
	return map[string]string{
		"User-Agent": igUserAgent,
		"Referer":    igHomeURL,
		"Accept":     "*/*",
	}
}

// MediaClient is the HTTP client media requests go through (with the proxy).
func (c *Client) MediaClient() *http.Client { return c.media }

// Image downloads a cover or avatar with Instagram's media headers.
func (c *Client) Image(ctx context.Context, rawURL string) ([]byte, error) {
	if rawURL == "" {
		return nil, ErrNotFound
	}
	if err := validateMediaURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range c.MediaHeaders() {
		req.Header.Set(k, v)
	}
	resp, err := c.media.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errStatus(resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 12<<20))
}

// Session reports whether the hidden page is signed in.
func (c *Client) Session(ctx context.Context) (Session, error) {
	raw, err := c.cookieEval(ctx)
	if err != nil {
		return Session{}, err
	}
	return Session{LoggedIn: raw.DSUserID != "", UserID: raw.DSUserID}, nil
}

type pageCookies struct {
	CSRF     string `json:"csrf"`
	DSUserID string `json:"ds"`
	Claim    string `json:"claim"`
	AJAX     string `json:"ajax"`
	LSD      string `json:"lsd"`
}

// cookieEval reads the page's own cookies (the ones the session was made in).
func (c *Client) cookieEval(ctx context.Context) (pageCookies, error) {
	// The page wrapper stringifies what this returns: return the object, not
	// its JSON, which would be stringified twice.
	js := `const ck = (n) => { const m = document.cookie.match(new RegExp("(?:^|; )" + n + "=([^;]*)")); return m ? decodeURIComponent(m[1]) : ""; };
const html = document.documentElement ? document.documentElement.innerHTML : "";
const rh = html.match(/"rollout_hash":"([^"]+)"/);
const lsd = (html.match(/"lsd":"([^"]+)"/) || html.match(/"LSD",\[\],\{"token":"([^"]+)"\}/) || [])[1] || "";
return {csrf: ck("csrftoken"), ds: ck("ds_user_id"), claim: ck("www-claim-v2"), ajax: rh ? rh[1] : "", lsd: lsd};`
	raw, err := c.web.Eval(ctx, js)
	if err != nil {
		return pageCookies{}, err
	}
	var out pageCookies
	if err := json.Unmarshal(raw, &out); err != nil {
		return pageCookies{}, err
	}
	c.mu.Lock()
	if out.CSRF != "" {
		c.csrf, c.csrfExpires = out.CSRF, time.Now().Add(csrfTTL)
	}
	if out.Claim != "" {
		c.claim = out.Claim
	}
	if out.AJAX != "" {
		c.ajax = out.AJAX
	}
	if out.LSD != "" {
		c.lsd = out.LSD
	}
	if out.DSUserID != "" {
		c.ds = out.DSUserID
	}
	c.mu.Unlock()
	return out, nil
}

// csrfToken returns the page's csrftoken, cached briefly.
func (c *Client) csrfToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.csrf != "" && time.Now().Before(c.csrfExpires) {
		tok := c.csrf
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()
	cs, err := c.cookieEval(ctx)
	if err != nil {
		return "", err
	}
	if cs.DSUserID == "" {
		return "", ErrNeedLogin
	}
	return cs.CSRF, nil
}

// restHeaders are what Instagram's /api/v1/ endpoints expect from the web app.
// It starts from the headers of the page's own timeline request, which are
// the session's real ones, and fills in what it could not capture.
func (c *Client) restHeaders(ctx context.Context) (map[string]string, error) {
	tok, err := c.csrfToken(ctx)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	tmpl := c.tmpl
	claim, ajax, lsd := c.claim, c.ajax, c.lsd
	c.mu.Unlock()
	if claim == "" || ajax == "" || lsd == "" {
		if cs, err := c.cookieEval(ctx); err == nil {
			if claim == "" {
				claim = cs.Claim
			}
			if ajax == "" {
				ajax = cs.AJAX
			}
			if lsd == "" {
				lsd = cs.LSD
			}
		}
	}
	h := map[string]string{}
	session := ""
	if tmpl != nil {
		for k, v := range tmpl.Headers {
			// The form body and the query name are this request's, not ours.
			switch strings.ToLower(k) {
			case "content-length", "content-type", "x-csrftoken", "x-fb-friendly-name":
				continue
			}
			h[k] = v
		}
		// Instagram's newer web requests carry the page's session id and touch
		// points; without them /api/v1 answers the signed-out 404 page.
		if q := tmpl.Params; q != nil {
			session = q.Get("__s")
		}
	}
	have := make(map[string]bool, len(h))
	for k := range h {
		have[strings.ToLower(k)] = true
	}
	set := func(k, v string) {
		if v != "" && !have[strings.ToLower(k)] {
			h[k] = v
		}
	}
	set("X-IG-App-ID", igAppID)
	set("X-ASBD-ID", igASBDID)
	set("X-IG-WWW-Claim", claim)
	set("X-Requested-With", "XMLHttpRequest")
	set("X-Instagram-AJAX", ajax)
	set("X-FB-LSD", lsd)
	set("X-Web-Session-ID", session)
	set("X-IG-Max-Touch-Points", "0")
	h["X-CSRFToken"] = tok
	h["Content-Type"] = "application/x-www-form-urlencoded"
	return h, nil
}

// Feed returns a page of the timeline's posts, starting at cursor.
func (c *Client) Feed(ctx context.Context, cursor string, count int) (Page, error) {
	if c.web == nil {
		return Page{}, ErrNoFeed
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		tmpl, err := c.template(ctx)
		if err != nil {
			return Page{}, err
		}
		body, err := tmpl.bodyFor(cursor, count)
		if err != nil {
			return Page{}, err
		}
		headers := make(map[string]string, len(tmpl.Headers))
		for k, v := range tmpl.Headers {
			if strings.EqualFold(k, "content-length") {
				continue
			}
			headers[k] = v
		}
		ans, err := c.call(ctx, tmpl.URL, "POST", headers, body)
		if err != nil {
			lastErr = err
			// A request captured before the page moved replays into a page,
			// not the timeline: read the page's latest one and try again.
			if attempt == 0 && (errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotFound)) {
				c.ResetTemplate()
				continue
			}
			return Page{}, err
		}
		return parseTimeline([]byte(ans.Text))
	}
	return Page{}, lastErr
}

// Comments returns a page of comments for mediaID.
func (c *Client) Comments(ctx context.Context, mediaID, cursor string) (CommentPage, error) {
	if c.web == nil {
		return CommentPage{}, ErrNoFeed
	}
	path := "/api/v1/media/" + url.PathEscape(mediaID) + "/comments/?can_support_threading=true&permalink_enabled=false"
	if cursor != "" {
		path += "&max_id=" + url.QueryEscape(cursor)
	}
	headers, err := c.restHeaders(ctx)
	if err != nil {
		return CommentPage{}, err
	}
	ans, err := c.call(ctx, path, "GET", headers, "")
	if err != nil {
		return CommentPage{}, err
	}
	return parseComments([]byte(ans.Text))
}

// SetLiked likes or unlikes a post through Instagram's Relay mutation, falling
// back to the web REST endpoint when the mutation module is not loaded.
// token is the post's tracking token, which the mutation expects when known.
func (c *Client) SetLiked(ctx context.Context, mediaID, token string, on bool) error {
	if c.web == nil {
		return ErrNeedLogin
	}
	if err := c.captureMutations(ctx); err != nil && errors.Is(err, ErrNeedLogin) {
		return err
	}
	c.mu.Lock()
	tpl := c.likeTpl
	if !on {
		tpl = c.unlikeTpl
	}
	c.mu.Unlock()
	if tpl != nil {
		err := c.runMutation(ctx, tpl, mediaID, token)
		if err == nil || errors.Is(err, ErrNeedLogin) {
			return err
		}
	}
	id := url.PathEscape(mediaID)
	return c.webAction(ctx,
		"/api/v1/web/likes/"+id+"/"+onOff(on, "like", "unlike")+"/",
		"/api/v1/media/"+id+"/"+onOff(on, "like", "unlike")+"/")
}

// SetSaved saves or unsaves a post through Instagram's Relay mutation, falling
// back to the web REST endpoint when the mutation module is not loaded.
func (c *Client) SetSaved(ctx context.Context, mediaID, token string, on bool) error {
	if c.web == nil {
		return ErrNeedLogin
	}
	if err := c.captureMutations(ctx); err != nil && errors.Is(err, ErrNeedLogin) {
		return err
	}
	c.mu.Lock()
	tpl := c.saveTpl
	if !on {
		tpl = c.unsaveTpl
	}
	c.mu.Unlock()
	if tpl != nil {
		err := c.runMutation(ctx, tpl, mediaID, token)
		if err == nil || errors.Is(err, ErrNeedLogin) {
			return err
		}
	}
	id := url.PathEscape(mediaID)
	return c.webAction(ctx,
		"/api/v1/web/save/"+id+"/"+onOff(on, "save", "unsave")+"/",
		"/api/v1/media/"+id+"/"+onOff(on, "save", "unsave")+"/")
}

// userID is the signed-in account's id.
func (c *Client) userID(ctx context.Context) (string, error) {
	c.mu.Lock()
	ds := c.ds
	c.mu.Unlock()
	if ds != "" {
		return ds, nil
	}
	cs, err := c.cookieEval(ctx)
	if err != nil {
		return "", err
	}
	if cs.DSUserID == "" {
		return "", ErrNeedLogin
	}
	return cs.DSUserID, nil
}

// runMutation sends one of the captured mutations for mediaID.
func (c *Client) runMutation(ctx context.Context, tpl *gqlMutation, mediaID, token string) error {
	actor, err := c.userID(ctx)
	if err != nil {
		return err
	}
	input := map[string]any{
		"actor_id":           actor,
		"client_mutation_id": "1",
		"container_module":   "reels_tab",
		"media_id":           mediaID,
	}
	if token != "" {
		input["tracking_token"] = token
	}
	vars := map[string]any{
		"include_hidden_likes_string_variant": false,
		"input":                               input,
	}
	vb, err := json.Marshal(vars)
	if err != nil {
		return err
	}
	form, err := url.ParseQuery(tpl.Body)
	if err != nil {
		return ErrUnavailable
	}
	form.Set("variables", string(vb))
	headers := make(map[string]string, len(tpl.Headers)+2)
	for k, v := range tpl.Headers {
		headers[k] = v
	}
	headers["Content-Type"] = "application/x-www-form-urlencoded"
	if tok, err := c.csrfToken(ctx); err == nil {
		headers["X-CSRFToken"] = tok
	}
	path := tpl.URL
	if path == "" {
		path = "/api/graphql"
	}
	ans, err := c.call(ctx, path, "POST", headers, form.Encode())
	if err != nil {
		return err
	}
	return mutationResult(ans.Text)
}

// mutationResult reads a mutation's answer: data means it ran, errors do not.
func mutationResult(text string) error {
	var res struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		return ErrUnavailable
	}
	if len(res.Errors) > 0 {
		log.Printf("ig: mutation rejected: %s", res.Errors[0].Message)
		return ErrUnavailable
	}
	if len(res.Data) == 0 {
		return ErrUnavailable
	}
	return nil
}

// captureMutations resolves Instagram's like/save Relay mutation templates
// passively from sniffed requests or Meta's loaded Relay operation modules,
// without triggering synthetic clicks on the page.
func (c *Client) captureMutations(ctx context.Context) error {
	c.mu.Lock()
	ok := c.likeTpl != nil && c.unlikeTpl != nil && c.saveTpl != nil && c.unsaveTpl != nil
	c.mu.Unlock()
	if ok {
		return nil
	}
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	c.mu.Lock()
	ok = c.likeTpl != nil && c.unlikeTpl != nil && c.saveTpl != nil && c.unsaveTpl != nil
	hasTmpl := c.tmpl != nil
	c.mu.Unlock()
	if ok {
		return nil
	}
	if c.web == nil {
		return ErrNeedLogin
	}
	if !hasTmpl {
		if _, err := c.template(ctx); err != nil && errors.Is(err, ErrNeedLogin) {
			return err
		}
	}
	raw, err := c.web.Eval(ctx, captureMutationsJS)
	if err != nil {
		return err
	}
	var got map[string]gqlMutation
	if err := json.Unmarshal(raw, &got); err != nil {
		return ErrUnavailable
	}
	c.mu.Lock()
	for key, field := range map[string]**gqlMutation{
		"like":   &c.likeTpl,
		"unlike": &c.unlikeTpl,
		"save":   &c.saveTpl,
		"unsave": &c.unsaveTpl,
	} {
		if m, ok := got[key]; ok && m.Body != "" {
			u := m.URL
			if u == "" {
				u = "/graphql/query"
			}
			safeURL, err := validateIGRequestURL(u)
			if err != nil {
				continue
			}
			cp := m
			cp.URL = safeURL
			*field = &cp
		}
	}
	ok = c.likeTpl != nil && c.unlikeTpl != nil
	c.mu.Unlock()
	if !ok {
		return ErrUnavailable
	}
	return nil
}

// captureMutationsJS passively collects like/save Relay mutation templates from
// sniffed requests or Meta's module registry (`<Op>_instagramRelayOperation`)
// combined with the page's active GraphQL request envelope.
const captureMutationsJS = `const names = {
  "usePolarisLikeMediaXIGLikeMutation": "like",
  "usePolarisLikeMediaXIGUnlikeMutation": "unlike",
  "usePolarisSaveMediaXIGSaveMutation": "save",
  "usePolarisSaveMediaXIGUnsaveMutation": "unsave"
};
const sniff = window.__igSniff || [];
const out = {};
let base = null;
for (const e of sniff) {
  const body = String((e && e.body) || "");
  if (!body) continue;
  if (body.indexOf("doc_id=") >= 0 && (!base || body.indexOf("PolarisFeedTimelineRootV2Query") >= 0)) {
    base = e;
  }
  for (const op in names) {
    if (body.indexOf("fb_api_req_friendly_name=" + op) >= 0 && !out[names[op]]) {
      out[names[op]] = {url: e.url || "/graphql/query", headers: e.headers || {}, body: body};
    }
  }
}
const loadDocID = async (op) => {
  const req = typeof window.require === "function" ? window.require : null;
  if (!req) return "";
  const modName = op + "_instagramRelayOperation";
  try {
    const id = req(modName);
    if (typeof id === "string" && /^\d+$/.test(id)) return id;
  } catch (e) {}
  try {
    const gql = req(op + ".graphql");
    const id = gql && gql.params && gql.params.id;
    if (typeof id === "string" && /^\d+$/.test(id)) return id;
  } catch (e) {}
  try {
    const rd = req("requireDeferred");
    if (typeof rd === "function") {
      const def = rd(modName);
      const loader = def && (typeof def.__setRef === "function" ? def.__setRef("ig") : def);
      if (loader && typeof loader.load === "function") {
        const id = await Promise.race([loader.load(), new Promise(r => setTimeout(() => r(""), 2500))]);
        if (typeof id === "string" && /^\d+$/.test(id)) return id;
      }
    }
  } catch (e) {}
  return "";
};
if (base && base.body) {
  for (const op in names) {
    const key = names[op];
    if (out[key]) continue;
    const docID = await loadDocID(op);
    if (!docID) continue;
    const params = new URLSearchParams(String(base.body));
    params.set("fb_api_req_friendly_name", op);
    params.set("doc_id", docID);
    const headers = Object.assign({}, base.headers || {});
    for (const hk of Object.keys(headers)) {
      if (hk.toLowerCase() === "x-fb-friendly-name") delete headers[hk];
    }
    headers["X-FB-Friendly-Name"] = op;
    out[key] = {url: base.url || "/graphql/query", headers: headers, body: params.toString()};
  }
}
return out;`

// SetFollowed follows or unfollows an account.
func (c *Client) SetFollowed(ctx context.Context, userID string, on bool) error {
	id := url.PathEscape(userID)
	return c.webAction(ctx,
		"/api/v1/web/friendships/"+id+"/"+onOff(on, "follow", "unfollow")+"/",
		"/api/v1/friendships/"+onOff(on, "create", "destroy")+"/"+id+"/")
}

// webAction posts to the first of paths that Instagram still serves: the web
// endpoint first, the older one if the web path is gone.
func (c *Client) webAction(ctx context.Context, paths ...string) error {
	var firstErr error
	for _, path := range paths {
		err := c.writePost(ctx, path)
		if err == nil {
			return nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return firstErr
}

// Instagram's search and profile pages are asked for their own GraphQL
// answers, which the client then replays: the REST endpoints these used to be
// are gone from the web app.
const (
	searchPageURL      = "https://www.instagram.com/explore/search/keyword/?q="
	igSiteURL          = "https://www.instagram.com/"
	searchQueryName    = "PolarisKeywordSearchExplorePageRelayQuery"
	profileContentName = "PolarisProfilePageContentQuery"
	profilePostsName   = "PolarisProfilePostsQuery"
	searchSniffWait    = 30 * time.Second
	searchProfileWait  = 10 * time.Second
	profileSniffWait   = 35 * time.Second
)

// SearchKeyword searches accounts, posts and videos for query.
func (c *Client) SearchKeyword(ctx context.Context, query string) (Search, error) {
	if c.web == nil {
		return Search{}, ErrNeedLogin
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return Search{}, nil
	}
	for attempt := 0; attempt < 2; attempt++ {
		// The page is visited every time: the accounts come from the page it
		// draws, so the answer alone is not enough.
		if err := c.web.Navigate(ctx, searchPageURL+url.QueryEscape(q)); err != nil {
			return Search{}, err
		}
		if err := c.waitSniff(ctx, searchQueryName, searchSniffWait); err != nil {
			return Search{}, err
		}
		tpl, _ := c.mutationFrom(ctx, searchQueryName)
		if tpl == nil {
			return Search{}, ErrUnavailable
		}
		js, err := searchReplayJS(tpl, q)
		if err != nil {
			c.leave(ctx)
			return Search{}, err
		}
		raw, err := c.web.Eval(ctx, js)
		if err != nil {
			c.leave(ctx)
			return Search{}, err
		}
		out, err := parseSearch(raw)
		if err == nil {
			// The search answer leaves its accounts unit empty, so an exact
			// account is looked up by its own page instead.
			if looksLikeUsername(q) {
				if p, perr := c.profile(ctx, q, searchProfileWait); perr == nil && p.User.ID != "" {
					out.Users = []User{p.User}
				}
			}
			c.leave(ctx)
			return out, nil
		}
		// A doc_id belongs to the page that made it: a refused replay is
		// worth one fresh capture.
		if attempt == 1 {
			c.leave(ctx)
			return Search{}, err
		}
	}
	return Search{}, ErrUnavailable
}

// looksLikeUsername reports whether q could be an account name, which is when
// the search also looks the query up as an account of its own.
func looksLikeUsername(q string) bool {
	if q == "" || len(q) > 30 {
		return false
	}
	for _, r := range q {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_':
		default:
			return false
		}
	}
	return true
}

// UserProfile opens username's page and reads the account and its first posts.
func (c *Client) UserProfile(ctx context.Context, username string) (Profile, error) {
	return c.profile(ctx, username, profileSniffWait)
}

// profile reads username's page, waiting at most wait for its posts request.
func (c *Client) profile(ctx context.Context, username string, wait time.Duration) (Profile, error) {
	if c.web == nil {
		return Profile{}, ErrNeedLogin
	}
	name := strings.TrimSpace(strings.TrimPrefix(username, "@"))
	if !looksLikeUsername(name) || name == "." || name == ".." {
		return Profile{}, ErrNotFound
	}
	if err := c.web.Navigate(ctx, igSiteURL+url.PathEscape(name)+"/"); err != nil {
		return Profile{}, err
	}
	if err := c.waitSniff(ctx, profilePostsName, wait); err != nil {
		return Profile{}, err
	}
	// The posts request is kept, so the page's next posts come from one
	// replay with another cursor.
	if tpl, _ := c.mutationFrom(ctx, profilePostsName); tpl != nil {
		c.mu.Lock()
		c.postsTpl = tpl
		c.mu.Unlock()
	}
	raw, err := c.web.Eval(ctx, profileReplayJS)
	c.leave(ctx)
	if err != nil {
		return Profile{}, err
	}
	p, err := parseProfileAnswer(raw)
	return p, err
}

// ProfileMore returns the next page of the open account's posts, from the
// request the profile page made.
func (c *Client) ProfileMore(ctx context.Context, cursor string) (Page, error) {
	c.mu.Lock()
	tpl := c.postsTpl
	c.mu.Unlock()
	if tpl == nil {
		return Page{}, ErrUnavailable
	}
	js, err := postsMoreJS(tpl, cursor)
	if err != nil {
		return Page{}, err
	}
	raw, err := c.web.Eval(ctx, js)
	if err != nil {
		return Page{}, err
	}
	return parseProfilePosts(raw)
}

// mutationFrom copies one of the page's own requests as a template.
func (c *Client) mutationFrom(ctx context.Context, name string) (*gqlMutation, error) {
	if c.web == nil {
		return nil, ErrNeedLogin
	}
	quotedName, err := jsJSON(name)
	if err != nil {
		return nil, err
	}
	js := `const e = (window.__igSniff || []).filter(function (x) { return String(x.body || "").indexOf(` + quotedName + `) >= 0; }).pop();
if (!e) return null;
return {url: e.url || "/api/graphql", headers: e.headers || {}, body: String(e.body || "")};`
	raw, err := c.web.Eval(ctx, js)
	if err != nil {
		return nil, err
	}
	if len(raw) <= 4 || string(raw) == "null" {
		return nil, ErrNoFeed
	}
	var m gqlMutation
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m.Body == "" {
		return nil, ErrNoFeed
	}
	if m.URL == "" {
		m.URL = "/api/graphql"
	}
	safeURL, err := validateIGRequestURL(m.URL)
	if err != nil {
		return nil, err
	}
	m.URL = safeURL
	return &m, nil
}

// waitSniff waits for the page to have made the request whose body holds name.
func (c *Client) waitSniff(ctx context.Context, name string, d time.Duration) error {
	quotedName, err := jsJSON(name)
	if err != nil {
		return err
	}
	js := `return (window.__igSniff || []).filter(function (e) { return String(e.body || "").indexOf(` + quotedName + `) >= 0; }).length;`
	deadline := time.Now().Add(d)
	for {
		if raw, err := c.web.Eval(ctx, js); err == nil {
			var n int
			if json.Unmarshal(raw, &n) == nil && n > 0 {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return ErrUnavailable
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// leave takes the page back to Instagram's home, which asks for the timeline
// the feed replays, and forgets the request captured before the detour.
func (c *Client) leave(ctx context.Context) {
	_ = c.web.Navigate(ctx, igSiteURL)
	c.ResetTemplate()
}

// writePost posts an empty form to one of Instagram's web endpoints.
func (c *Client) writePost(ctx context.Context, path string) error {
	headers, err := c.restHeaders(ctx)
	if err != nil {
		return err
	}
	ans, err := c.call(ctx, path, "POST", headers, "")
	if err != nil {
		status := 0
		if ans != nil {
			status = ans.Status
		}
		log.Printf("ig: write %s -> %v status=%d", path, err, status)
	}
	if err != nil {
		return err
	}
	// A 200 can still say the action failed, as a post gone or a private one.
	var res struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(ans.Text), &res) == nil && res.Status == "fail" {
		log.Printf("ig: write %s -> fail %q", path, res.Message)
		return ErrUnavailable
	}
	return nil
}

// template returns a captured timeline request, waiting for the page to make
// one if needed.
func (c *Client) template(ctx context.Context) (*gqlTemplate, error) {
	c.mu.Lock()
	if c.tmpl != nil && time.Since(c.tmpl.At) < templateTTL {
		tmpl := c.tmpl
		c.mu.Unlock()
		return tmpl, nil
	}
	c.mu.Unlock()

	if err := c.web.Ready(ctx); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		tmpl, err := c.readTemplate(ctx)
		if err == nil && tmpl != nil {
			c.mu.Lock()
			c.tmpl = tmpl
			c.mu.Unlock()
			return tmpl, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrNoFeed
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// readTemplate asks the page for its latest timeline GraphQL request.
func (c *Client) readTemplate(ctx context.Context) (*gqlTemplate, error) {
	js := `const hit = (window.__igSniff || []).filter(function (e) {
  return e && e.body && String(e.body).indexOf("PolarisFeedTimelineRootV2Query") >= 0;
})[0] || null;
return hit;`
	raw, err := c.web.Eval(ctx, js)
	if err != nil {
		return nil, err
	}
	if len(raw) <= 4 || string(raw) == "null" {
		return nil, ErrNoFeed
	}
	var e sniffEntry
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, err
	}
	params, err := url.ParseQuery(e.Body)
	if err != nil || params.Get("doc_id") == "" || params.Get("variables") == "" {
		return nil, ErrNoFeed
	}
	if e.URL == "" {
		e.URL = "/graphql/query"
	}
	safeURL, err := validateIGRequestURL(e.URL)
	if err != nil {
		return nil, ErrNoFeed
	}
	e.URL = safeURL
	if e.Headers == nil {
		e.Headers = map[string]string{}
	}
	if _, ok := e.Headers["content-type"]; !ok {
		e.Headers["Content-Type"] = "application/x-www-form-urlencoded"
	}
	return &gqlTemplate{URL: e.URL, Headers: e.Headers, Params: params, At: time.Now()}, nil
}

// bodyFor rebuilds the captured request's form body for a cursor and count.
func (t *gqlTemplate) bodyFor(cursor string, count int) (string, error) {
	params := url.Values{}
	for k, v := range t.Params {
		params[k] = append([]string(nil), v...)
	}
	var vars map[string]any
	if err := json.Unmarshal([]byte(params.Get("variables")), &vars); err != nil {
		return "", err
	}
	if cursor == "" {
		vars["after"] = nil
	} else {
		vars["after"] = cursor
	}
	vars["before"] = nil
	if count <= 0 {
		count = 12
	}
	vars["first"] = count
	b, err := json.Marshal(vars)
	if err != nil {
		return "", err
	}
	params.Set("variables", string(b))
	return params.Encode(), nil
}

// call runs one fetch inside the signed-in page and classifies its answer.
func (c *Client) call(ctx context.Context, rawURL, method string, headers map[string]string, body string) (*webAnswer, error) {
	if c.web == nil {
		return nil, ErrNeedLogin
	}
	safeURL, err := validateIGRequestURL(rawURL)
	if err != nil {
		return nil, err
	}
	req := map[string]any{"url": safeURL, "method": method, "headers": headers, "body": body}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	js := `const a = ` + string(b) + `;
const r = await fetch(a.url, {method: a.method, headers: a.headers, credentials: "include", body: (a.body === "" ? undefined : a.body)});
const t = await r.text();
return {status: r.status, url: r.url, ct: (r.headers.get("content-type") || ""), text: t};`
	raw, err := c.web.Eval(ctx, js)
	if err != nil {
		return nil, err
	}
	var ans webAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		return nil, err
	}
	if ans.Status == http.StatusTooManyRequests {
		return &ans, ErrRateLimit
	}
	if ans.Status == http.StatusNotFound {
		return &ans, ErrNotFound
	}
	if strings.Contains(ans.URL, "/challenge/") {
		return &ans, ErrVerify
	}
	if isHTMLAnswer(ans) {
		if strings.Contains(ans.URL, "/accounts/login/") {
			return &ans, ErrNeedLogin
		}
		if strings.Contains(strings.ToLower(ans.Text), "challenge") {
			return &ans, ErrVerify
		}
		return &ans, ErrUnavailable
	}
	if ans.Status == http.StatusUnauthorized || ans.Status == http.StatusForbidden {
		return &ans, ErrNeedLogin
	}
	if ans.Status >= 400 {
		return &ans, ErrUnavailable
	}
	return &ans, nil
}

// isHTMLAnswer reports whether Instagram answered with a page instead of JSON.
func isHTMLAnswer(ans webAnswer) bool {
	ct := strings.ToLower(ans.CT)
	if strings.Contains(ct, "text/html") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(ans.Text), "<")
}

func onOff(on bool, yes, no string) string {
	if on {
		return yes
	}
	return no
}

// errStatus maps a non-2xx answer to the closest of the package's errors.
func errStatus(code int) error {
	switch code {
	case http.StatusTooManyRequests:
		return ErrRateLimit
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrNeedLogin
	case http.StatusNotFound:
		return ErrNotFound
	}
	return ErrNotFound
}

// igSlimJS is the page-side shape of one post and one account: the fields
// MyInstagram shows, kept small enough to cross the bridge.
const igSlimJS = `const slim = function (m) {
  if (!m) return null;
  var img = "";
  if (m.image_versions2 && m.image_versions2.candidates && m.image_versions2.candidates.length) img = m.image_versions2.candidates[0].url || "";
  var vid = "";
  if (m.video_versions && m.video_versions.length) {
    var best = m.video_versions[0];
    for (var i = 1; i < m.video_versions.length; i++) {
      if ((m.video_versions[i].width || 0) * (m.video_versions[i].height || 0) > (best.width || 0) * (best.height || 0)) best = m.video_versions[i];
    }
    vid = best.url || "";
  }
  var car = m.carousel_media || [];
  for (var j = 0; j < car.length; j++) {
    var c = car[j];
    if (!vid && c.video_versions && c.video_versions.length) vid = c.video_versions[0].url || "";
    if (!img && c.image_versions2 && c.image_versions2.candidates && c.image_versions2.candidates.length) img = c.image_versions2.candidates[0].url || "";
  }
  if (!img && m.image_versions2 && m.image_versions2.candidates && m.image_versions2.candidates.length) img = m.image_versions2.candidates[0].url || "";
  if (!img && m.display_url) img = m.display_url;
  var u = m.user || {};
  return {pk: String(m.pk || ""), id: String(m.id || ""), code: m.code || "",
    media_type: m.media_type || 0, taken_at: m.taken_at || 0,
    like_count: m.like_count || 0, comment_count: m.comment_count || 0, view_count: m.view_count || 0,
    caption: (m.caption && m.caption.text) || "", w: m.original_width || 0, h: m.original_height || 0,
    video: vid, image: img,
    user: u.username ? {id: String(u.id || u.pk || ""), username: u.username, full_name: u.full_name || "",
      avatar: u.profile_pic_url || "", verified: !!u.is_verified} : null};
};
const userOf = function (o) {
  if (!o) return null;
  var u = o.user || o;
  if (!u.username) return null;
  return {id: String(u.id || u.pk || ""), username: u.username, full_name: u.full_name || "",
    avatar: u.profile_pic_url || u.profile_pic_url_hd || "", verified: !!u.is_verified};
};
const collectUsers = function (o, out, seen) {
  if (!o || typeof o !== "object") return;
  if (Array.isArray(o)) { for (const v of o) collectUsers(v, out, seen); return; }
  var u = userOf(o);
  if (u) { if (!u.id) u.id = u.username; if (!seen[u.id]) { seen[u.id] = 1; out.push(u); } return; }
  for (const k in o) collectUsers(o[k], out, seen);
};`

// searchReplayJS asks the search query again with another keyword.
func searchReplayJS(tpl *gqlMutation, query string) (string, error) {
	safeURL := "/api/graphql"
	if tpl.URL != "" {
		u, err := validateIGRequestURL(tpl.URL)
		if err != nil {
			return "", err
		}
		safeURL = u
	}
	cp := *tpl
	cp.URL = safeURL
	b, err := jsJSON(cp)
	if err != nil {
		return "", err
	}
	q, err := jsJSON(query)
	if err != nil {
		return "", err
	}
	return `const tpl = ` + b + `;
const q = ` + q + `;
` + igSlimJS + `
try {
  const params = new URLSearchParams(tpl.body);
  const vars = JSON.parse(params.get("variables") || "{}");
  vars.query = q;
  params.set("variables", JSON.stringify(vars));
  const r = await fetch(tpl.url || "/api/graphql", {method: "POST", headers: tpl.headers, credentials: "include", body: params.toString()});
  const j = await r.json();
  if (j.errors && j.errors.length) return {error: String(j.errors[0].message || "errors")};
  const root = (j.data && j.data.xdt_fbsearch__top_serp_graphql) || {};
  const out = {users: [], posts: []};
  const seen = {};
  for (const ed of (root.edges || [])) {
    const n = ed.node || {};
    const t = String(n.__typename || "");
    if (t.indexOf("Media") >= 0) { for (const it of (n.items || [])) { const s = slim(it); if (s) out.posts.push(s); } continue; }
    collectUsers(n, out.users, seen);
  }
  return out;
} catch (e) { return {error: String(e)}; }`, nil
}

// profileReplayJS asks the account page's own two queries again, so their
// answers can be read whole (the page's copies are cut when recorded).
const profileReplayJS = `const pick = function (name) {
  return (window.__igSniff || []).filter(function (x) { return String(x.body || "").indexOf(name) >= 0; }).pop();
};
const safeURL = function (u) {
  u = String(u || "");
  if (u.charAt(0) === "/" && u.charAt(1) !== "/") return u;
  try {
    const p = new URL(u, location.origin);
    const h = p.hostname.toLowerCase();
    if (p.protocol === "https:" && (h === "instagram.com" || h.endsWith(".instagram.com"))) return p.toString();
  } catch (e) {}
  return "/api/graphql";
};
` + igSlimJS + `
const out = {user: null, items: [], cursor: "", more: false};
try {
  const pc = pick("PolarisProfilePageContentQuery");
  if (!pc) return {error: "profile request missing"};
  const r = await fetch(safeURL(pc.url), {method: "POST", headers: pc.headers, credentials: "include", body: pc.body});
  const j = await r.json();
  const u = j.data && j.data.user;
  if (u) out.user = {id: String(u.id || u.pk || ""), username: u.username || "", full_name: u.full_name || "",
    avatar: u.profile_pic_url || "", verified: !!u.is_verified,
    followers: u.follower_count || 0, following: u.following_count || 0, posts: u.media_count || 0,
    followed: !!(u.friendship_status && u.friendship_status.following)};
  const pp = pick("PolarisProfilePostsQuery");
  if (pp) out.posts = 1;
  if (pp) {
    const q = await fetch(safeURL(pp.url), {method: "POST", headers: pp.headers, credentials: "include", body: pp.body});
    const jj = await q.json();
    const d = jj.data || {};
    let conn = d.xdt_api__v1__feed__user_timeline_graphql_connection;
    if (!conn) { for (const k in d) { if (d[k] && d[k].edges) { conn = d[k]; break; } } }
    if (conn) {
      for (const e of (conn.edges || [])) { const s = slim(e.node); if (s) out.items.push(s); }
      const pi = conn.page_info || {};
      out.cursor = pi.end_cursor || "";
      out.more = !!pi.has_next_page;
    }
  }
  return out;
} catch (e) { return {error: String(e)}; }`

// postsMoreJS replays the profile's posts request after cursor.
func postsMoreJS(tpl *gqlMutation, cursor string) (string, error) {
	safeURL := "/api/graphql"
	if tpl.URL != "" {
		u, err := validateIGRequestURL(tpl.URL)
		if err != nil {
			return "", err
		}
		safeURL = u
	}
	cp := *tpl
	cp.URL = safeURL
	b, err := jsJSON(cp)
	if err != nil {
		return "", err
	}
	after, err := jsJSON(cursor)
	if err != nil {
		return "", err
	}
	return `const tpl = ` + b + `;
const after = ` + after + `;
` + igSlimJS + `
try {
  const params = new URLSearchParams(tpl.body);
  const vars = JSON.parse(params.get("variables") || "{}");
  vars.after = after;
  params.set("variables", JSON.stringify(vars));
  const r = await fetch(tpl.url || "/api/graphql", {method: "POST", headers: tpl.headers, credentials: "include", body: params.toString()});
  const j = await r.json();
  if (j.errors && j.errors.length) return {error: String(j.errors[0].message || "errors")};
  const d = j.data || {};
  let conn = d.xdt_api__v1__feed__user_timeline_graphql_connection;
  if (!conn) { for (const k in d) { if (d[k] && d[k].edges) { conn = d[k]; break; } } }
  const out = {items: [], cursor: "", more: false};
  if (conn) {
    for (const e of (conn.edges || [])) { const s = slim(e.node); if (s) out.items.push(s); }
    const pi = conn.page_info || {};
    out.cursor = pi.end_cursor || "";
    out.more = !!pi.has_next_page;
  }
  return out;
} catch (e) { return {error: String(e)}; }`, nil
}
