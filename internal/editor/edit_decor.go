package editor

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	bui "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	annotFlashHold = 240 * time.Millisecond
	annotFlashFade = 360 * time.Millisecond
)

func (s *Session) annotationFlashAlpha(c *ui.Context) float32 {
	if s.annotFlashID == "" {
		return 0
	}
	if s.annotFlashAt.IsZero() {
		s.annotFlashAt = c.Now()
	}
	elapsed := c.Now().Sub(s.annotFlashAt)
	if elapsed < annotFlashHold {
		c.After(annotFlashHold - elapsed)
		return 1
	}
	if elapsed >= annotFlashHold+annotFlashFade {
		s.annotFlashID = ""
		s.annotFlashAt = time.Time{}
		return 0
	}
	c.AnimationFrame()
	return 1 - float32(elapsed-annotFlashHold)/float32(annotFlashFade)
}

// editLayout is retained on Session for compatibility and lightweight geometry helpers.
type editLayout struct {
	layout *ui.TextLayout
}

type caretBlinkState struct {
	block model.BlockID
	pos   int
}

// blockHighlightBands computes non-layout-splitting highlight bands (annotations, find matches,
// and block selections) so neither unfocused RichText nor focused RichInput ever splits Span
// padding or shifts glyph positions.
func (s *Session) blockHighlightBands(idx int, b *model.Block, pal theme.Palette, includeSelection bool) []bui.RichBand {
	var out []bui.RichBand

	for _, ann := range s.annotations {
		if !isAnnotationVisible(ann) {
			continue
		}
		lo, hi, ok := s.annotationBlockRange(ann, idx)
		if !ok {
			continue
		}
		fill := pal.AnnotationBG
		if ann.ID == s.activeAnnotID || ann.ID == s.hoveredAnnotID || ann.ID == s.editingAnnotID {
			fill = pal.AnnotationActive
		} else if ann.ID == s.annotFlashID && s.annotFlashAlpha > 0 {
			fill = pal.AnnotationBG.Mix(pal.AnnotationActive, s.annotFlashAlpha)
		}
		out = append(out, bui.RichBand{
			Start:    lo,
			End:      hi,
			Fill:     fill,
			Radius:   theme.RadiusXS,
			TintOver: true,
		})
	}

	matches, first := s.findMatchesForBlock(idx)
	if len(matches) != 0 {
		base := bui.RichBand{Fill: pal.FindMatch, Radius: theme.RadiusXS, TintOver: true}
		active, ring := pal.FindActive, pal.FindRing
		if len(matches) > 512 {
			base.Start, base.End = matches[0].StartRune, matches[len(matches)-1].EndRune
			group := base
			rev := s.docRev
			group.Group = &bui.RichBandGroup{Visible: func(lo, hi int) []bui.RichBand {
				if s.docRev != rev {
					return nil
				}
				current, first := s.findMatchesForBlock(idx)
				start := sort.Search(len(current), func(i int) bool { return current[i].EndRune > lo })
				end := sort.Search(len(current), func(i int) bool { return current[i].StartRune >= hi })
				if start >= end {
					return nil
				}
				return appendFindBands(nil, current[start:end], s.findCurrent-first-start, base, active, ring)
			}}
			out = append(out, group)
		} else {
			out = appendFindBands(out, matches, s.findCurrent-first, base, active, ring)
		}
	}

	if includeSelection {
		if selLo, selHi, _, selOk := s.blockSelectionSpanRange(idx); selOk && selHi > selLo {
			if s.toolbarPop == "comment" {
				out = append(out, bui.RichBand{
					Start:     selLo,
					End:       selHi,
					Fill:      pal.AnnotationBG,
					Underline: pal.AnnotationActive,
					Radius:    theme.RadiusXS,
					TintOver:  true,
				})
			} else {
				out = append(out, bui.RichBand{
					Start:        selLo,
					End:          selHi,
					Fill:         pal.EditorSelectionBG(),
					Radius:       theme.EditorSelectionRadius,
					PadX:         theme.EditorSelectionPadX,
					FullLineBand: true,
					TintOver:     true,
				})
			}
		}
	}
	if extra := s.collabHighlightBands(idx, b, pal); len(extra) > 0 {
		out = append(out, extra...)
	}
	return out
}

func appendFindBands(out []bui.RichBand, matches []findMatch, active int, base bui.RichBand, fill, ring ui.Color) []bui.RichBand {
	if out == nil {
		out = make([]bui.RichBand, 0, len(matches))
	}
	for i, m := range matches {
		bd := base
		bd.Start, bd.End = m.StartRune, m.EndRune
		if i == active {
			bd.Fill, bd.Ring = fill, ring
		}
		out = append(out, bd)
	}
	return out
}

type spanDecorations struct {
	links     []bui.RichLinkRange
	code      []bui.RichCodeRange
	opaque    [][2]int
	hasChipBG bool
}

// Text, table cells and their cached display spans use the same rune
// offsets. Count each run once and preserve named background precedence.
func collectDecorations(spans []model.Span, baseSize float32, dark bool) spanDecorations {
	return spanDecorations{}.collect(spans, baseSize, dark)
}

