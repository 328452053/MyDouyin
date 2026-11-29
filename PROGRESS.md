# PROGRESS

## MyYouTube 已知局限（2026-11-30）

- **直播每 30 到 35 秒会被拒一次**（`StreamProtectionStatus=3`），重铸 PoToken 救不回来，要重新载入 `/watch` 才行，验证状态也一直停在 `prot=2`。现在的做法是直播被拒就直接重载，约 1.5 秒恢复，靠播放器缓冲盖住。根因没查清，可能是直播的 PoToken 绑定方式和点播不同。重铸太勤会让 YouTube 不再发 integrityToken（实测每 35 秒 3 次就会触发），所以别给直播加定时重铸。
- **Windows 不支持 YouTube 直播**：MPEG-TS 桥接是按点播的 sidx 时间轴切分的，直播会明确提示改用浏览器打开（`media.ErrSABRLiveUnsupported`）。
- **「直播」标签不能无限翻页**：直播话题墙刷完就停（约 60 条），因为直播的相关推荐大多不是直播，不适合接相关视频续页。
