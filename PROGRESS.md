# PROGRESS

## MyYouTube 已知局限（2026-11-30）

- **起播有 4 到 24 秒是 YouTube 强制的前贴片等待**：非 Premium 账号的匿名播放流，第一个 SABR 请求带回 SNACKBAR（67 号分片）、类型 5 的上下文和等长的 backoff，网页上这段时间在放广告。账号 `shouldShowPremiumLogo:false`，TV 客户端 `/player` 返回 UNPLAYABLE，换不了身份。不要试图绕过；现在这段等待一次等完，不再因 20 秒总期限打不开。
- **Windows 不支持 YouTube 直播**：MPEG-TS 桥接是按点播的 sidx 时间轴切分的，直播会明确提示改用浏览器打开（`media.ErrSABRLiveUnsupported`）。
- **「直播」标签不能无限翻页**：直播话题墙刷完就停（约 60 条），因为直播的相关推荐大多不是直播，不适合接相关视频续页。
- **「登录验证」只确认过 macOS 能打开 Google 登录页**：WKWebView（带 Safari UA）能打开并提交登录页，但会不会被判成「不安全的浏览器」得拿真账号才验得出；Windows 的 WebView2 没试过。被拒时只能换节点重试或「在浏览器打开」。TV 登录过不了这个机器人检查：TV `/player` 不管带不带 token 都回 UNPLAYABLE「需要重新加载页面」，WEB `/player` 拒收 TV token（HTTP 400）。
- **缓冲转圈只在用户跳转后出现**：`media.Live` 不报告缓冲状态，转圈靠「在播但位置停住」判断，只在点章节、进度条、方向键、播完重播之后看（`seekWait`）；正常播放中途卡顿不显示，因为界面不会为此一直重绘。
