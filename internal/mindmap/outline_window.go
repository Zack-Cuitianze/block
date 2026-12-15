package mindmap

import (
	"strings"

	"block/internal/theme"

	"github.com/egoist/mygo/ui"
)

// The editable hierarchy (including focus, fold controls, guides and drop
// targets) stays intact. Replace offscreen runs of siblings by a single
// spacer of the same height rather than building thousands of text editors.
type outlineWindow struct {
	root        *Node
	width       float32
	fontEpoch   uint64
	rows        map[int]outlineMetric
	top, bottom float32
}

type outlineMetric struct {
	y, height, subtree float32
	pinned             bool
}

func (st *BlockState) outlineWindow(scr ui.Element, root *Node, sections []*Node, fullscreen, readOnly bool, padding float32) *outlineWindow {
	if root.DescendantCount() < 64 {
		return nil
	}
	v := ui.Local(scr, "outline-window", func() outlineWindow { return outlineWindow{} })
	b := scr.LayoutBounds()
	if b.H <= 0 {
		b.W, b.H = st.expectedCanvasSize(fullscreen)
	}
	if v.root != root || v.width != b.W || v.fontEpoch != theme.FontEpoch() {
		*v = outlineWindow{root: root, width: b.W, fontEpoch: theme.FontEpoch(), rows: make(map[int]outlineMetric)}
	}
	y := padding
	glass := theme.GlassShellEnabled()
	for i, section := range sections {
		if i > 0 {
			if glass {
				y += theme.GlassGroupGap
			} else {
				y += theme.Space16 + 2*theme.Space2
			}
		}
		if glass {
			y += theme.Space4
		}
		m := v.measure(st, section, y, true)
		y += m.subtree
		if len(section.Children) == 0 && !readOnly {
			y += theme.HeightChrome + theme.Space2
		}
		if glass {
			y += theme.Space4
		}
	}
	// A keyboard move may cross a spacer. Centre distant targets before
	// building the visible rows, without changing the fullscreen restore.
	if st.OutlineFocusPending && !st.OutlineFocusPreventScroll {
		target := v.rows[st.OutlineFocusID]
		if target.pinned && (target.y < st.OutlineScroll.Y || target.y+target.height > st.OutlineScroll.Y+b.H) {
			st.OutlineScroll.Y = max(0, target.y-(b.H-target.height)*.5)
		}
	}
	// Leave room for rapid wheel ticks, the title and a possible breadcrumb.
	overscan := max(8*theme.LineTitle, b.H*.35)
	scroll := min(st.OutlineScroll.Y, max(0, y-b.H))
	v.top = scroll - overscan
	v.bottom = scroll + b.H + overscan
	return v
}

// The initial estimate counts hard line breaks. As rows come into view
// use their wrapped height; never shape offscreen text just to measure it.
func (v *outlineWindow) measure(st *BlockState, n *Node, y float32, title bool) outlineMetric {
	m := v.rows[n.ID]
	m.y = y
	if m.height <= 0 {
		m.height = float32(min(200, strings.Count(n.Text, "\n")+1))*theme.LineTitle + 2*theme.Space2
		if title {
			m.height += theme.Space16
		}
	}
	m.subtree = m.height
	m.pinned = n.ID == st.OutlineFocusID || n.ID == st.LinkNodeID || n.ID == st.OutlineInsertNewlineID || n.ID == st.OutlineRangeHead
	if title || !n.Folded {
		for i, ch := range n.Children {
			if title || i > 0 {
				m.subtree += theme.Space2
			}
			child := v.measure(st, ch, y+m.subtree, false)
			m.subtree += child.subtree
			m.pinned = m.pinned || child.pinned
		}
	}
	v.rows[n.ID] = m
	return m
}

func (v *outlineWindow) recordHeight(id int, row ui.Element) {
	if v == nil {
		return
	}
	if h := row.LayoutBounds().H; h > 0 {
		m := v.rows[id]
		m.height = h
		v.rows[id] = m
	}
}
