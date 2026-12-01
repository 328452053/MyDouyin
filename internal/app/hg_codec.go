package app

import (
	"context"
	"fmt"
	"time"

	"douyin/internal/hg"
	"douyin/internal/media"
)

// hevcStoreURL opens the free "HEVC Video Extensions from Device Manufacturer"
// listing as the Store's compact install dialog.
const hevcStoreURL = "ms-windows-store://pdp/?ProductId=9N4WGH0Z6VHQ&mode=mini"

type hevcFixState int

const (
	hevcFixIdle hevcFixState = iota
	hevcFixInstalling
	hevcFixInstalled // the extension is present, so a decode failure now has another cause
	hevcFixFailed    // the Store page was opened for a manual install
)

type hevcFix struct {
	state   hevcFixState
	percent int
}

// installHEVC installs Microsoft's free HEVC Video Extension and calls
// onInstalled, the player's retry, once it is in place.
func (a *app) installHEVC(onInstalled func()) {
	if a.hevc.state == hevcFixInstalling {
		return
	}
	a.hevc = hevcFix{state: hevcFixInstalling}
	install := a.installHEVCExt
	if install == nil {
		install = media.InstallHEVC
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 11*time.Minute)
		defer cancel()
		_, err := install(ctx, func(pct int) {
			a.post(func() {
				if a.hevc.state == hevcFixInstalling {
					a.hevc.percent = pct
				}
			})
		})
		a.post(func() {
			switch {
			case err == nil:
				a.hevc = hevcFix{state: hevcFixInstalled}
				if onInstalled != nil {
					onInstalled()
				}
			default:
				a.hevc = hevcFix{state: hevcFixFailed}
				_ = openExternalBrowser(hevcStoreURL)
			}
		})
	}()
}

// hevcFixMessage words a missing-decoder error for where the install stands.
func (a *app) hevcFixMessage(info hg.ErrorInfo) string {
	switch a.hevc.state {
	case hevcFixInstalling:
		return fmt.Sprintf("正在从微软服务器下载并安装免费的 HEVC 视频扩展… %d%%", a.hevc.percent)
	case hevcFixInstalled:
		return "HEVC 视频扩展已经装好，但这集还是解不了。先重启 MyDouyin 再试；还不行的话，可能是显卡不支持 HEVC 硬件解码"
	case hevcFixFailed:
		return "自动安装没成功（多半是连不上微软的下载服务器），已打开微软商店。可以在商店点「获取」，或检查网络后再点「一键安装」"
	}
	return info.Message
}
