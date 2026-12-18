//go:build ignore

// Compiled inside the pinned MyGo ui package by mygo-arrival.mjs.
package ui

import "time"

// NewTextShadow normally links the glyph painters on first use. The export
// sidebar can render its first shadow on a worker while another draws text.
func init() { linkTextShadows() }

// BlockExportBGRA lends the final software frame to Block's PNG encoder.
// The caller may modify its pixels and must release them when done. The
// bound Release method keeps the mapped memory alive until that point.
func (t *Tester) BlockExportBGRA() (pixels []byte, width, height int, release func()) {
	m := &t.h.img.Image
	return m.Pix, m.W, m.H, t.h.img.Release
}

// Called during the existing top-down commit, before laidX/Y are updated.
// No extra tree walk or global registry. Only the outer newly mounted node
// fades, so a deep subtree has the same opacity as one label.
func (rt *engine) blockCommitArrival(e *node) {
	s, parent := e.st, e.parent
	if parent == nil {
		s.blockSkip = s.w != e.w || s.h != e.h || rt.instant() || rt.preferences().ReduceMotion
		return
	}
	// Lists also mount rows while scrolling. Only an actual increase in
	// item count is an arrival. Recycled viewport rows paint immediately.
	if list := e.list; list != nil {
		s.blockGrew = int32(list.n) > s.blockRows
		s.blockRows = int32(list.n)
	}
	fresh := s.born == rt.frame
	s.blockSkip = parent.st.blockSkip || (e.listRow && fresh && !parent.st.blockGrew) ||
		e.kind == kindInput || e.takesText || e.flags&flagEditable != 0 || e.leaving != 0 ||
		(e.flags&(flagScrollX|flagScrollY) != 0 && (s.laidX != s.scrollX || s.laidY != s.scrollY))
	if start := parent.st.blockArrival; start != 0 && rt.c.now.UnixNano()-start < int64(ContentArrival) {
		s.blockSkip = true
	}

	empty := rt.commitHidden || e.flags&flagInvisible != 0 || e.w <= 0 || e.h <= 0 ||
		(e.kind == kindText && e.text == "") ||
		(e.kind == kindImage && e.image == nil && e.svg == nil && e.texture == nil) ||
		(e.kind == kindIcon && e.svg == nil)
	added := fresh || s.blockEmpty && !empty
	s.blockEmpty = empty
	if s.blockSkip || empty || e.opacitySet || e.contentSet || e.webView != nil ||
		(s.trec != nil && s.trec.built == rt.frame) {
		s.blockArrival = 0
		return
	}
	if !added || e == e.c.overlay || e.isInline() ||
		parent.st.born == rt.frame && parent != e.c.overlay ||
		e.flags&flagAbsolute != 0 && e.key == nil && e.first == nil {
		return
	}
	s.blockArrival = rt.c.now.UnixNano()
}

// Paint-only frames leave layout, pointer coordinates and keyboard focus alone.
// The caller restores builtStyle after painting, including on early returns.
func (p *Painter) blockPaintArrival(e *node) {
	if e.opacitySet {
		e.st.blockArrival = 0
		return
	}
	elapsed := time.Duration(p.Now().UnixNano() - e.st.blockArrival)
	if elapsed >= ContentArrival || elapsed < 0 {
		e.st.blockArrival = 0
		return
	}
	e.Opacity(ArrivalOpacity(elapsed))
	p.AnimationFrame()
}

// Only ordinary controls inside an explicit window handle participate.
// Tabs, plugin reorder handles, sliders and text selections own their drags.
func (rt *engine) blockWindowButton(chain []uint64, target *state) bool {
	if target.flags&(flagClickable|flagTrackPointer) == 0 {
		return false
	}
	for _, id := range chain {
		s := rt.states[id]
		if s == nil {
			continue
		}
		if s.flags&(flagEditable|flagSelectable|flagDraggable|flagMenuButton) != 0 || s.drags() {
			return false
		}
		if s.flags&flagDragWindow != 0 {
			return true
		}
	}
	return false
}
