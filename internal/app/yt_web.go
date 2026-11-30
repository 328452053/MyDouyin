package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"douyin/internal/yt"
)

const (
	ytWebOriginURL = "https://www.youtube.com/robots.txt"
	ytWebIdle      = 3 * time.Minute
)

// ytWeb is an on-demand lightweight hidden WebView (WKWebView / WebView2) that
// executes two official YouTube JS workloads without bundling Node/Deno/yt-dlp:
//  1. BotGuard WebPO minter (12h integrityToken cached in page -> <2ms offline poToken minting)
//  2. player_es6 base.js URL signer (cached per jsUrl -> <1ms n-parameter solving)
//
// All HTTP fetches (watch HTML, base.js, BotGuard interpreter, WAA Create &
// GenerateIT) run in pure Go through yt.Service's netproxy so manual in-app
// proxy settings always work.
type ytWeb struct {
	a      *app
	v      *mygo.WebView
	idle   *time.Timer
	idleGen int
	busy   int
	closed bool

	opMu        sync.Mutex
	minterReady bool
	minterExp   time.Time
	loadedJSURL string

	// The latest watch page's BotGuard challenge and ytcfg, which every
	// attestation reuses: poTokens from a WaaCreate challenge are trusted for
	// about a minute of a video only.
	bgCh  *yt.BotGuardChallenge
	bgCfg string
}

func (w *ytWeb) open() error {
	if w.closed {
		return errors.New("窗口已关闭")
	}
	defer w.touch()
	if w.v != nil {
		return nil
	}
	if w.a == nil || w.a.win == nil {
		return errors.New("窗口还没打开")
	}
	pageOpts := mygo.PageOptions{}
	if runtime.GOOS == "darwin" {
		pageOpts.UserAgentSuffix = safariUA
	}
	v, err := w.a.win.NewWebView(mygo.WebViewOptions{
		URL:  ytWebOriginURL,
		Page: pageOpts,
	})
	if err != nil {
		return err
	}
	v.Page().SetAudioMuted(true)
	w.v = v
	w.minterReady = false
	w.minterExp = time.Time{}
	w.loadedJSURL = ""
	return nil
}

func (w *ytWeb) touch() {
	w.idleGen++
	if w.idle != nil {
		w.idle.Stop()
		w.idle = nil
	}
	if w.v == nil || w.closed {
		return
	}
	gen := w.idleGen
	w.idle = time.AfterFunc(ytWebIdle, func() {
		w.a.post(func() { w.expire(gen) })
	})
}

func (w *ytWeb) expire(gen int) {
	if gen != w.idleGen || w.v == nil {
		return
	}
	if w.busy > 0 {
		w.touch()
		return
	}
	w.destroy()
}

func (w *ytWeb) destroy() {
	if w.v != nil {
		w.v.Destroy()
		w.v = nil
	}
	w.minterReady = false
	w.minterExp = time.Time{}
	w.loadedJSURL = ""
	w.touch()
}

func (w *ytWeb) use() func() {
	w.a.call(func() { w.busy++; w.touch() })
	return func() {
		w.a.call(func() {
			w.busy--
			w.touch()
		})
	}
}

func (w *ytWeb) ensurePage(ctx context.Context) (*mygo.Page, error) {
	var p *mygo.Page
	var err error
	w.a.call(func() {
		if w.v == nil {
			err = w.open()
		}
		if err == nil {
			w.touch()
			p = w.v.Page()
		}
	})
	if err != nil {
		return nil, err
	}
	start := time.Now()
	for {
		// A new WebView's about:blank is already complete: wait for robots.txt
		// to commit, or the signer and BotGuard land in a window it replaces.
		st, evalErr := p.EvalContext(ctx, `return (location.origin === "https://www.youtube.com" && document.readyState === "complete") ? "ready" : "wait"`)
		if evalErr == nil && st == "ready" {
			return p, nil
		}
		if time.Since(start) > 4*time.Second {
			// Even if robots.txt is blocked without system proxy, a loaded JS context can still execute.
			if _, e2 := p.EvalContext(ctx, `return "ok"`); e2 == nil {
				return p, nil
			}
			return nil, errors.New("YouTube 后台签名环境初始化超时")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(80 * time.Millisecond):
		}
	}
}

