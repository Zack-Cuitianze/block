package editor

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"block/internal/codepreview"
	"block/internal/mindmap"
	"block/internal/model"
	"block/internal/theme"
	appUi "block/internal/ui"
	"github.com/egoist/mygo/ui"
)

const (
	collabLocalEditHold  = 2500 * time.Millisecond
	collabRemoteEditHold = 3200 * time.Millisecond
)

// CollabLocalPresence carries the local user's cursor, fine-grained target, and live editing state.
type CollabLocalPresence struct {
	BlockIdx  int
	FocusOff  int
	AnchorIdx int
	AnchorOff int
	U16Head   int
	U16Anchor int
	Target    string
	Editing   bool
	Activity  string
}

// IsActivelyEditing reports whether this remote collaborator is actively typing or manipulating content.
func (p CollabPeerOverlay) IsActivelyEditing(now time.Time) bool {
	if !p.Editing {
		return false
	}
	if !p.EditingAt.IsZero() {
		return now.Sub(p.EditingAt) <= collabRemoteEditHold
	}
	if p.EditingAtMs > 0 {
		return now.UnixMilli()-p.EditingAtMs <= int64(collabRemoteEditHold/time.Millisecond)
	}
	if !p.LastSeen.IsZero() {
		return now.Sub(p.LastSeen) <= collabRemoteEditHold
	}
	return true
}

// DisplayName returns a concise human-readable collaborator name.
func (p CollabPeerOverlay) DisplayName() string {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		return theme.Tr("协作者", "Collaborator")
	}
	return truncateCollabRunes(name, 14)
}

func truncateCollabRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxRunes-1 {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// collabPulseFactor returns a smooth 0..1 sine wave for live "typing/editing" pulse indicators.
func collabPulseFactor(now time.Time) float32 {
	phase := float64(now.UnixMilli()%1200) / 1200.0 * 2.0 * math.Pi
	return float32(0.5 + 0.5*math.Sin(phase))
}

// CollabActivityLabel describes a peer's concise current action/context in Chinese/English.
func CollabActivityLabel(peer CollabPeerOverlay, contextHint string, now time.Time) string {
	editing := peer.IsActivelyEditing(now)
	if contextHint != "" {
		return contextHint
	}
	t := peer.Target
	if mmMode, ok := mindmap.ParseTargetMode(t); ok {
		switch mmMode {
		case "edit":
			return theme.Tr("编辑节点", "Editing node")
		case "outedit":
			return theme.Tr("大纲编辑", "Editing outline")
		case "link":
			return theme.Tr("编辑链接", "Editing link")
		case "drag":
			return theme.Tr("拖拽节点", "Moving node")
		case "src":
			if editing {
				return theme.Tr("正在编辑导图源码", "Editing source")
			}
			return theme.Tr("导图源码", "Source")
		case "out":
			if editing {
				return theme.Tr("正在编辑大纲", "Editing outline")
			}
			return theme.Tr("导图大纲", "Outline")
		default:
			if editing {
				return theme.Tr("编辑导图", "Editing map")
			}
			return theme.Tr("导图", "Map")
		}
	}
	switch {
	case strings.HasPrefix(t, "title:"):
		if editing {
			return theme.Tr("编辑标题", "Editing title")
		}
		return theme.Tr("标题", "Title")
	case strings.HasPrefix(t, "table:resize:"):
		return theme.Tr("调整列宽", "Resizing col")
	case strings.HasPrefix(t, "table:drag:"):
		return theme.Tr("拖动行列", "Reordering")
	case strings.HasPrefix(t, "table:"):
		if editing {
			return theme.Tr("编辑表格", "Editing table")
		}
		return ""
	case t == "image:resize":
		return theme.Tr("调整尺寸", "Resizing")
	case t == "image:crop":
		return theme.Tr("裁剪图片", "Cropping")
	case t == "image:alt":
		return theme.Tr("编辑说明", "Editing alt")
	case t == "image:lightbox" || strings.HasPrefix(t, "image:") && t != "image:select" && t != "image:size" && t != "image:more":
		return theme.Tr("灯箱查看", "Lightbox")
	case t == "video:view":
		return theme.Tr("查看视频", "Watching video")
	case t == "code:lang":
		return theme.Tr("切换语言", "Language")
	case t == "callout:menu":
		return theme.Tr("切换样式", "Callout style")
	case strings.HasPrefix(t, "annot:edit:"):
		return theme.Tr("编写批注", "Writing note")
	case strings.HasPrefix(t, "annot:"):
		return theme.Tr("查看批注", "Viewing note")
	}
	if editing {
		return theme.Tr("编写中", "Editing")
	}
	if peer.ReadOnly {
		return theme.Tr("只读", "Read-only")
	}
	return ""
}

// CollabPeerModuleSummary builds a concise multi-dimensional summary (action + module + sub-location)
// for header chips, popover rows, and off-screen indicators.
func (s *Session) CollabPeerModuleSummary(peer CollabPeerOverlay, blockIdx int, now time.Time) string {
	editing := peer.IsActivelyEditing(now)
	verb := theme.Tr("查看", "Viewing")
	if editing {
		verb = theme.Tr("正在编写", "Editing")
	}
	t := peer.Target
	switch {
	case strings.HasPrefix(t, "title:"):
		return collabAct(verb, theme.Tr("标题", "Title"))
	case strings.HasPrefix(t, "annot:edit:"):
		return theme.Tr("正在编写批注", "Editing note")
	case strings.HasPrefix(t, "annot:"):
		return theme.Tr("查看批注", "Viewing note")
	case strings.HasPrefix(t, "mm:"):
		if summary, ok := s.describeMindMapSummary(peer, blockIdx, editing); ok {
			return summary
		}
		return collabAct(verb, theme.Tr("思维导图", "Mind map"))
	case strings.HasPrefix(t, "table:"):
		if s != nil && s.doc != nil && blockIdx >= 0 && blockIdx < len(s.doc.Blocks) && s.doc.Blocks[blockIdx].Table != nil {
			tbl := s.doc.Blocks[blockIdx].Table
			if len(tbl.Rows) > 0 {
				if area, ok := parseCollabTableTarget(t, len(tbl.Rows), len(tbl.Rows[0])); ok {
					if area.r0 == area.r1 && area.c0 == area.c1 {
						return collabAct(verb, fmt.Sprintf(theme.Tr("表格 %d行%d列", "Table R%dC%d"), area.r0+1, area.c0+1))
					}
				}
			}
		}
		return collabAct(verb, theme.Tr("表格", "Table"))
	case t == "image:resize":
		return theme.Tr("正在调整图片尺寸", "Resizing image")
	case t == "image:crop":
		return theme.Tr("正在裁剪图片", "Cropping image")
	case t == "image:alt":
		return theme.Tr("正在编写图片说明", "Editing image alt")
	case t == "image:lightbox":
		return theme.Tr("在灯箱查看图片", "Viewing image")
	case strings.HasPrefix(t, "image:") && t != "image:select" && t != "image:size" && t != "image:more":
		return theme.Tr("在灯箱查看行内图", "Viewing inline image")
	case t == "video:view":
		return theme.Tr("查看视频", "Watching video")
	}

	if s == nil || s.doc == nil || blockIdx < 0 || blockIdx >= len(s.doc.Blocks) {
		return verb
	}
	b := &s.doc.Blocks[blockIdx]
	switch b.Kind {
	case model.BlockHeading1, model.BlockHeading2, model.BlockHeading3, model.BlockHeading4, model.BlockHeading5, model.BlockHeading6:
		return collabAct(verb, fmt.Sprintf("H%d", b.Kind.HeadingLevel()))
	case model.BlockTodo:
		return collabAct(verb, theme.Tr("待办", "Todo"))
	case model.BlockBullet, model.BlockNumbered:
		return collabAct(verb, theme.Tr("列表", "List"))
	case model.BlockQuote:
		return collabAct(verb, theme.Tr("引用", "Quote"))
	case model.BlockCallout:
		return collabAct(verb, theme.Tr("提示框", "Callout"))
	case model.BlockDivider:
		return collabAct(verb, theme.Tr("分割线", "Divider"))
	case model.BlockImage:
		if IsSupportedVideoPath(b.ImageSrc) {
			return collabAct(verb, theme.Tr("视频", "Video"))
		}
		return collabAct(verb, theme.Tr("图片", "Image"))
	case model.BlockTable:
		return collabAct(verb, theme.Tr("表格", "Table"))
	case model.BlockRawHTML:
		return collabAct(verb, "HTML")
	case model.BlockCode:
		if isFrontmatterBlock(blockIdx, b) {
			if key := frontmatterKeyAtOffset(b.Code, s.peerRuneOffsetInBlock(peer, blockIdx)); key != "" {
				return collabAct(verb, theme.Tr("属性 ", "Prop ")+truncateCollabRunes(key, 12))
			}
			return collabAct(verb, theme.Tr("文档属性", "Frontmatter"))
		}
		canon := codepreview.CanonicalLanguage(b.Language)
		switch canon {
		case "mindmap":
			if summary, ok := s.describeMindMapSummary(peer, blockIdx, editing); ok {
				return summary
			}
			return collabAct(verb, theme.Tr("思维导图", "Mind map"))
		case "mermaid":
			return collabAct(verb, "Mermaid")
		case "latex":
			return collabAct(verb, theme.Tr("公式", "Math"))
		case "csv":
			if row, col, ok := csvCellAtOffset(b.Code, s.peerRuneOffsetInBlock(peer, blockIdx)); ok {
				return collabAct(verb, fmt.Sprintf(theme.Tr("CSV %d行%d列", "CSV R%dC%d"), row+1, col+1))
			}
			return collabAct(verb, "CSV")
		default:
			if s.pluginPreview(canon, b.Code) != nil {
				return collabAct(verb, languageDisplayLabel(b.Language))
			}
			line := codeLineAtOffset(b.Code, s.peerRuneOffsetInBlock(peer, blockIdx))
			lbl := languageDisplayLabel(b.Language)
			if line > 0 {
				return collabAct(verb, fmt.Sprintf("%s L%d", lbl, line))
			}
			return collabAct(verb, lbl)
		}
	default:
		if _, _, ok := s.matchBlockDecorator(b); ok {
			return collabAct(verb, theme.Tr("卡片", "Card"))
		}
		return collabAct(verb, theme.Tr("正文", "Text"))
	}
}

func (s *Session) describeMindMapSummary(peer CollabPeerOverlay, blockIdx int, editing bool) (string, bool) {
	if s == nil || s.doc == nil || blockIdx < 0 || blockIdx >= len(s.doc.Blocks) {
		return "", false
	}
	b := &s.doc.Blocks[blockIdx]
	if b.Kind != model.BlockCode || codepreview.CanonicalLanguage(b.Language) != "mindmap" {
		return "", false
	}
	var (
		sum mindmap.TargetSummary
		ok  bool
	)
	if st := s.mindMapStates[b.ID]; st != nil && st.LastSource == b.Code {
		sum, ok = st.DescribeTarget(peer.Target)
	}
	if !ok {
		sum, ok = mindmap.DescribeTarget(b.Code, peer.Target)
	}
	if !ok {
		return "", false
	}
	action := theme.Tr("查看", "Viewing")
	if editing {
		action = theme.Tr("正在编写", "Editing")
	}
	switch sum.Mode {
	case "edit", "outedit":
		action = theme.Tr("正在编写", "Editing")
	case "link":
		action = theme.Tr("正在编辑", "Editing")
	case "drag":
		action = theme.Tr("正在拖拽", "Moving")
	}
	sheet := truncateCollabRunes(sum.SheetName, 10)
	if sum.HasNode && sum.NodeText != "" {
		node := truncateCollabRunes(sum.NodeText, 10)
		return collabAct(action, sheet+collabQuote(node)), true
	}
	if sheet != "" {
		return collabAct(action, theme.Tr("思维导图", "mind map")+collabQuote(sheet)), true
	}
	return collabAct(action, theme.Tr("思维导图", "mind map")), true
}

func (s *Session) peerRuneOffsetInBlock(peer CollabPeerOverlay, idx int) int {
	if s == nil || s.doc == nil || idx < 0 || idx >= len(s.doc.Blocks) || peer.Head < 0 {
		return 0
	}
	spans := s.collabBlockSpans()
	if idx >= len(spans) {
		return 0
	}
	sp := spans[idx]
	relU16 := max(peer.Head-sp.u16Start, 0)
	return collabMDU16ToPlainRune(sp.mdText, sp.plain, relU16)
}

func codeLineAtOffset(code string, runeOff int) int {
	if code == "" {
		return 1
	}
	line := 1
	i := 0
	for _, r := range code {
		if i >= runeOff {
			break
		}
		if r == '\n' {
			line++
		}
		i++
	}
	return line
}

func frontmatterKeyAtOffset(code string, runeOff int) string {
	lineNum := codeLineAtOffset(code, runeOff)
	cur := 1
	for line := range strings.SplitSeq(code, "\n") {
		if cur == lineNum {
			trimmed := strings.TrimSpace(line)
			if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
				key := strings.TrimSpace(trimmed[:colon])
				if key != "" && !strings.HasPrefix(key, "#") && !strings.HasPrefix(key, "-") {
					return key
				}
			}
			break
		}
		cur++
	}
	return ""
}

