package app

import (
	"bytes"
	"errors"
	"image"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"block/internal/files"
	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
)

type officeContent interface {
	render(*ui.Context, *TabSurface)
	paragraphs() []*office.Node
	reveal(*office.Node)
}

type officeView struct {
	pkg                           *office.Package
	content                       officeContent
	active, next                  *office.Node
	value                         string
	focus, submit, cancel         bool
	inlineActions, awaitingLayout bool
	dirty                         atomic.Bool
	undo, redo                    []officeChange
	find                          officeFind
	images                        map[string]ui.ImageSource
	recent                        []string
	pixels                        int64
}

type officeChange struct {
	paragraph     *office.Node
	before, after string
}

func (s *TabSurface) loadOffice() error {
	ext := strings.ToLower(filepath.Ext(s.Path))
	pkg, err := office.Open(s.PreviewBytes, ext)
	if err != nil {
		return err
	}
	v := &officeView{pkg: pkg, images: make(map[string]ui.ImageSource)}
	if ext == ".docx" {
		v.content, err = newWordDocument(pkg)
	} else {
		v.content, err = newSlideDeck(pkg)
	}
	if err != nil {
		return err
	}
	s.office = v
	s.DiskFingerprint = files.TextFingerprint(string(s.PreviewBytes), false)
	s.PreviewBytes = nil
	return nil
}

func (v *officeView) text(p *office.Node) string    { return v.pkg.Text(p) }
func (v *officeView) runText(n *office.Node) string { return v.pkg.RunText(n) }
func (v *officeView) editing(p *office.Node) bool   { return v.active == p }

func (v *officeView) image(part, id string) ui.ImageSource {
	name := v.pkg.Rel(part, id)
	if name == "" {
		return nil
	}
	if src, ok := v.images[name]; ok {
		if i := slices.Index(v.recent, name); i > 0 {
			copy(v.recent[1:i+1], v.recent[:i])
			v.recent[0] = name
		}
		return src
	}
	v.images[name] = nil
	raw, err := v.pkg.Read(name)
	if err != nil {
		return nil
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 {
		return nil
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels > 16<<20 {
		return nil
	}
	bitmap, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	// Bound the resident previews, not the number of images in a document.
	// Leave enough room for the thumbnail rail alongside the current slide.
	if pixels > 2<<20 {
		scale := math.Sqrt(float64(2<<20) / float64(pixels))
		w, h := max(1, int(float64(cfg.Width)*scale)), max(1, int(float64(cfg.Height)*scale))
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), bitmap, bitmap.Bounds(), draw.Src, nil)
		bitmap, pixels = dst, int64(w)*int64(h)
	}
	for len(v.recent) > 0 && (v.pixels+pixels > 32<<20 || len(v.recent) >= 128) {
		last := len(v.recent) - 1
		key := v.recent[last]
		x, y := ui.ImageSize(v.images[key])
		v.pixels -= int64(x) * int64(y)
		delete(v.images, key)
		v.recent = v.recent[:last]
	}
	src := ui.NewBitmap(bitmap)
	v.images[name] = src
	v.recent = slices.Insert(v.recent, 0, name)
	v.pixels += pixels
	return src
}

func (v *officeView) endEdit() {
	v.active = nil
	v.value = ""
	v.submit, v.cancel, v.focus = false, false, false
	v.dirty.Store(false)
}

func (s *TabSurface) finishOfficeEdit() bool { return s.saveOffice() == nil }

func (s *TabSurface) saveOffice() error {
	v := s.office
	if v.active == nil {
		return nil
	}
	change := officeChange{v.active, v.text(v.active), v.value}
	if change.before != change.after {
		if err := s.writeOfficeChange(change); err != nil {
			v.focus = true
			return err
		}
		v.undo = append(v.undo, change)
		// Cap retained text as well as entry count for very long paragraphs.
		remaining := 32 << 20
		for i := len(v.undo) - 1; i >= 0; i-- {
			remaining -= len(v.undo[i].before) + len(v.undo[i].after)
			if i < len(v.undo)-1 && (remaining < 0 || len(v.undo)-i > 100) {
				v.undo = slices.Clone(v.undo[i+1:])
				break
			}
		}
		v.redo = nil
	}
	v.endEdit()
	s.setSourceSaveStatus("")
	return nil
}

// Apply the complete change or restore the last saved view. The active input
// remains available for copying or retrying after a failed conditional write.
func (s *TabSurface) writeOfficeChange(change officeChange) error {
	v := s.office
	err := v.pkg.Edit(change.paragraph, change.after)
	if err == nil {
		var data []byte
		data, err = v.pkg.Bytes()
		if err == nil && int64(len(data)) > files.PreviewLimit {
			err = errors.New(theme.Tr("编辑后文件超过 16 MiB。", "Edited file exceeds 16 MiB."))
		}
		if err == nil {
			err = s.writeOfficeBytes(data)
		}
		if err != nil {
			_ = v.pkg.Edit(change.paragraph, change.before)
		}
	}
	if err != nil {
		s.setSourceSaveStatus(sourceSaveErrorText(err))
		return err
	}
	v.find.scanned = ""
	s.setSourceSaveStatus("")
	return nil
}

func (s *TabSurface) officeHistory(redo bool) {
	v := s.office
	from, to := &v.undo, &v.redo
	if redo {
		from, to = to, from
	}
	if v.active != nil || len(*from) == 0 {
		return
	}
	i := len(*from) - 1
	change := (*from)[i]
	next := change
	if !redo {
		next.before, next.after = next.after, next.before
	}
	if s.writeOfficeChange(next) != nil {
		return
	}
	*to = append(*to, change)
	*from = (*from)[:i]
	v.content.reveal(change.paragraph)
}