// PrepareSABR solves the n-parameter on ws.ServerABRURL (if present) and mints
// a video-bound BotGuard WebPO token for ws.VideoID.
func (w *ytWeb) PrepareSABR(ctx context.Context, svc yt.Service, ws *yt.WatchSession) (solvedURL string, poToken []byte, err error) {
	if ws == nil || ws.ServerABRURL == "" {
		return "", nil, errors.New("缺少 SABR 流地址")
	}
	w.opMu.Lock()
	defer w.opMu.Unlock()
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return "", nil, err
	}

	solvedURL = ws.ServerABRURL
	if uObj, uerr := url.Parse(ws.ServerABRURL); uerr == nil {
		if origN := uObj.Query().Get("n"); origN != "" && ws.PlayerJSURL != "" {
			newN, serr := w.solveNLocked(ctx, p, svc, ws.PlayerJSURL, origN)
			if serr == nil && (newN == "" || newN == origN) {
				// Retry once with a fresh base.js compilation if the cached solver returned n unchanged.
				w.loadedJSURL = ""
				newN, serr = w.solveNLocked(ctx, p, svc, ws.PlayerJSURL, origN)
			}
			if serr != nil {
				return "", nil, fmt.Errorf("解析播放参数失败：%w", serr)
			}
			if newN != "" && newN != origN {
				q := uObj.Query()
				q.Set("n", newN)
				uObj.RawQuery = q.Encode()
				solvedURL = uObj.String()
			}
		}
	}

	if ws.BgChallenge != nil {
		w.bgCh, w.bgCfg = ws.BgChallenge, ws.YTCfgRaw
	}
	poToken, err = w.mintPoLocked(ctx, p, svc, ws.VideoID)
	if err != nil {
		return "", nil, fmt.Errorf("生成播放凭据失败：%w", err)
	}
	return solvedURL, poToken, nil
}

// ytPrewarm, on entering MyYouTube, gets playback signing ready before the
// first video asks for it (1.3 to 2.6 s of its opening, measured 2026-11-30).
func (a *app) ytPrewarm() {
	if a.win == nil || a.yt == nil || a.prepareYTSABR != nil {
		return
	}
	svc := a.yt.svc
	a.ytWeb.a = a
	a.ytWeb.open() // here on the UI thread, as a WebView must be
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := a.ytWeb.Prewarm(ctx, svc); err != nil {
			log.Printf("youtube: prewarm: %v", err)
		}
	}()
}

// Prewarm readies the n-parameter solver and the BotGuard minter from the home
// page, which the first video would otherwise wait on.
func (w *ytWeb) Prewarm(ctx context.Context, svc yt.Service) error {
	signing, err := svc.HomeSigning(ctx) // outside opMu: a video opened meanwhile goes ahead
	if err != nil {
		return err
	}
	w.opMu.Lock()
	defer w.opMu.Unlock()
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return err
	}
	if w.bgCh == nil && signing.BgChallenge != nil {
		w.bgCh, w.bgCfg = signing.BgChallenge, signing.YTCfgRaw
	}
	if w.loadedJSURL == "" && signing.PlayerJSURL != "" {
		if err := w.loadSignerLocked(ctx, p, svc, signing.PlayerJSURL); err != nil {
			return err
		}
	}
	if w.bgCh == nil { // WaaCreate's challenge would leave the first video a minute's tokens
		return errors.New("首页没有 BotGuard 验证题")
	}
	return w.attestLocked(ctx, p, svc)
}

// SolveN deciphers a SABR URL n-parameter using the cached player_es6 base.js
// signer (used if YouTube issues a SABR_REDIRECT with a fresh n challenge).
func (w *ytWeb) SolveN(ctx context.Context, svc yt.Service, jsURL, origN string) (string, error) {
	if origN == "" || jsURL == "" {
		return origN, nil
	}
	w.opMu.Lock()
	defer w.opMu.Unlock()
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return "", err
	}
	return w.solveNLocked(ctx, p, svc, jsURL, origN)
}

// MintPoToken mints a fresh content-bound poToken for videoID using the cached
// BotGuard minter (re-initializing automatically if expired).
func (w *ytWeb) MintPoToken(ctx context.Context, svc yt.Service, videoID string) ([]byte, error) {
	w.opMu.Lock()
	defer w.opMu.Unlock()
	defer w.use()()

	p, err := w.ensurePage(ctx)
	if err != nil {
		return nil, err
	}
	w.minterReady = false // force fresh mint when called as recovery callback
	return w.mintPoLocked(ctx, p, svc, videoID)
}