// paintCollabBadge draws a refined Ocean Paper collaborator pill badge using ui.Painter.
// Returns the final painted bounding rectangle so callers can stack multiple badges cleanly.
func paintCollabBadge(
	p *ui.Painter,
	anchorX, anchorY float32,
	clamp ui.Rect,
	peer CollabPeerOverlay,
	contextHint string,
	pal theme.Palette,
	now time.Time,
	alignRight bool,
) ui.Rect {
	if p == nil {
		return ui.Rect{}
	}
	col := theme.CollabColor(peer.ColorHex, pal)
	ink := theme.CollabBadgeForeground(col)
	editing := peer.IsActivelyEditing(now)

	spans := appUi.CollabFlagSpans(peer.DisplayName(), CollabActivityLabel(peer, contextHint, now), ink)
	tw, th := p.MeasureText(0, spans...)
	const padX float32 = 6
	const padY float32 = 2.5
	dotBlockW := float32(0)
	if editing {
		dotBlockW = 14 // animated 3-dot wave inside badge
	} else {
		dotBlockW = 8 // crisp presence dot
	}
	pillW := padX + dotBlockW + tw + padX
	pillH := max(th+padY*2, 17)

	x := anchorX
	if alignRight {
		x = anchorX - pillW
	}
	y := anchorY
	if clamp.W > 0 {
		minX := clamp.X + 2
		maxX := max(minX, clamp.X+clamp.W-pillW-2)
		x = clampFloat32(x, minX, maxX)
	}
	if clamp.H > 0 {
		minY := clamp.Y + 2
		maxY := max(minY, clamp.Y+clamp.H-pillH-2)
		y = clampFloat32(y, minY, maxY)
	}

	pillR := ui.Rect{X: x, Y: y, W: pillW, H: pillH}
	if editing {
		pulse := collabPulseFactor(now)
		halo := ui.Rect{X: pillR.X - 1.5, Y: pillR.Y - 1.5, W: pillR.W + 3, H: pillR.H + 3}
		p.Fill(halo, col.Alpha(0.16+0.16*pulse), theme.RadiusPill)
	}
	p.Fill(pillR, col, theme.RadiusPill)
	p.Stroke(pillR, theme.CollabBadgeBorder(col, pal), theme.RadiusPill, 0.75)

	cy := pillR.Y + pillR.H*0.5
	if editing {
		// Smooth 3-dot typing wave.
		basePhase := float64(now.UnixMilli()%900) / 900.0 * 2.0 * math.Pi
		for i := range 3 {
			wave := float32(0.45 + 0.55*math.Sin(basePhase-float64(i)*1.05))
			dy := -1.1 * (wave - 0.5)
			dx := pillR.X + padX + float32(i)*4.2
			p.Fill(ui.Rect{X: dx, Y: cy - 1.3 + dy, W: 2.6, H: 2.6}, ink.Alpha(0.55+0.45*wave), theme.RadiusPill)
		}
	} else {
		p.Fill(ui.Rect{X: pillR.X + padX, Y: cy - 2, W: 4, H: 4}, ink.Alpha(0.85), theme.RadiusPill)
	}
	p.RichText(pillR.X+padX+dotBlockW, cy-th*0.5, 0, spans...)
	return pillR
}

