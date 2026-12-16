package app

import (
	"path/filepath"
	"time"

	"block/internal/model"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
)

// treeDropMode is how the target row shows where a dragged item will land.
type treeDropMode uint8

const (
	treeDropNone treeDropMode = iota
	treeDropInto
	treeDropBefore
	treeDropAfter
)

// treeDrop is one resolved landing spot: where the items go on disk and which
// row shows it. Row differs from Sibling when the pointer is over blank space
// or over a row of the other kind.
type treeDrop struct {
	Dir     string // destination folder
	Sibling string // same-kind entry to land beside, empty to only move
	After   bool   // land after Sibling rather than before it

	Row   string // row drawing the feedback
	Depth int    // indent depth of the insertion line
	Mode  treeDropMode
}

type treeDragItem struct {
	Path      string
	IsDir     bool
	Paths     []string
	FilePaths []string
}

func (d treeDragItem) allPaths() []string {
	if len(d.Paths) > 0 {
		return d.Paths
	}
	if d.Path == "" {
		return nil
	}
	return []string{d.Path}
}

func (d treeDragItem) contains(cleanPath string) bool {
	for _, p := range d.allPaths() {
		if filepath.Clean(p) == cleanPath {
			return true
		}
	}
	return false
}

// kind reports whether the dragged items are folders. ok is false for a mix of
// folders and notes, which has no single position among siblings.
func (d treeDragItem) kind(p *SidebarProps) (isDir, ok bool) {
	paths := d.allPaths()
	if len(paths) <= 1 {
		return d.IsDir, len(paths) == 1
	}
	for n, path := range paths {
		cp := filepath.Clean(path)
		var e *model.FileEntry
		if i, found := p.State.treeRowIndex[cp]; found {
			e = p.State.treeRows[i].Entry
		} else {
			// A folder may have collapsed during the drag.
			e = findFileEntryByPath(p.Entries, cp)
		}
		if e == nil {
			return false, false
		}
		if n == 0 {
			isDir = e.IsDir
		} else if e.IsDir != isDir {
			return false, false
		}
	}
	return isDir, true
}

// canPlaceIn reports whether the items may live in dir, their current folder
// included. A folder never goes inside itself.
func (d treeDragItem) canPlaceIn(dir string) bool {
	paths := d.allPaths()
	if len(paths) == 0 || dir == "" {
		return false
	}
	for _, p := range paths {
		if isSameOrDescendant(dir, p) {
			return false
		}
	}
	return true
}

// resolveTreeRowDrop resolves a drag over row r with the pointer py below its top.
func resolveTreeRowDrop(p *SidebarProps, rows []flatTreeRow, r flatTreeRow, dragged treeDragItem, py, rowH float32) (treeDrop, bool) {
	path := filepath.Clean(r.Entry.Path)
	paths := dragged.allPaths()
	if len(paths) == 0 || dragged.contains(path) {
		return treeDrop{}, false
	}
	parent := filepath.Dir(path)
	isDir, uniform := dragged.kind(p)
	canPlace := uniform && dragged.canPlaceIn(parent)
	canBeside := canPlace && isDir == r.Entry.IsDir

	if r.Entry.IsDir && canMovePathsToDir(paths, path) && (!canBeside || (py > 8 && py < rowH-8)) {
		return treeDrop{Dir: path, Row: r.Entry.Path, Depth: r.Depth, Mode: treeDropInto}, true
	}
	if canBeside {
		d := treeDrop{Dir: parent, Sibling: path, After: py >= rowH*0.5, Row: r.Entry.Path, Depth: r.Depth, Mode: treeDropBefore}
		if d.After {
			d.Mode = treeDropAfter
			// An open folder ends below its last visible child.
			if r.Expanded {
				if i := p.State.findFlatRowIndex(rows, path); i >= 0 {
					for i+1 < len(rows) && rows[i+1].Depth > r.Depth {
						i++
					}
					d.Row = rows[i].Entry.Path
				}
			}
		}
		return d, true
	}
	// Folders sit above notes, so a folder over a note lands after the last folder there.
	if canPlace && isDir && !r.Entry.IsDir {
		return resolveTreeEndDrop(p, rows, dragged, parent, r.Depth)
	}
	return treeDrop{}, false
}