// attestLocked runs BotGuard for an integrity token, which mints poTokens
// for hours, unless the minter holds one still fresh.
func (w *ytWeb) attestLocked(ctx context.Context, p *mygo.Page, svc yt.Service) error {
	if w.minterReady && time.Now().Before(w.minterExp) {
		return nil
	}
	ch := w.bgCh
	if ch == nil {
		var err error
		ch, err = svc.WaaCreate(ctx)
		if err != nil {
			return err
		}
	}
	interpJS := ch.InterpreterJS
	if interpJS == "" && ch.InterpreterURL != "" {
		var err error
		interpJS, err = svc.FetchText(ctx, ch.InterpreterURL)
		if err != nil {
			return fmt.Errorf("下载 BotGuard 脚本失败：%w", err)
		}
	}
	if interpJS == "" {
		return errors.New("BotGuard 脚本为空")
	}

	cfgJSON := w.bgCfg
	if strings.TrimSpace(cfgJSON) == "" {
		cfgJSON = "{}"
	}
	initArgs, _ := json.Marshal(struct {
		InterpJS   string `json:"interpJS"`
		Program    string `json:"program"`
		GlobalName string `json:"globalName"`
		YTCfg      string `json:"ytCfg"`
	}{
		InterpJS:   interpJS,
		Program:    ch.Program,
		GlobalName: ch.GlobalName,
		YTCfg:      cfgJSON,
	})

	jsSnap := fmt.Sprintf(`return JSON.stringify(await (async () => {
		const args = %s;
		try { window.yt = { config_: JSON.parse(args.ytCfg) }; } catch {}
		if (!window[args.globalName]) {
			(0, eval)(args.interpJS);
		}
		const vm = window[args.globalName];
		if (!vm || typeof vm.a !== "function") throw new Error("BotGuard VM unavailable");
		let asyncSnap;
		const ready = new Promise((resolve) => {
			vm.a(args.program, (aSnap) => { asyncSnap = aSnap; resolve(); }, true, undefined, () => {}, [[], []], undefined, false, undefined);
		});
		await Promise.race([ready, new Promise((_, rej) => setTimeout(() => rej(new Error("BotGuard init timeout")), 6000))]);
		if (!asyncSnap) throw new Error("asyncSnapshotFunction missing");
		const signalOut = [];
		const bgResp = await new Promise((resolve, reject) => {
			const tm = setTimeout(() => reject(new Error("BotGuard snapshot timeout")), 6000);
			asyncSnap((r) => { clearTimeout(tm); resolve(r); }, [undefined, undefined, signalOut, undefined]);
		});
		window.__ytBgSignalOut = signalOut;
		return { ok: true, bgResp, ua: navigator.userAgent };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(initArgs))

	rawRes, err := p.EvalContext(ctx, jsSnap)
	if err != nil {
		return err
	}
	var snapRes struct {
		OK     bool   `json:"ok"`
		BGResp string `json:"bgResp"`
		UA     string `json:"ua"`
		Err    string `json:"err"`
	}
	if s, ok := rawRes.(string); !ok || json.Unmarshal([]byte(s), &snapRes) != nil || !snapRes.OK {
		return fmt.Errorf("BotGuard 快照失败：%s", snapRes.Err)
	}

	integrityTok, ttlSecs, err := svc.WaaGenerateIT(ctx, snapRes.BGResp, snapRes.UA)
	if err != nil {
		return err
	}
	itArg, _ := json.Marshal(integrityTok)
	jsMinter := fmt.Sprintf(`return JSON.stringify(await (async () => {
		const it = %s;
		const getMinter = window.__ytBgSignalOut && window.__ytBgSignalOut[0];
		if (typeof getMinter !== "function") throw new Error("WebPO getMinter missing");
		let b64 = it.replace(/-/g, "+").replace(/_/g, "/");
		while (b64.length %% 4) b64 += "=";
		const bin = atob(b64);
		const bytes = new Uint8Array(bin.length);
		for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
		const mintCb = await getMinter(bytes);
		if (typeof mintCb !== "function") throw new Error("mintCallback failed");
		window.__ytMintPo = async (binding) => {
			const out = await mintCb(new TextEncoder().encode(binding));
			let s = "";
			for (let i = 0; i < out.length; i++) s += String.fromCharCode(out[i]);
			return btoa(s).replace(/\+/g, "-").replace(/\//g, "_");
		};
		return { ok: true };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(itArg))

	rawM, err := p.EvalContext(ctx, jsMinter)
	if err != nil {
		return err
	}
	var mRes struct {
		OK  bool   `json:"ok"`
		Err string `json:"err"`
	}
	if s, ok := rawM.(string); !ok || json.Unmarshal([]byte(s), &mRes) != nil || !mRes.OK {
		return fmt.Errorf("WebPO Minter 初始化失败：%s", mRes.Err)
	}

	ttl := time.Duration(ttlSecs) * time.Second
	if ttl > 10*time.Minute {
		ttl -= 10 * time.Minute
	}
	w.minterReady = true
	w.minterExp = time.Now().Add(ttl)
	return nil
}

func (w *ytWeb) mintPoLocked(ctx context.Context, p *mygo.Page, svc yt.Service, videoID string) ([]byte, error) {
	if err := w.attestLocked(ctx, p, svc); err != nil {
		return nil, err
	}

	vidArg, _ := json.Marshal(videoID)
	jsMint := fmt.Sprintf(`return JSON.stringify(await (async () => {
		if (typeof window.__ytMintPo !== "function") throw new Error("minter not ready");
		const tok = await window.__ytMintPo(%s);
		return { ok: true, tok };
	})().catch(e => ({ ok: false, err: String(e && e.message || e) })))`, string(vidArg))

	rawTok, err := p.EvalContext(ctx, jsMint)
	if err != nil {
		w.minterReady = false
		return nil, err
	}
	var tokRes struct {
		OK  bool   `json:"ok"`
		Tok string `json:"tok"`
		Err string `json:"err"`
	}
	if s, ok := rawTok.(string); !ok || json.Unmarshal([]byte(s), &tokRes) != nil || !tokRes.OK || tokRes.Tok == "" {
		w.minterReady = false
		return nil, fmt.Errorf("铸造 poToken 失败：%s", tokRes.Err)
	}
	return decodeWebSafeB64(tokRes.Tok)
}

func decodeWebSafeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	return base64.StdEncoding.DecodeString(s)
}

var (
	ytReSignerMarker = regexp.MustCompile(`[;{]\s*[A-Za-z0-9_$]+\.[A-Za-z0-9_$]+\("alr","yes"\)`)
	ytReSignerHeader = regexp.MustCompile(`(?:function\s+([A-Za-z0-9_$]+)|(?:var\s+)?([A-Za-z0-9_$]+)\s*=\s*function)\s*\(`)
)

func findYTPlayerSignerName(code string) string {
	markers := ytReSignerMarker.FindAllStringIndex(code, -1)
	if len(markers) == 0 {
		return ""
	}
	for _, m := range markers {
		// Search a bounded window before the ("alr","yes") marker for its enclosing function.
		winStart := max(0, m[0]-4096)
		window := code[winStart:m[0]]
		locs := ytReSignerHeader.FindAllStringSubmatchIndex(window, -1)
		for i := len(locs) - 1; i >= 0; i-- {
			loc := locs[i]
			name := ""
			if loc[2] >= 0 {
				name = window[loc[2]:loc[3]]
			} else if loc[4] >= 0 {
				name = window[loc[4]:loc[5]]
			}
			if name == "" {
				continue
			}
			absStart := winStart + loc[0]
			if strings.HasSuffix(code[:absStart], "async ") {
				continue
			}
			openRel := strings.IndexByte(code[winStart+loc[1]-1:], '{')
			if openRel < 0 {
				continue
			}
			open := winStart + loc[1] - 1 + openRel
			end := matchJSBrace(code, open)
			if end >= m[1] {
				return name
			}
		}
	}
	return ""
}

func matchJSBrace(code string, open int) int {
	depth := 0
	var quote byte
	esc := false
	for i := open; i < len(code); i++ {
		c := code[i]
		if quote != 0 {
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func unwrapYTPlayerIIFE(code string) (string, error) {
	i := strings.Index(code, "(function(")
	if i < 0 {
		return "", errors.New("player IIFE not found")
	}
	open := strings.IndexByte(code[i:], '{')
	if open < 0 {
		return "", errors.New("player IIFE open brace not found")
	}
	open += i
	end := strings.LastIndex(code, "})(")
	if end <= open {
		return "", errors.New("player IIFE close not found")
	}
	body := strings.TrimSpace(code[open+1 : end])
	body = strings.TrimPrefix(body, "var window=this;")
	return body, nil
}

// loadSignerLocked compiles base.js at jsURL into the n-parameter solver,
// unless it is the one loaded.
func (w *ytWeb) loadSignerLocked(ctx context.Context, p *mygo.Page, svc yt.Service, jsURL string) error {
	if w.loadedJSURL == jsURL {
		return nil
	}
	code, err := svc.FetchText(ctx, jsURL)
	if err != nil {
		return fmt.Errorf("下载播放器脚本失败：%w", err)
	}
	signer := findYTPlayerSignerName(code)
	if signer == "" {
		return errors.New("未在 base.js 中定位到签名函数")
	}
	body, err := unwrapYTPlayerIIFE(code)
	if err != nil {
		return err
	}
	loaderArgs, _ := json.Marshal(struct {
		Body   string `json:"body"`
		Signer string `json:"signer"`
	}{Body: body, Signer: signer})

	jsLoad := fmt.Sprintf(`return JSON.stringify((() => {
		const args = %s;
		try {
			const sandboxFn = new Function(
				"var g = {}; var _yt_player = g;" +
				"var XMLHttpRequest = { prototype: {} };" +
				"var location = { hash:'', host:'www.youtube.com', hostname:'www.youtube.com', href:'https://www.youtube.com/watch?v=dQw4w9WgXcQ', origin:'https://www.youtube.com', pathname:'/watch', protocol:'https:', search:'?v=dQw4w9WgXcQ' };" +
				"var document = Object.create(null); var navigator = Object.create(null);" +
				"var window = globalThis; var self = globalThis;" +
				"try { " + args.body + " } catch (e) {}" +
				"var fn = " + args.signer + ";" +
				"return function(nVal) {" +
				"  var u = fn('https://youtube.com/watch?v=dQw4w9WgXcQ', 's', undefined);" +
				"  u.set('n', nVal);" +
				"  var proto = Object.getPrototypeOf(u);" +
				"  var keys = Object.keys(proto).concat(Object.getOwnPropertyNames(proto));" +
				"  for (var i = 0; i < keys.length; i++) {" +
				"    var k = keys[i];" +
				"    if (['constructor','set','get','clone'].indexOf(k) === -1) { u[k](); break; }" +
				"  }" +
				"  return u.get('n');" +
				"};"
			);
			window.__ytSolveN = sandboxFn();
			return { ok: typeof window.__ytSolveN === "function" };
		} catch (e) {
			return { ok: false, err: String(e && e.message || e) };
		}
	})())`, string(loaderArgs))

	raw, err := p.EvalContext(ctx, jsLoad)
	if err != nil {
		return err
	}
	var res struct {
		OK  bool   `json:"ok"`
		Err string `json:"err"`
	}
	if s, ok := raw.(string); !ok || json.Unmarshal([]byte(s), &res) != nil || !res.OK {
		return fmt.Errorf("编译 base.js 签名器失败：%s", res.Err)
	}
	w.loadedJSURL = jsURL
	return nil
}

func (w *ytWeb) solveNLocked(ctx context.Context, p *mygo.Page, svc yt.Service, jsURL, origN string) (string, error) {
	if err := w.loadSignerLocked(ctx, p, svc, jsURL); err != nil {
		return "", err
	}

	nArg, _ := json.Marshal(origN)
	jsCall := fmt.Sprintf(`return JSON.stringify((() => {
		try {
			if (typeof window.__ytSolveN !== "function") return { ok: false, err: "solver missing" };
			return { ok: true, n: String(window.__ytSolveN(%s) || "") };
		} catch (e) {
			return { ok: false, err: String(e && e.message || e) };
		}
	})())`, string(nArg))
	raw, err := p.EvalContext(ctx, jsCall)
	if err != nil {
		w.loadedJSURL = ""
		return "", err
	}
	var out struct {
		OK  bool   `json:"ok"`
		N   string `json:"n"`
		Err string `json:"err"`
	}
	if s, ok := raw.(string); !ok || json.Unmarshal([]byte(s), &out) != nil || !out.OK || out.N == "" {
		w.loadedJSURL = ""
		return "", fmt.Errorf("求解 n 参数失败：%s", out.Err)
	}
	return out.N, nil
}
