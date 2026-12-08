package app

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"math"

	"github.com/egoist/mygo/ui"
)

// logo.png is the app icon's rounded square alone, without the room Apple's
// grid leaves around it, drawn from resources/icon.svg at 128 pixels.
//
//go:embed logo.png
var logoPNG []byte

// logo is the app's icon, at the top left beside its name.
var logo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(logoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// hongguo_logo.png is the MyHongguo rounded-square badge at 128 pixels.
//
//go:embed hongguo_logo.png
var hongguoLogoPNG []byte

// hongguoLogo is the MyHongguo mode icon, shown in the top-left brand switcher
// and MyHongguo views.
var hongguoLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(hongguoLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// tiktok_logo.png is the MyTikTok rounded-square badge at 128 pixels, drawn
// from resources/tiktok-icon.svg.
//
//go:embed tiktok_logo.png
var tiktokLogoPNG []byte

// tiktokLogo is the MyTikTok mode icon, shown in the top-left brand switcher
// and brand menu.
var tiktokLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(tiktokLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// bili_logo.png is the MyBili rounded-square badge at 128 pixels, drawn from
// resources/bilibili-icon.svg.
//
//go:embed bili_logo.png
var biliLogoPNG []byte

// biliLogo is the MyBili mode icon, shown in the top-left brand switcher and
// brand menu.
var biliLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(biliLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// youtube_logo.png is the MyYouTube rounded-square badge at 128 pixels, drawn
// from resources/youtube-icon.svg.
//
//go:embed youtube_logo.png
var youtubeLogoPNG []byte

// youtubeLogo is the MyYouTube mode icon, shown in the top-left brand switcher
// and brand menu.
var youtubeLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(youtubeLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// renren_logo.png is the MyRenren rounded-square badge at 128 pixels, drawn
// from resources/renren-icon.svg.
//
//go:embed renren_logo.png
var renrenLogoPNG []byte

// renrenLogo is the MyRenren mode icon, shown in the top-left brand switcher
// and brand menu.
var renrenLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(renrenLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// tvbox_logo.png is the MyTV rounded-square badge at 128 pixels, drawn from
// resources/tvbox-icon.svg.
//
//go:embed tvbox_logo.png
var tvboxLogoPNG []byte

// tvboxLogo is the MyTV mode icon, shown in the top-left brand switcher and
// brand menu.
var tvboxLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(tvboxLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// fanqie_logo.png is the MyFanqie rounded-square badge at 128 pixels, drawn
// from resources/fanqie-icon.svg.
//
//go:embed fanqie_logo.png
var fanqieLogoPNG []byte

// fanqieLogo is the MyFanqie mode icon, shown in the top-left brand switcher
// and brand menu.
var fanqieLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(fanqieLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

// liveLogoPNG is the 128x128 rounded-square MyLive badge generated in Go so no
// extra asset needs to be added under resources/.
var liveLogoPNG = buildLiveLogoPNG()

// liveLogo is the MyLive mode icon, shown in the top-left brand switcher,
// edge dock, and brand menu.
var liveLogo = func() *ui.Bitmap {
	b, err := ui.DecodeBitmap(liveLogoPNG)
	if err != nil {
		panic(err)
	}
	return b
}()

func buildLiveLogoPNG() []byte {
	const size = 128
	const radius = 28.0
	img := image.NewNRGBA(image.Rect(0, 0, size, size))

	sdfRoundRect := func(px, py, x0, y0, x1, y1, r float64) float64 {
		cx := (x0 + x1) * 0.5
		cy := (y0 + y1) * 0.5
		hx := (x1-x0)*0.5 - r
		hy := (y1-y0)*0.5 - r
		dx := math.Abs(px-cx) - hx
		dy := math.Abs(py-cy) - hy
		ox := math.Max(dx, 0)
		oy := math.Max(dy, 0)
		return math.Hypot(ox, oy) + math.Min(math.Max(dx, dy), 0) - r
	}

	smoothCov := func(dist float64) float64 {
		if dist <= -0.7 {
			return 1
		}
		if dist >= 0.7 {
			return 0
		}
		t := (0.7 - dist) / 1.4
		return t * t * (3 - 2*t)
	}

	tiles := [4][4]float64{
		{24, 26, 60, 60},
		{68, 26, 104, 60},
		{24, 68, 60, 102},
		{68, 68, 104, 102},
	}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			bgCov := smoothCov(sdfRoundRect(px, py, 0, 0, size, size, radius))
			if bgCov <= 0 {
				continue
			}
			// Rich diagonal teal-emerald gradient background.
			t := math.Max(0, math.Min(1, (px*0.55+py*0.85)/float64(size*1.4)))
			r := 10.0 + t*8.0
			g := 168.0 - t*46.0
			b := 152.0 - t*38.0

			// Subtle top-left gloss highlight.
			glow := math.Max(0, 1.0-math.Hypot(px-32, py-24)/84.0)
			r += glow * 26.0
			g += glow * 34.0
			b += glow * 30.0

			// Four rounded screen panes (2x2 multi-live glyph).
			fgCov := 0.0
			for i, tl := range tiles {
				d := sdfRoundRect(px, py, tl[0], tl[1], tl[2], tl[3], 7.0)
				if i == 0 {
					// Solid primary active tile with play triangle cutout.
					c := smoothCov(d)
					// Play triangle inside tile 0: center ~(42, 43)
					tx, ty := px-38.0, py-43.0
					inTri := tx >= 0 && tx <= 11.0 && math.Abs(ty) <= (11.0-tx)*0.62
					if inTri {
						c *= 0.15
					}
					fgCov = math.Max(fgCov, c)
				} else {
					// Crisp stroked frame for sibling panes.
					outer := smoothCov(d)
					inner := smoothCov(d + 4.5)
					fgCov = math.Max(fgCov, (outer-inner)*0.92)
				}
			}

			// Vibrant coral-red LIVE signal dot on top-right tile corner.
			dotCov := smoothCov(math.Hypot(px-96.0, py-34.0) - 6.2)

			if fgCov > 0 {
				r = r*(1-fgCov) + 255.0*fgCov
				g = g*(1-fgCov) + 255.0*fgCov
				b = b*(1-fgCov) + 255.0*fgCov
			}
			if dotCov > 0 {
				r = r*(1-dotCov) + 255.0*dotCov
				g = g*(1-dotCov) + 72.0*dotCov
				b = b*(1-dotCov) + 92.0*dotCov
			}

			clamp := func(v float64) uint8 {
				return uint8(math.Max(0, math.Min(255, math.Round(v))))
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: clamp(r),
				G: clamp(g),
				B: clamp(b),
				A: clamp(bgCov * 255.0),
			})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}