// paintCollabBadgeRow paints up to 2 peer badges side by side, collapsing overflow into a "+N" pill.
func paintCollabBadgeRow(
	p *ui.Painter,
	anchorX, anchorY float32,
	clamp ui.Rect,
	peers []CollabPeerOverlay,
	contextHintFn func(CollabPeerOverlay) string,
	pal theme.Palette,
	now time.Time,
	alignRight bool,
) {
	if p == nil || len(peers) == 0 {
		return
	}
	maxShow := 2
	show := peers
	extra := 0
	if len(peers) > maxShow {
		show = peers[:maxShow]
		extra = len(peers) - maxShow
	}
	const gap float32 = 4
	curX := anchorX
	if alignRight {
		if extra > 0 {
			extraLbl := fmt.Sprintf("+%d", extra)
			sp := ui.Span{Text: extraLbl, Size: theme.FontMicro, Weight: theme.WeightControl, Color: pal.Text}
			tw, th := p.MeasureText(0, sp)
			pw := tw + 10
			ph := max(th+5, 17)
			ex := curX - pw
			if clamp.W > 0 {
				ex = clampFloat32(ex, clamp.X+2, max(clamp.X+2, clamp.X+clamp.W-pw-2))
			}
			ey := anchorY
			if clamp.H > 0 {
				ey = clampFloat32(ey, clamp.Y+2, max(clamp.Y+2, clamp.Y+clamp.H-ph-2))
			}
			er := ui.Rect{X: ex, Y: ey, W: pw, H: ph}
			p.Fill(er, pal.Menu, theme.RadiusPill)
			p.Stroke(er, pal.Hairline, theme.RadiusPill, 1)
			p.RichText(er.X+5, er.Y+(er.H-th)*0.5, 0, sp)
			curX = er.X - gap
		}
		for i := len(show) - 1; i >= 0; i-- {
			hint := ""
			if contextHintFn != nil {
				hint = contextHintFn(show[i])
			}
			r := paintCollabBadge(p, curX, anchorY, clamp, show[i], hint, pal, now, true)
			curX = r.X - gap
		}
		return
	}
	for _, peer := range show {
		hint := ""
		if contextHintFn != nil {
			hint = contextHintFn(peer)
		}
		r := paintCollabBadge(p, curX, anchorY, clamp, peer, hint, pal, now, false)
		curX = r.X + r.W + gap
	}
	if extra > 0 {
		extraLbl := fmt.Sprintf("+%d", extra)
		sp := ui.Span{Text: extraLbl, Size: theme.FontMicro, Weight: theme.WeightControl, Color: pal.Text}
		tw, th := p.MeasureText(0, sp)
		pw := tw + 10
		ph := max(th+5, 17)
		er := ui.Rect{X: curX, Y: anchorY, W: pw, H: ph}
		if clamp.W > 0 && er.X+er.W > clamp.X+clamp.W-2 {
			er.X = max(clamp.X+2, clamp.X+clamp.W-pw-2)
		}
		p.Fill(er, pal.Menu, theme.RadiusPill)
		p.Stroke(er, pal.Hairline, theme.RadiusPill, 1)
		p.RichText(er.X+5, er.Y+(er.H-th)*0.5, 0, sp)
	}
}

