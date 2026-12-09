package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// instagramLogoPNG is the 128x128 rounded-square MyInstagram badge, drawn in
// Go so no asset needs to be added under resources/.
var instagramLogoPNG = buildInstagramLogoPNG()

// instagramLogo is the MyInstagram mode icon, shown in the top-left brand
// switcher, edge dock, and brand menu.
var instagramLogo = mustDecodeBitmap(instagramLogoPNG)

func buildInstagramLogoPNG() []byte {
	const size = 128
	const ss = 2 // 2x2 supersampling for crisp edges
	const radius = 29.0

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

	smoothCov := func(dist, edge float64) float64 {
		if dist <= -edge {
			return 1
		}
		if dist >= edge {
			return 0
		}
		t := (edge - dist) / (2 * edge)
		return t * t * (3 - 2*t)
	}

	mix := func(a, b, t float64) float64 { return a*(1-t) + b*t }

	// The badge's gradient, as Instagram's: yellow at the bottom left to
	// purple at the top right.
	stops := [][4]float64{
		{0xF9, 0xCE, 0x34, 0.00},
		{0xFA, 0x7E, 0x1E, 0.28},
		{0xD6, 0x29, 0x76, 0.58},
		{0x96, 0x2F, 0xBF, 0.80},
		{0x4F, 0x5B, 0xD5, 1.00},
	}
	gradient := func(t float64) (r, g, b float64) {
		t = math.Max(0, math.Min(1, t))
		for i := 1; i < len(stops); i++ {
			if t <= stops[i][3] {
				k := (t - stops[i-1][3]) / (stops[i][3] - stops[i-1][3])
				return mix(stops[i-1][0], stops[i][0], k),
					mix(stops[i-1][1], stops[i][1], k),
					mix(stops[i-1][2], stops[i][2], k)
			}
		}
		last := stops[len(stops)-1]
		return last[0], last[1], last[2]
	}

	samplePixel := func(px, py float64) (r, g, b, a float64) {
		bgCov := smoothCov(sdfRoundRect(px, py, 0, 0, size, size, radius), 0.6)
		if bgCov <= 0 {
			return 0, 0, 0, 0
		}
		t := (px/float64(size) + (float64(size)-py)/float64(size)) * 0.5
		// The porcelain base leaves a silver rim around the gradient badge,
		// as the other modes' icons have.
		inner := smoothCov(sdfRoundRect(px, py, 18, 18, size-18, size-18, 18), 0.6)
		gr, gg, gb := gradient(t)
		r = mix(232, gr, inner)
		g = mix(238, gg, inner)
		b = mix(246, gb, inner)

		// Camera body: a rounded square outline, a lens ring and a dot.
		body := smoothCov(sdfRoundRect(px, py, 30, 34, 98, 94, 17), 0.55) -
			smoothCov(sdfRoundRect(px, py, 37, 41, 91, 87, 12), 0.55)
		lens := smoothCov(math.Hypot(px-64, py-64)-22, 0.55) - smoothCov(math.Hypot(px-64, py-64)-16, 0.55)
		dot := smoothCov(math.Hypot(px-89, py-46)-4.6, 0.55)
		ink := math.Max(body, math.Max(lens, dot))
		if ink > 0 {
			r = mix(r, 255, ink)
			g = mix(g, 255, ink)
			b = mix(b, 255, ink)
		}
		return r, g, b, bgCov * 255.0
	}

	clamp := func(v float64) uint8 {
		return uint8(math.Max(0, math.Min(255, math.Round(v))))
	}

	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					px := float64(x) + (float64(sx)+0.5)/float64(ss)
					py := float64(y) + (float64(sy)+0.5)/float64(ss)
					pr, pg, pb, pa := samplePixel(px, py)
					kr := pa / 255.0
					sr += pr * kr
					sg += pg * kr
					sb += pb * kr
					sa += pa
				}
			}
			n := float64(ss * ss)
			avgA := sa / n
			if avgA <= 0.5 {
				continue
			}
			k := sa / 255.0
			img.SetNRGBA(x, y, color.NRGBA{R: clamp(sr / k), G: clamp(sg / k), B: clamp(sb / k), A: clamp(avgA)})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}
