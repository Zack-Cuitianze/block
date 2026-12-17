package editor

import (
	"math"
	"time"

	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	edgeScrollSuppressWindow     = 350 * time.Millisecond
	hoverScrollSuppressWindow    = 140 * time.Millisecond
	scrollDetectEpsilon          = 0.05
	scrollRevealPointerThreshold = 4
)

// SetEdgeFloatInsets sets target left/right safe insets so floating edge panels
// nudge the editor column smoothly while keeping the 54px block-handle gutter clear.
func (s *Session) SetEdgeFloatInsets(left, right float32) {
	s.edgeInsetLeft = max(left, 0)
	s.edgeInsetRight = max(right, 0)
}

// OuterFlowWidth returns the full outer editor column width (body + symmetric gutters) at current zoom.
func (s *Session) OuterFlowWidth() float32 {
	return s.outerFlowWidth()
}

// DocRevision returns the monotonic document mutation counter used to detect active typing.
func (s *Session) DocRevision() uint64 {
	return s.docRevAtomic.Load()
}

// IsBusyForEdgeFloat reports whether an active editor drag, resize, or floating menu
// should suppress edge-dwell panel summoning (or dismiss an open floating card on block drag).
func (s *Session) IsBusyForEdgeFloat() bool {
	return s.dragBlockID != 0 || s.isMouseDragging() || s.imgResizeBlock != 0 || s.hasAnyOverlayOpen()
}

// IsDraggingBlock reports whether a block handle drag is currently underway.
func (s *Session) IsDraggingBlock() bool {
	return s.dragBlockID != 0
}

// IsScrollingRecently reports whether the document scrolled within the suppression window,
// preventing right-edge scrollbar interaction from triggering the floating AI panel.
func (s *Session) IsScrollingRecently(now time.Time) bool {
	return !s.edgeScrollQuietAt.IsZero() && now.Before(s.edgeScrollQuietAt)
}

// IsScrollingForHover reports whether the document is actively scrolling or just scrolled,
// suppressing transient block/table hover chrome, link span mounting, and backdrop path churn.
func (s *Session) IsScrollingForHover(now time.Time) bool {
	if s.edgeScrollInit && math.Abs(float64(s.bodyScroll.Y-s.edgeLastScrollY)) > scrollDetectEpsilon {
		return true
	}
	return !s.hoverScrollQuietAt.IsZero() && now.Before(s.hoverScrollQuietAt)
}

func (s *Session) handlesSuppressedByPointer() bool {
	return s.typingPointer != nil || s.scrollHideHandles
}

func (s *Session) needsRootPointer() bool {
	if s.typingHidePending || s.handlesSuppressedByPointer() {
		return true
	}
	return s.edgeScrollInit && math.Abs(float64(s.bodyScroll.Y-s.edgeLastScrollY)) > scrollDetectEpsilon
}

func (s *Session) animatedEdgeInsets(c *ui.Context, root ui.Element, ptrX, ptrY float32, ptrOver bool) (float32, float32) {
	now := c.Now()
	if !s.edgeScrollInit {
		s.edgeScrollInit = true
		s.edgeLastScrollY = s.bodyScroll.Y
	} else if math.Abs(float64(s.bodyScroll.Y-s.edgeLastScrollY)) > scrollDetectEpsilon {
		s.edgeLastScrollY = s.bodyScroll.Y
		s.edgeScrollQuietAt = now.Add(edgeScrollSuppressWindow)
		s.hoverScrollQuietAt = now.Add(hoverScrollSuppressWindow)
		s.scrollHideHandles = true
		if ptrOver {
			s.scrollHidePointer = ui.Point{X: ptrX, Y: ptrY}
			s.scrollHidePointerSet = true
		}
	}
	if !s.hoverScrollQuietAt.IsZero() {
		if rem := s.hoverScrollQuietAt.Sub(now); rem > 0 {
			c.After(rem + 5*time.Millisecond)
		} else {
			s.hoverScrollQuietAt = time.Time{}
		}
	}
	if s.scrollHideHandles {
		if s.IsScrollingForHover(now) {
			if ptrOver {
				s.scrollHidePointer = ui.Point{X: ptrX, Y: ptrY}
				s.scrollHidePointerSet = true
			}
		} else if !ptrOver {
			s.scrollHidePointerSet = false
		} else if !s.scrollHidePointerSet || math.Hypot(float64(ptrX-s.scrollHidePointer.X), float64(ptrY-s.scrollHidePointer.Y)) >= scrollRevealPointerThreshold {
			s.scrollHideHandles = false
			s.scrollHidePointerSet = false
		}
	}
	left := bui.SpringPanelTo(root, "edgeInsetL", s.edgeInsetLeft)
	right := bui.SpringPanelTo(root, "edgeInsetR", s.edgeInsetRight)
	return left, right
}