// paintCollabCardFrame draws a refined soft-tinted halo + crisp border for container/object blocks.
func paintCollabCardFrame(p *ui.Painter, r ui.Rect, radius float32, peers []CollabPeerOverlay, pal theme.Palette, now time.Time, fillTint bool) {
	if p == nil || len(peers) == 0 || r.W <= 4 || r.H <= 4 {
		return
	}
	limit := min(len(peers), 3)
	for i := range limit {
		peer := peers[i]
		editing := peer.IsActivelyEditing(now)
		col := theme.CollabColor(peer.ColorHex, pal)
		inset := float32(i) * 2.0
		fr := ui.Rect{X: r.X + inset, Y: r.Y + inset, W: r.W - 2*inset, H: r.H - 2*inset}
		if fr.W <= 2 || fr.H <= 2 {
			break
		}
		rad := max(0, radius-inset*0.5)
		if i == 0 && fillTint {
			p.Fill(fr, theme.CollabSurfaceTint(peer.ColorHex, pal, editing), rad)
		}
		haloW := float32(2.5)
		if editing {
			haloW = 2.5 + 1.0*collabPulseFactor(now)
		}
		p.Stroke(fr, theme.CollabGlowColor(peer.ColorHex, pal, editing), rad, haloW)
		strokeW := float32(1.4)
		if editing {
			strokeW = 1.75
		}
		p.Stroke(fr, col, rad, strokeW)
	}
}

