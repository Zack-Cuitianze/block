package theme

import "github.com/egoist/mygo/ui"

// MindMapDiffColors holds semantic colours for read-only mindmap tree diff rendering.
// Every colour is derived from Palette tokens so it adapts across Ocean Light, Ocean Dark, and Skins.
type MindMapDiffColors struct {
	// Visual hierarchy factors.
	DimAlpha     float32 // Opacity for unchanged nodes and edges so changes stand out.
	AncestorEdge float32 // Opacity for edges along ancestor paths leading to changes.
	RejectedFade float32 // Opacity for rejected changes in diff view.

	// Added node styling (+ badge, soft green surface and 1px border).
	AddBG      ui.Color
	AddBorder  ui.Color
	AddBadgeFG ui.Color
	AddEdge    ui.Color

	// Modified node styling (~ badge, soft blue surface, 1px border, struck-through old text).
	ModBG      ui.Color
	ModBorder  ui.Color
	ModBadgeFG ui.Color
	ModOldText ui.Color
	ModEdge    ui.Color

	// Deleted node styling (- badge, dashed border, struck-through text, dashed incoming edge).
	DelBG      ui.Color
	DelBorder  ui.Color
	DelBadgeFG ui.Color
	DelText    ui.Color
	DelEdge    ui.Color

	// Decision state accents (accepted checkmark / withdrawn tone).
	AcceptedBadgeFG ui.Color
	AcceptedBorder  ui.Color
	RejectedBadgeFG ui.Color

	// Hover/selected per-node vector action buttons (✓ / ✕).
	AcceptBG      ui.Color
	AcceptHoverBG ui.Color
	AcceptBorder  ui.Color
	AcceptFG      ui.Color
	AcceptHoverFG ui.Color

	RejectBG      ui.Color
	RejectHoverBG ui.Color
	RejectBorder  ui.Color
	RejectFG      ui.Color
	RejectHoverFG ui.Color

	// Multi-sheet bottom tab 5px semantic change dots.
	TabAddDot ui.Color
	TabModDot ui.Color
	TabDelDot ui.Color
}

// MindMapDiff returns the semantic diff colour set derived from Palette tokens.
func (p Palette) MindMapDiff() MindMapDiffColors {
	base := p.Paper
	modAlpha := float32(0.32)
	addBorderAlpha := float32(0.55)
	modBorderAlpha := float32(0.76)
	delBGAlpha := float32(0.68)
	dimAlpha := float32(0.42)
	if p.Dark {
		base = p.Card
		modAlpha = 0.42
		addBorderAlpha = 0.64
		modBorderAlpha = 0.85
		delBGAlpha = 0.72
		dimAlpha = 0.46
	}
	return MindMapDiffColors{
		DimAlpha:     dimAlpha,
		AncestorEdge: 0.68,
		RejectedFade: 0.38,

		AddBG:      p.DiffAddBG,
		AddBorder:  p.DiffAddFG.Alpha(addBorderAlpha),
		AddBadgeFG: p.DiffAddFG,
		AddEdge:    p.DiffAddFG.Alpha(0.75),

		ModBG:      p.SelectionBG.Alpha(modAlpha).Over(base),
		ModBorder:  p.Accent.Alpha(modBorderAlpha),
		ModBadgeFG: p.Accent,
		ModOldText: p.TextSecondary.Alpha(0.76),
		ModEdge:    p.Accent.Alpha(0.78),

		DelBG:      p.DiffDelBG.Alpha(delBGAlpha).Over(base),
		DelBorder:  p.DiffDelFG.Alpha(0.65),
		DelBadgeFG: p.DiffDelFG,
		DelText:    p.TextSecondary.Alpha(0.84),
		DelEdge:    p.DiffDelFG.Alpha(0.62),

		AcceptedBadgeFG: p.Success,
		AcceptedBorder:  p.Success.Alpha(0.42),
		RejectedBadgeFG: p.TextSecondary.Alpha(0.72),

		AcceptBG:      p.SuccessSurface.Over(p.Card),
		AcceptHoverBG: p.Success,
		AcceptBorder:  p.Success.Alpha(0.58),
		AcceptFG:      p.Success,
		AcceptHoverFG: p.AccentText,

		RejectBG:      p.DangerSurface.Over(p.Card),
		RejectHoverBG: p.Danger,
		RejectBorder:  p.Danger.Alpha(0.58),
		RejectFG:      p.Danger,
		RejectHoverFG: p.AccentText,

		TabAddDot: p.Success,
		TabModDot: p.Accent,
		TabDelDot: p.Danger,
	}
}