// resolveTreeEndDrop resolves landing after the last same-kind entry of dir,
// whose direct children are at the given depth.
func resolveTreeEndDrop(p *SidebarProps, rows []flatTreeRow, dragged treeDragItem, dir string, depth int) (treeDrop, bool) {
	if len(rows) == 0 || !dragged.canPlaceIn(dir) {
		return treeDrop{}, false
	}
	dir = filepath.Clean(dir)
	moves := canMovePathsToDir(dragged.allPaths(), dir)
	isDir, uniform := dragged.kind(p)
	if !uniform && !moves {
		return treeDrop{}, false
	}
	d := treeDrop{Dir: dir, After: true, Depth: depth, Row: rows[len(rows)-1].Entry.Path, Mode: treeDropAfter}
	if !uniform {
		return d, true
	}
	siblings, _ := entriesInDir(p.ActiveNotebook, p.Entries, dir)
	firstNote := ""
	blockedTail := false
	for i := range siblings {
		e := &siblings[i]
		if !e.IsDir && firstNote == "" {
			firstNote = e.Path
		}
		if e.IsDir != isDir {
			continue
		}
		if cp := filepath.Clean(e.Path); dragged.contains(cp) {
			blockedTail = true
		} else {
			d.Sibling = cp
			blockedTail = false
		}
	}
	// Already last there: nothing would change.
	if !moves && (d.Sibling == "" || (blockedTail && len(dragged.allPaths()) == 1)) {
		return treeDrop{}, false
	}
	if isDir && firstNote != "" {
		d.Row, d.Mode = firstNote, treeDropBefore
	}
	return d, true
}

// setDrop shows d. Rows built earlier in this frame catch up in the next one.
func (s *SidebarUIState) setDrop(c *ui.Context, d treeDrop) {
	if s.drop != d {
		s.drop = d
		c.Invalidate()
	}
}

// springOpenFolder opens a collapsed folder the drag rests on.
func (s *SidebarUIState) springOpenFolder(c *ui.Context, r flatTreeRow, d treeDrop) {
	dir := filepath.Clean(r.Entry.Path)
	if d.Mode != treeDropInto || r.Expanded {
		if s.HoverExpandDir == dir {
			s.HoverExpandDir = ""
			s.HoverExpandSince = time.Time{}
		}
		return
	}
	now := c.Now()
	if s.HoverExpandDir != dir {
		s.HoverExpandDir = dir
		s.HoverExpandSince = now
		c.After(treeHoverExpandDelay)
		return
	}
	if wait := treeHoverExpandDelay - now.Sub(s.HoverExpandSince); wait > 0 {
		c.After(wait + 16*time.Millisecond)
		return
	}
	s.ToggleDir(r.Entry.Path)
	s.HoverExpandDir = ""
	s.HoverExpandSince = time.Time{}
	c.Invalidate()
}

// commitTreeDrop moves and orders the dropped items in one step.
func commitTreeDrop(p SidebarProps, dragged treeDragItem, d treeDrop) {
	if d.Mode == treeDropNone || d.Dir == "" {
		return
	}
	if d.Sibling == "" || p.OnPlaceItems == nil {
		sidebarMoveItems(p, dragged.allPaths(), d.Dir)
		return
	}
	p.OnPlaceItems(dragged.allPaths(), d.Dir, d.Sibling, d.After)
}

func drawTreeDropLine(pt *ui.Painter, row ui.Rect, d treeDrop, accent ui.Color) {
	y := row.Y
	if d.Mode == treeDropAfter {
		y = row.Y + row.H - 2
	}
	indent := theme.TreeRowPadLeft + float32(d.Depth)*theme.TreeIndentStep
	pt.Fill(ui.Rect{X: row.X + indent, Y: y, W: max(row.W-indent-6, 16), H: 2}, accent, 1)
}