// Retain only buffers in proportion to the current input. In particular,
// discard old link URLs when a large paste is undone.
func decorationBuffer[T any](spare []T, n int) []T {
	if n == 0 {
		return nil
	}
	if cap(spare) < n || cap(spare) > 2*n {
		return make([]T, 0, n)
	}
	if len(spare) > n {
		clear(spare[n:])
	}
	return spare[:0]
}

func (spare spanDecorations) collect(spans []model.Span, baseSize float32, dark bool) (out spanDecorations) {
	const chip = model.MarkCode | model.MarkMath
	if len(spans) == 0 || len(spans) == 1 && spans[0].Link == "" && spans[0].BGColor == "" && spans[0].Marks&chip == 0 {
		return out
	}
	if len(spans) > 128 {
		// Reserve only the kinds in use. Growing the three slices
		// incrementally copies megabytes on heavily annotated text.
		links, colors, chips := 0, 0, 0
		for i := range spans {
			sp := &spans[i]
			if sp.Link != "" && !strings.HasPrefix(sp.Link, inlinePathLinkPrefix) && sp.Text != "" {
				links++
			}
			if sp.BGColor != "" {
				out.hasChipBG = true
				if sp.BGColor != "default" && sp.Text != "" {
					colors++
				}
			}
			if sp.Marks&chip != 0 {
				chips++
			}
		}
		if links+colors+chips == 0 {
			return out
		}
		out.links = decorationBuffer(spare.links, links)
		out.opaque = decorationBuffer(spare.opaque, colors)
		out.code = decorationBuffer(spare.code, chips)
	}
	padX, padY, radius := inlineCodeMetrics(baseSize)
	pos := 0
	for i := range spans {
		sp := &spans[i]
		out.hasChipBG = out.hasChipBG || sp.Marks&chip != 0 || sp.BGColor != ""
		if sp.Text == "" {
			continue
		}
		start := pos
		pos += utf8.RuneCountInString(sp.Text)
		if sp.Link != "" && !strings.HasPrefix(sp.Link, inlinePathLinkPrefix) {
			out.links = append(out.links, bui.RichLinkRange{Start: start, End: pos, URL: sp.Link})
		}
		if sp.BGColor != "" && sp.BGColor != "default" {
			out.opaque = append(out.opaque, [2]int{start, pos})
		}
		if sp.Marks&chip == 0 {
			continue
		}
		if _, named := theme.ResolveNamedBG(sp.BGColor, dark); named {
			continue
		}
		if m := len(out.code); m > 0 && out.code[m-1].End == start {
			out.code[m-1].End = pos
		} else {
			out.code = append(out.code, bui.RichCodeRange{Start: start, End: pos, PadX: padX, PadY: padY, Radius: radius})
		}
	}
	return out
}
type spanDecorations struct {
	links []bui.RichLinkRange
	code []bui.RichCodeRange
	opaque [][2]int
	hasChipBG bool
}

// Text, table cells and their cached display spans use the same rune
// offsets. Count each run once and preserve named background precedence.
func collectDecorations(spans []model.Span, baseSize float32, dark bool) (out spanDecorations) {
	const chip = model.MarkCode | model.MarkMath
	if len(spans)==0 || len(spans)==1 && spans[0].Link=="" && spans[0].BGColor=="" && spans[0].Marks&chip==0 {
		return out
	}
	if len(spans)>128 {
		// Reserve only the kinds in use. Growing the three slices
		// incrementally copies megabytes on heavily annotated text.
		links, colors, chips:=0,0,0
		for i:=range spans {
			sp:=&spans[i]
			if sp.Link!="" && !strings.HasPrefix(sp.Link,inlinePathLinkPrefix) && sp.Text!="" { links++ }
			if sp.BGColor!="" {
				out.hasChipBG=true
				if sp.BGColor!="default" && sp.Text!=""{colors++}
			}
			if sp.Marks&chip!=0 { chips++ }
		}
		if links+colors+chips==0{return out}
		if links>0{out.links=make([]bui.RichLinkRange,0,links)}
		if colors>0{out.opaque=make([][2]int,0,colors)}
		if chips>0{out.code=make([]bui.RichCodeRange,0,chips)}
	}
	padX, padY, radius := inlineCodeMetrics(baseSize)
	pos:=0
	for i:=range spans {
		sp:=&spans[i]
		out.hasChipBG=out.hasChipBG || sp.Marks&chip!=0 || sp.BGColor!=""
		if sp.Text=="" { continue }
		start:=pos
		pos+=utf8.RuneCountInString(sp.Text)
		if sp.Link!="" && !strings.HasPrefix(sp.Link,inlinePathLinkPrefix) {
			out.links=append(out.links,bui.RichLinkRange{Start:start,End:pos,URL:sp.Link})
		}
		if sp.BGColor!="" && sp.BGColor!="default" {
			out.opaque=append(out.opaque,[2]int{start,pos})
		}
		if sp.Marks&chip==0 {continue}
		if _,named:=theme.ResolveNamedBG(sp.BGColor,dark);named{continue}
		if m:=len(out.code);m>0 && out.code[m-1].End==start {
			out.code[m-1].End=pos
		}else{
			out.code=append(out.code,bui.RichCodeRange{Start:start,End:pos,PadX:padX,PadY:padY,Radius:radius})
		}
	}
	return out
}
