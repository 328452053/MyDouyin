# PROGRESS

## MyYouTube 已知局限（2026-11-30）

- **点播只能播开头约 63 秒，往后（播过去或拖过去）都被拒**（2026-11-30 实测，`DY_YT_CHECK=KWGhxyu5osA DY_YT_PLAY=100`）：前三个 SABR 请求 `prot=2`，到 `player_time=62994` 起每个请求都是 `prot=3`，一段不给；拖到 45 秒能播，拖到 15:19 不行。这和下面直播被拒是同一个根：YouTube 不认可我们隐藏 WKWebView 里的 BotGuard 证明，只给约一分钟试看。已排除：PoToken 绑定换成 visitorData（yt-dlp 指南写明 web GVS 绑视频 ID，原写法对）、如实上报 `time_since_last_seek`、`prot=2` 时重铸（第二次 GenerateIT 直接返回空 integrityToken）、改用 `android_vr` 客户端（本机出口 IP 被要求登录）。下一步可试：播放数据改从 InnerTube `/player` 取（googlevideo 示例的做法，现在取自 watch 页 HTML），以及对照 BgUtils 检查 BotGuard 运行环境。参考 LuanRT/googlevideo#52 与 PR #54。
- **起播有 4 到 24 秒是 YouTube 强制的前贴片等待**：非 Premium 账号的匿名播放流，第一个 SABR 请求带回 SNACKBAR（67 号分片）、类型 5 的上下文和等长的 backoff，网页上这段时间在放广告。账号 `shouldShowPremiumLogo:false`，TV 客户端 `/player` 返回 UNPLAYABLE，换不了身份。不要试图绕过；现在这段等待一次等完，不再因 20 秒总期限打不开。
- **直播每 30 到 35 秒会被拒一次**（`StreamProtectionStatus=3`），重铸 PoToken 救不回来，要重新载入 `/watch` 才行，验证状态也一直停在 `prot=2`。现在的做法是直播被拒就直接重载，约 1.5 秒恢复，靠播放器缓冲盖住。根因没查清，可能是直播的 PoToken 绑定方式和点播不同。重铸太勤会让 YouTube 不再发 integrityToken（实测每 35 秒 3 次就会触发），所以别给直播加定时重铸。
- **Windows 不支持 YouTube 直播**：MPEG-TS 桥接是按点播的 sidx 时间轴切分的，直播会明确提示改用浏览器打开（`media.ErrSABRLiveUnsupported`）。
- **「直播」标签不能无限翻页**：直播话题墙刷完就停（约 60 条），因为直播的相关推荐大多不是直播，不适合接相关视频续页。
