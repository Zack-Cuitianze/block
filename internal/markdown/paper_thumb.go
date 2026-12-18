package markdown

import (
	"math"
	"sync"

	"block/internal/model"
	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

type themeThumbCacheKey struct {
	theme model.ExportTheme
	lang  model.LanguageMode
	w     int
	h     int
	epoch uint64
}

type themeThumbCacheEntry struct {
	bm *ui.Bitmap
}

var (
	themeThumbCacheMu        sync.RWMutex
	themeThumbCache          = make(map[themeThumbCacheKey]themeThumbCacheEntry)
	themeThumbPrewarmMu      sync.Mutex
	themeThumbPrewarmRunning bool
)

const themeThumbScale = float32(2)

func makeThemeThumbKey(t model.ExportTheme, w, h float32, epoch uint64) themeThumbCacheKey {
	return themeThumbCacheKey{
		theme: t,
		lang:  theme.Language(),
		w:     int(math.Round(float64(w * themeThumbScale))),
		h:     int(math.Round(float64(h * themeThumbScale))),
		epoch: epoch,
	}
}

func renderThemeThumbEntry(t model.ExportTheme, w, h float32) (themeThumbCacheEntry, bool) {
	wPx := max(int(math.Ceil(float64(w))), 1)
	hPx := max(int(math.Ceil(float64(h))), 1)
	rgba := ui.Render(func(c *ui.Context) {
		ui.Box(c).Size(float32(wPx), float32(hPx)).Draw(func(tp *ui.Painter, _ ui.Rect) {
			// Render full-bleed into the offscreen cache and clip at blit time so
			// rounded corners never bake the offscreen surface's white background.
			paintThemeThumbUncached(tp, ui.Rect{W: w, H: h}, t, 0)
		})
	}, wPx, hPx, themeThumbScale)
	if rgba == nil || rgba.Bounds().Empty() {
		return themeThumbCacheEntry{}, false
	}
	return themeThumbCacheEntry{bm: ui.NewBitmap(rgba)}, true
}

func storeThemeThumbEntry(key themeThumbCacheKey, entry themeThumbCacheEntry) {
	themeThumbCacheMu.Lock()
	if len(themeThumbCache) >= 64 {
		clear(themeThumbCache)
	}
	themeThumbCache[key] = entry
	themeThumbCacheMu.Unlock()
}

// PrewarmThemeThumbs renders any missing theme thumbnails off the UI thread in a
// single controlled background goroutine and invokes onReady when new entries land.
func PrewarmThemeThumbs(themes []model.ExportTheme, w, h float32, onReady func()) {
	if w <= 0 || h <= 0 || len(themes) == 0 {
		return
	}
	theme.EnsureBuiltinCodeFonts()
	epoch := theme.FontEpoch()

	var missing []model.ExportTheme
	themeThumbCacheMu.RLock()
	for _, t := range themes {
		key := makeThemeThumbKey(t, w, h, epoch)
		if _, ok := themeThumbCache[key]; !ok {
			missing = append(missing, t)
		}
	}
	themeThumbCacheMu.RUnlock()
	if len(missing) == 0 {
		return
	}

	themeThumbPrewarmMu.Lock()
	if themeThumbPrewarmRunning {
		themeThumbPrewarmMu.Unlock()
		return
	}
	themeThumbPrewarmRunning = true
	themeThumbPrewarmMu.Unlock()

	go func() {
		defer func() {
			themeThumbPrewarmMu.Lock()
			themeThumbPrewarmRunning = false
			themeThumbPrewarmMu.Unlock()
		}()

		const batchSize = 4
		renderedInBatch := 0
		for _, t := range missing {
			curEpoch := theme.FontEpoch()
			key := makeThemeThumbKey(t, w, h, curEpoch)
			themeThumbCacheMu.RLock()
			_, exists := themeThumbCache[key]
			themeThumbCacheMu.RUnlock()
			if exists {
				continue
			}
			entry, ok := renderThemeThumbEntry(t, w, h)
			if !ok {
				continue
			}
			storeThemeThumbEntry(key, entry)
			renderedInBatch++
			if renderedInBatch >= batchSize {
				renderedInBatch = 0
				if onReady != nil {
					onReady()
				}
			}
		}
		if renderedInBatch > 0 && onReady != nil {
			onReady()
		}
	}()
}

// PaintThemeThumb renders the signature miniature preview of a paper export
// theme inside r (matching designs/export-themes/project/Main.dc.html).
func PaintThemeThumb(p *ui.Painter, r ui.Rect, t model.ExportTheme, radius float32) {
	if r.W <= 0 || r.H <= 0 {
		return
	}
	theme.EnsureBuiltinCodeFonts()
	key := makeThemeThumbKey(t, r.W, r.H, theme.FontEpoch())
	themeThumbCacheMu.RLock()
	entry, ok := themeThumbCache[key]
	themeThumbCacheMu.RUnlock()
	if !ok {
		var rendered bool
		entry, rendered = renderThemeThumbEntry(t, r.W, r.H)
		if !rendered {
			paintThemeThumbUncached(p, r, t, radius)
			return
		}
		storeThemeThumbEntry(key, entry)
	}
	p.Clip(r, radius, func() {
		p.ImageRegion(entry.bm, ui.Rect{W: r.W * themeThumbScale, H: r.H * themeThumbScale}, r, ui.ImageOptions{})
	})
}

func paintThemeThumbUncached(p *ui.Painter, r ui.Rect, t model.ExportTheme, radius float32) {
	spec := PaperTheme(t)
	p.Clip(r, radius, func() {
		p.Fill(r, spec.Canvas, 0)
		switch spec.Theme {
		case model.ExportThemeJournal:
			grid := rgbHex(0xd3e2f1)
			for x := r.X + 8; x < r.X+r.W; x += 8 {
				p.Line(x, r.Y, x, r.Y+r.H, 1, grid)
			}
			for y := r.Y + 8; y < r.Y+r.H; y += 8 {
				p.Line(r.X, y, r.X+r.W, y, 1, grid)
			}
			card := ui.Rect{X: r.X + 12, Y: r.Y + 11, W: r.W - 22, H: r.H - 16}
			cx, cy := card.X+card.W*0.5, card.Y+card.H*0.5
			p.Transform(ui.Rotation(-2), cx, cy, func() {
				p.Shadow(card, 2, 0, 2, 4, 0, rgbaHex(0x5a3c0a, 0.18))
				p.Fill(card, spec.InnerCanvas, 2)
				paintThumbText(p, theme.Tr("手写便签", "Memo"), fontKai, 13, 400, card.X+8, card.Y+8, spec.Title)
				paintWaveLine(p, card.X+8, card.Y+28, minFloat32(54, card.W-16), 2, 9, 1.4, spec.Accent)
			})
			paintWashiStrip(p, cx+2, card.Y, 32, 9, 3, rgbaHex(0xf0b45a, 0.65))

		case model.ExportThemeRiso:
			p.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 15, W: minFloat32(76, r.W-24), H: 24}, rgbaHex(0xff5aa8, 0.36), 0)
			paintThumbText(p, theme.Tr("孔版", "Riso"), fontSans, 17, 900, r.X+17, r.Y+14, rgbaHex(0xff5aa8, 0.65))
			paintThumbText(p, theme.Tr("孔版", "Riso"), fontSans, 17, 900, r.X+15, r.Y+12, spec.Accent)
			paintThumbText(p, "01", fontMono, 9, 600, r.X+r.W-22, r.Y+r.H-15, spec.Accent)
			// Mini corner registration dots.
			p.FillPath((&ui.Path{}).Circle(r.X+7, r.Y+7, 2), spec.Accent)
			p.FillPath((&ui.Path{}).Circle(r.X+r.W-7, r.Y+7, 2), spec.Accent2)

		case model.ExportThemePress:
			paintThumbCentered(p, theme.Tr("报 刊", "Press"), fontSerif, 14, 900, r.X, r.Y+6, r.W, spec.Title)
			ry := r.Y + 25
			p.Fill(ui.Rect{X: r.X + 10, Y: ry, W: r.W - 20, H: 2}, spec.Title, 0)
			p.Line(r.X+10, ry+4, r.X+r.W-10, ry+4, 0.7, spec.Title)
			colW := (r.W - 28) / 3
			rule := rgbHex(0x8c826e)
			for c := 0; c < 3; c++ {
				cx := r.X + 10 + float32(c)*(colW+4)
				for ly := ry + 9; ly < r.Y+r.H-6; ly += 4 {
					p.Line(cx, ly, cx+colW-2, ly, 1, rule)
				}
				if c < 2 {
					p.Line(cx+colW+1.5, ry+8, cx+colW+1.5, r.Y+r.H-6, 0.6, rule)
				}
			}

		case model.ExportThemePoster:
			f := ui.Font{Family: fontSans, Size: 24, Weight: 900, LineHeight: 1.05}
			lay := ui.ShapeRichTextWith([]ui.Span{
				{Text: theme.Tr("大", "A"), Font: fontSans, Size: 24, Weight: 900, Color: spec.Title},
				{Text: theme.Tr("字", "a"), Font: fontSans, Size: 24, Weight: 900, Color: spec.Canvas, Background: spec.Accent, PaddingX: 3, PaddingY: 1},
			}, f, ui.TextShape{Width: r.W - 16})
			p.TextLayout(lay, r.X+10, r.Y+8, spec.Title)
			// Mini barcode at bottom-left.
			for i, w := range []float32{2, 1, 2.5, 1, 1.5, 2} {
				p.Fill(ui.Rect{X: r.X + 10 + float32(i)*4.5, Y: r.Y + r.H - 12, W: w, H: 6}, spec.Title, 0)
			}
			ox, oy := r.X+r.W-8, r.Y+10
			p.Transform(ui.Rotation(90), ox, oy, func() {
				paintThumbText(p, "2026", fontMono, 8, 500, ox, oy, spec.Secondary)
			})

		case model.ExportThemeBrief:
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 3}, spec.Accent, 0)
			paintThumbText(p, theme.Tr("简报", "Brief"), fontSerif, 14, 700, r.X+10, r.Y+9, spec.Title)
			p.Fill(ui.Rect{X: r.X + 10, Y: r.Y + 30, W: r.W - 20, H: 1.5}, spec.Title, 0)
			for i := 0; i < 3; i++ {
				cx := r.X + 10 + float32(i)*(r.W-20)/3
				p.Fill(ui.Rect{X: cx + 2, Y: r.Y + 35, W: (r.W-20)/3 - 8, H: 3}, spec.Divider, 1)
			}
			paintThumbText(p, "1", fontSans, 8.5, 700, r.X+10, r.Y+r.H-17, spec.Accent)
			p.Fill(ui.Rect{X: r.X + 20, Y: r.Y + r.H - 12, W: r.W - 30, H: 2}, spec.Divider, 1)

		case model.ExportThemeMist:
			p.FillGradient(r, ui.LinearGradient{
				Angle: 160,
				From:  rgbHex(0xeef1f5),
				To:    rgbHex(0xdde2ea),
			}, 0)
			c1 := ui.Rect{X: r.X + 9, Y: r.Y + 8, W: r.W - 18, H: 25}
			c2 := ui.Rect{X: r.X + 9, Y: r.Y + 37, W: r.W - 18, H: maxFloat32(r.H-45, 12)}
			for _, cr := range []ui.Rect{c1, c2} {
				p.Shadow(cr, 6, 0, 2, 6, 0, rgbaHex(0x1e325a, 0.08))
				p.Fill(cr, spec.InnerCanvas, 6)
				p.Stroke(cr, rgbHex(0xe4e8ef), 6, 1)
			}
			p.Fill(ui.Rect{X: c1.X + 7, Y: c1.Y + 4, W: 16, H: 5}, rgbHex(0xeaf0f8), 2.5)
			paintThumbText(p, "Mist", fontSerif, 10.5, 600, c1.X+7, c1.Y+10, spec.Title)
			p.Fill(ui.Rect{X: c2.X + 7, Y: c2.Y + 5, W: 10, H: 10}, rgbHex(0xeaf0f8), 3)
			paintThumbText(p, "01", fontSans, 6, 700, c2.X+8.5, c2.Y+6.5, spec.Accent)
			p.Fill(ui.Rect{X: c2.X + 20, Y: c2.Y + 8, W: c2.W - 28, H: 3}, rgbHex(0xdbe4f1), 1.5)

		case model.ExportThemeInk:
			// 双线金框
			p.Stroke(ui.Rect{X: r.X + 4, Y: r.Y + 4, W: r.W - 8, H: r.H - 8}, rgbaHex(0xc8a66a, 0.6), 0, 0.8)
			p.Stroke(ui.Rect{X: r.X + 7, Y: r.Y + 7, W: r.W - 14, H: r.H - 14}, rgbaHex(0xc8a66a, 0.3), 0, 0.5)
			paintThumbCentered(p, theme.Tr("墨 金", "Ink"), fontSerif, 13, 400, r.X+8, r.Y+18, r.W-16, spec.Title)
			// 标题下金色细线+菱形
			cx := r.X + r.W*0.5
			p.Line(cx-18, r.Y+38, cx-4, r.Y+38, 0.8, spec.Accent)
			p.Line(cx+4, r.Y+38, cx+18, r.Y+38, 0.8, spec.Accent)
			dm := (&ui.Path{}).MoveTo(cx, r.Y+35.5).LineTo(cx+2.5, r.Y+38).LineTo(cx, r.Y+40.5).LineTo(cx-2.5, r.Y+38).Close()
			p.FillPath(dm, spec.Accent)
			// 右上朱红小印章
			sr := ui.Rect{X: r.X + r.W - 22, Y: r.Y + 12, W: 11, H: 11}
			p.Stroke(sr, rgbHex(0xc04632), 1.5, 1)
			paintThumbCentered(p, theme.Tr("墨", "I"), fontSerif, 7, 700, sr.X, sr.Y+1.5, sr.W, rgbHex(0xd0533e))

		case model.ExportThemeKraft:
			grid := rgbaHex(0xd6b05c, 0.12)
			for x := r.X + 10; x < r.X+r.W; x += 10 {
				p.Line(x, r.Y, x, r.Y+r.H, 1, grid)
			}
			for y := r.Y + 10; y < r.Y+r.H; y += 10 {
				p.Line(r.X, y, r.X+r.W, y, 1, grid)
			}
			frame := ui.Rect{X: r.X + 5, Y: r.Y + 5, W: r.W - 10, H: r.H - 10}
			p.Stroke(frame, spec.Accent2, 4, 1)
			// 右侧书签丝带
			rx := r.X + r.W - 20
			rib := (&ui.Path{}).MoveTo(rx, r.Y+5).LineTo(rx+8, r.Y+5).LineTo(rx+8, r.Y+24).LineTo(rx+4, r.Y+20).LineTo(rx, r.Y+24).Close()
			p.FillPath(rib, rgbHex(0x8e2f24))
			paintThumbText(p, theme.Tr("黑卡", "Card"), fontKai, 14, 400, r.X+12, r.Y+18, spec.Title)
			// 红色火漆印
			scx, scy := r.X+r.W-26, r.Y+36
			p.FillPath((&ui.Path{}).Circle(scx, scy, 8), rgbHex(0x9e2b1f))
			p.StrokePath((&ui.Path{}).Circle(scx, scy, 5.5), 0.7, rgbaHex(0xf2e9d2, 0.45))
			paintThumbCentered(p, "✦", fontSerif, 7.5, 700, scx-6, scy-4.5, 12, rgbHex(0xf2e9d2))

		case model.ExportThemeNeon:
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.8, Y: 0.2},
				Radius: r.W * 0.65,
				Stops: []ui.GradientStop{
					{Color: rgbHex(0x3a1450), At: 0},
					{Color: spec.Canvas.Alpha(0), At: 1},
				},
			}, 0)
			// Mini perspective horizon lines at bottom
			gridCol := rgbaHex(0xff3d8b, 0.22)
			for _, dy := range []float32{4, 9, 15} {
				p.Line(r.X, r.Y+r.H-dy, r.X+r.W, r.Y+r.H-dy, 0.7, gridCol)
			}
			// Mini LIVE pill at top-right
			p.Fill(ui.Rect{X: r.X + r.W - 22, Y: r.Y + 6, W: 16, H: 6}, rgbaHex(0xff3d8b, 0.22), 3)
			p.Fill(ui.Rect{X: r.X + r.W - 20, Y: r.Y + 7.5, W: 3, H: 3}, spec.Accent, 1.5)
			// Mini HUD corners
			p.Line(r.X+5, r.Y+5, r.X+11, r.Y+5, 1.2, spec.Accent2)
			p.Line(r.X+5, r.Y+5, r.X+5, r.Y+11, 1.2, spec.Accent2)
			f := ui.Font{Family: fontSans, Size: 15, Weight: 800, LineHeight: 1.2}
			lay := ui.ShapeRichTextWith([]ui.Span{
				{Text: theme.Tr("夜 ", "✦ "), Font: fontSans, Size: 15, Weight: 800, Color: spec.Title, Shadow: ui.NewTextShadow(0, 0, 6, spec.Accent.Alpha(0.5))},
				{Text: "NEON", Font: fontSans, Size: 15, Weight: 800, Color: spec.Accent, Shadow: ui.NewTextShadow(0, 0, 8, spec.Accent.Alpha(0.8))},
			}, f, ui.TextShape{Width: r.W - 20})
			p.TextLayout(lay, r.X+10, r.Y+14, spec.Title)
			paintThumbText(p, "— SIGNAL —", fontMono, 7.5, 500, r.X+10, r.Y+r.H-16, spec.Secondary)

		case model.ExportThemeFilm:
			hole := rgbHex(0x3a2f26)
			for x := r.X + 5; x+6 <= r.X+r.W-4; x += 12 {
				p.Fill(ui.Rect{X: x, Y: r.Y + 4, W: 6, H: 5}, hole, 1)
				p.Fill(ui.Rect{X: x, Y: r.Y + r.H - 9, W: 6, H: 5}, hole, 1)
			}
			// Mini REC dot at top-right
			p.Fill(ui.Rect{X: r.X + r.W - 14, Y: r.Y + 15, W: 4, H: 4}, spec.Accent, 2)
			paintThumbText(p, "SC.01", fontMono, 7.5, 500, r.X+10, r.Y+14, spec.Accent)
			paintThumbText(p, theme.Tr("暗房", "Film"), fontSerif, 14, 600, r.X+10, r.Y+25, spec.Title)

		case model.ExportThemeNight:
			p.FillRadialGradient(r, ui.RadialGradient{
				Center: ui.Point{X: 0.5, Y: 0},
				Radius: r.W * 0.7,
				Stops: []ui.GradientStop{
					{Color: rgbaHex(0xe8a642, 0.24), At: 0},
					{Color: spec.Canvas.Alpha(0), At: 1},
				},
			}, 0)
			for _, pt := range [][2]float32{{6, 6}, {16, 4}, {r.W - 8, 12}, {5, 34}, {r.W - 5, 42}} {
				p.Fill(ui.Rect{X: r.X + pt[0], Y: r.Y + pt[1], W: 1.6, H: 1.6}, rgbaHex(0xffe6b4, 0.7), 0.8)
			}
			card := ui.Rect{X: r.X + 8, Y: r.Y + 10, W: r.W - 16, H: r.H - 16}
			p.Shadow(card, 8, 0, 3, 8, 0, rgbaHex(0x000000, 0.4))
			p.Fill(card, spec.InnerCanvas, 8)
			paintCrescentMoon(p, r.X+r.W-14, r.Y+6, 0.55, 0.9, spec.Accent)
			paintThumbText(p, theme.Tr("夜读", "Night"), fontSerif, 12.5, 600, card.X+9, card.Y+5, spec.Title)
			f := ui.Font{Family: fontSerif, Size: 8.5, Italic: true, LineHeight: 1.2}
			lay := ui.ShapeRichTextWith([]ui.Span{{
				Text: "quiet page", Font: fontSerif, Size: 8.5, Italic: true,
				Color: rgbHex(0xf6e3bf), Background: rgbaHex(0xe8a642, 0.28), Radius: 2, PaddingX: 3,
			}}, f, ui.TextShape{Width: card.W - 14})
			p.TextLayout(lay, card.X+9, card.Y+23, spec.Text)

		case model.ExportThemeTerminal:
			scan := rgbaHex(0x7ee787, 0.07)
			for y := r.Y; y < r.Y+r.H; y += 3 {
				p.Fill(ui.Rect{X: r.X, Y: y, W: r.W, H: 1}, scan, 0)
			}
			frame := ui.Rect{X: r.X + 6, Y: r.Y + 6, W: r.W - 12, H: r.H - 12}
			p.Clip(frame, 4, func() {
				// Top titlebar with traffic lights
				p.Fill(ui.Rect{X: frame.X, Y: frame.Y, W: frame.W, H: 11}, rgbHex(0x0b1a0d), 0)
				p.Line(frame.X, frame.Y+11, frame.X+frame.W, frame.Y+11, 0.8, rgbHex(0x3f8a47))
				p.FillPath((&ui.Path{}).Circle(frame.X+6, frame.Y+5.5, 2), rgbHex(0xff5f56))
				p.FillPath((&ui.Path{}).Circle(frame.X+12, frame.Y+5.5, 2), rgbHex(0xffbd2e))
				p.FillPath((&ui.Path{}).Circle(frame.X+18, frame.Y+5.5, 2), rgbHex(0x27c93f))
				// Bottom vim statusbar
				p.Fill(ui.Rect{X: frame.X, Y: frame.Y + frame.H - 8, W: frame.W, H: 8}, rgbHex(0x0d2410), 0)
				p.Fill(ui.Rect{X: frame.X, Y: frame.Y + frame.H - 8, W: 18, H: 8}, rgbHex(0x7ee787), 0)
			})
			p.Stroke(frame, rgbHex(0x3f8a47), 4, 1)
			f := ui.Font{Family: fontMono, Size: 10, Weight: 600, LineHeight: 1.2}
			lay := ui.ShapeRichTextWith([]ui.Span{{
				Text: "$ cat", Font: fontMono, Size: 10, Weight: 600,
				Shadow: ui.NewTextShadow(0, 0, 5, rgbaHex(0x7ee787, 0.55)),
			}}, f, ui.TextShape{Width: frame.W - 16})
			lw, lh := lay.Size()
			tx, ty := frame.X+7, frame.Y+14
			p.TextLayout(lay, tx, ty, spec.Accent)
			p.Fill(ui.Rect{X: tx + lw + 2, Y: ty + 1, W: 5, H: lh - 2}, spec.Accent, 0)

		default: // Mono
			p.Line(r.X+10, r.Y+8, r.X+10, r.Y+r.H-8, 0.8, spec.Title)
			paintThumbText(p, theme.Tr("书页 Aa", "Page Aa"), fontSerif, 14, 600, r.X+16, r.Y+9, spec.Title)
			p.Line(r.X+16, r.Y+30, r.X+r.W-12, r.Y+30, 0.6, spec.Title)
			paintThumbCentered(p, "— 12 —", fontSerif, 8.5, 400, r.X+12, r.Y+r.H-16, r.W-20, spec.Secondary)
		}
	})
}

func paintThumbText(p *ui.Painter, s, fam string, size float32, weight int, x, y float32, col ui.Color) {
	f := ui.Font{Family: fam, Size: size, Weight: weight, LineHeight: 1.2}
	lay := ui.ShapeRichTextWith([]ui.Span{{Text: s, Font: fam, Size: size, Weight: weight}}, f, ui.TextShape{Width: 200})
	p.TextLayout(lay, x, y, col)
}

func paintThumbCentered(p *ui.Painter, s, fam string, size float32, weight int, x, y, w float32, col ui.Color) {
	f := ui.Font{Family: fam, Size: size, Weight: weight, LineHeight: 1.2}
	lay := ui.ShapeRichTextWith([]ui.Span{{Text: s, Font: fam, Size: size, Weight: weight}}, f, ui.TextShape{Width: w, Align: ui.Center})
	p.TextLayout(lay, x, y, col)
}
