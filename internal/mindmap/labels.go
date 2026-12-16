package mindmap

import (
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// During a zoom, continuously changing the point size forces a new CoreText
// raster for every distinct glyph on every frame. Pack the visible text at
// world size instead. Tint at draw time so focus, search, styles and peers
// stay live. Edges, selection, controls and input are still native vectors.
type labelAtlas struct {
	signature, neighbor, fontEpoch uint64
	image                          *ui.Bitmap
	lines                          map[labelKey]ui.Rect
}

type labelKey struct {
	text  string
	depth int
}

const (
	labelWidth  = 1536
	labelHeight = 680
	labelPad    = 2
)

// A single worker slot limits transient pixel buffers when a note has many
// visible maps. A cold atlas must not stall the first fullscreen frame.
var labelWorker = make(chan struct{}, 1)

// Keep at most two atlases warm. Only immutable strings leave the UI thread;
// a stale completion cannot replace the current scene or display stale text.
func (st *BlockState) sceneLabels(p *ui.Painter, r ui.Rect, cam Camera) *labelAtlas {
	s := st.scene
	if s == nil || cam.Scale <= 0 {
		return nil
	}
	moving := st.fsAnimActive || st.fsCamAnimActive || st.zoomGlide.active || st.fitPeek.t > 0 || !st.gestureUntil.IsZero()
	if !moving && (cam.Scale > 0.8 || cam.Scale*p.Scale() > 1.1) {
		return nil // Keep native text sharp at rest.
	}
	if len(s.nodes) > 128 && nodeFontSize(1)*cam.Scale < 2.5 {
		return nil
	}
	if st.labelPending != nil {
		select {
		case a := <-st.labelPending:
			st.labelPending = nil
			if a.fontEpoch == st.layoutCacheFontEpoch {
				st.labels[0], st.labels[1] = a, st.labels[0]
			}
		default:
		}
	}
	var previous *labelAtlas
	for i, a := range st.labels {
		if a == nil || a.fontEpoch != st.layoutCacheFontEpoch {
			continue
		}
		if a.signature == st.layoutCacheTreeHash || a.neighbor != 0 && a.neighbor == st.layoutCacheTreeHash {
			st.labels[i], st.labels[0] = st.labels[0], a
			return a
		}
		if previous == nil {
			previous = a // Draw only exact line + depth matches during edits.
		}
	}
	p.After(time.Second / 60)
	if st.labelPending != nil {
		return previous
	}
	select {
	case labelWorker <- struct{}{}:
	default:
		return previous
	}
	a := &labelAtlas{signature: st.layoutCacheTreeHash, fontEpoch: st.layoutCacheFontEpoch}
	keys := make([]labelKey, 0, min(len(s.nodes), 256))
	add := func(n *Node) {
		if len(keys) < 512 && n.W <= labelWidth && len(n.Text) > 0 && len(n.Text) <= 4096 {
			keys = append(keys, labelKey{n.Text, min(n.Depth, 2)})
		}
	}
	if len(s.nodes) <= 128 {
		for _, n := range s.nodes {
			add(n)
		}
		// Pack one small adjacent sheet into the same initial bitmap. It is
		// parsed independently, never activated or allowed to mutate selection.
		if previous == nil && len(st.sheets) > 1 {
			src := st.sheets[(st.active+1)%len(st.sheets)].Source
			if len(src) <= 16<<10 && strings.Count(src, "\n") <= 128 {
				root := ParseMarkdown(src)
				a.neighbor, _ = computeLayoutSignature(root)
				walkMap(root, func(n *Node) {
					if !n.IsTopic() {
						n.Depth = min(n.Parent.Depth+1, 2)
					}
					add(n)
				})
			}
		}
	} else {
		x1, y1 := cam.ScreenToWorld(-64, -64)
		x2, y2 := cam.ScreenToWorld(r.W+64, r.H+64)
		view := Bounds{x1, y1, x2, y2}
		s.eachVisible(view, nil, func(n *Node) {
			if nodeBounds(n).overlapsWithin(view, 1) {
				add(n)
			}
		})
	}
	result := make(chan *labelAtlas, 1)
	st.labelPending = result
	family := p.Theme().Font
	go func() {
		defer func() { <-labelWorker }()
		a.build(keys, family)
		result <- a
	}()
	return previous
}

// Cap a sheet at 4 MiB regardless of its world size. Oversized and uncached
// lines simply take the native text path.
func (a *labelAtlas) build(keys []labelKey, family string) {
	const width, height, pad = labelWidth, labelHeight, labelPad
	a.lines = make(map[labelKey]ui.Rect, len(keys))
	var x, y, rowH, usedW, usedH int
	type entry struct {
		layout *ui.TextLayout
		box    ui.Rect
	}
	var entries []entry
pack:
	for _, key := range keys {
		for line := range strings.SplitSeq(key.text, "\n") {
			k := labelKey{line, key.depth}
			if line == "" || a.lines[k].W > 0 {
				continue
			}
			layout := ui.ShapeText(line, ui.Font{Family: family, Size: nodeFontSize(k.depth), Weight: nodeFontWeight(k.depth)}, 0)
			w, h := layout.Size()
			iw, ih := int(math.Ceil(float64(w)))+2*pad, int(math.Ceil(float64(h)))+2*pad
			if iw > width || ih > height || w <= 0 || h <= 0 {
				continue
			}
			if x+iw > width {
				x = 0
				y += rowH
				rowH = 0
			}
			if y+ih > height {
				break pack
			}
			box := ui.Rect{X: float32(x), Y: float32(y), W: float32(iw), H: float32(ih)}
			a.lines[k] = box
			entries = append(entries, entry{layout, box})
			x += iw
			rowH = max(rowH, ih)
			usedW, usedH = max(usedW, x), max(usedH, y+ih)
		}
	}
	if len(entries) == 0 {
		return
	}
	img := ui.Render(func(c *ui.Context) {
		t := *c.Theme()
		t.Background = ui.Transparent
		c.SetTheme(&t)
		ui.Box(c).Fill().Draw(func(cp *ui.Painter, _ ui.Rect) {
			for _, e := range entries {
				cp.TextLayout(e.layout, e.box.X+pad, e.box.Y+pad, ui.RGB(255, 255, 255)) // design:allow neutral glyph mask; tint comes from the live palette
			}
		})
	}, usedW, usedH, 1)
	a.image = ui.NewBitmap(img)
}

// draw positions a padded image in screen coordinates; keep its optical
// center fixed just as in the unscaled native text pass.
func (a *labelAtlas) draw(p *ui.Painter, line string, depth int, x, centerY, centerX, scale float32, centered bool, ink ui.Color) bool {
	if a == nil {
		return false
	}
	src := a.lines[labelKey{line, min(depth, 2)}]
	if src.W == 0 {
		return false
	}
	if centered {
		x = centerX - src.W*scale*.5
	} else {
		x -= labelPad * scale
	}
	dst := ui.Rect{X: x, Y: centerY - src.H*scale*.5, W: src.W * scale, H: src.H * scale}
	p.ImageRegion(a.image, src, dst, ui.ImageOptions{Tint: ink})
	return true
}