// paintCollabGutterRail paints a crisp 2.5px vertical presence indicator rail on the left margin of a block.
func paintCollabGutterRail(p *ui.Painter, blockRect ui.Rect, contentLeft float32, topGap float32, peers []CollabPeerOverlay, pal theme.Palette, now time.Time) {
	if p == nil || len(peers) == 0 || blockRect.H <= topGap+2 {
		return
	}
	limit := min(len(peers), 3)
	railH := max(blockRect.H-topGap-2, 14)
	railY := blockRect.Y + topGap + 1
	baseX := blockRect.X + contentLeft - 8
	for i := range limit {
		peer := peers[i]
		editing := peer.IsActivelyEditing(now)
		col := theme.CollabColor(peer.ColorHex, pal)
		rx := baseX - float32(i)*4.5
		bar := ui.Rect{X: rx, Y: railY, W: 2.5, H: railH}
		if editing {
			pulse := collabPulseFactor(now)
			p.Fill(ui.Rect{X: rx - 1.5, Y: railY - 1, W: 5.5, H: railH + 2}, col.Alpha(0.16+0.14*pulse), theme.RadiusPill)
			p.Fill(bar, col, theme.RadiusPill)
		} else {
			p.Fill(bar, col.Alpha(0.72), theme.RadiusPill)
		}
	}
}

// collabAct joins an action and its object into one phrase ("正在编写表格", "Editing Table")
// instead of a dot-separated label.
func collabAct(verb, obj string) string {
	if obj == "" {
		return verb
	}
	if theme.IsEn() || obj[0] < 0x80 {
		return verb + " " + obj
	}
	return verb + obj
}

func collabQuote(s string) string {
	if s == "" {
		return ""
	}
	return theme.Tr("「"+s+"」", " “"+s+"”")
}
