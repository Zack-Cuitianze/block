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
	restore(officeContent)
	tools(*ui.Context, *TabSurface, float32)
}

// Track movement in paper coordinates, but only commit a drop inside the
// window. Losing capture can deliver a release far outside the document.
type officePointer struct {
	ui.Point
	outside bool
}

func paperPointer(c *ui.Context, frame ui.Element, scale float32) officePointer {
	x, y, _ := frame.PointerPosition()
	b := frame.Bounds()
	w, h := c.Size()
	wx, wy := b.X+x, b.Y+y
	return officePointer{ui.Point{X: x / scale, Y: y / scale}, wx < 0 || wy < 0 || wx >= w || wy >= h}
}

type officeView struct {
	charts                        map[string]*officeChart
	chartEdit                     *chartEditor
	pkg                           *office.Package
	content                       officeContent
	active, next, selected        *office.Node
	draft                         office.Draft
	historyStep                   int
	legacy, textOnly, playing     bool
	data                          []byte
	layout                        *officeLayout
	format                        officeFormatting
	show                          slidePreview
	value                         string
	focus, submit, cancel         bool
	inlineActions, awaitingLayout bool
	dirty                         atomic.Bool
	undo, redo                    []officeSnapshot
	find                          officeFind
	images                        map[string]ui.ImageSource
	recent                        []string
	pixels                        int64
}

type officeSnapshot struct {
	data            []byte
	paragraph, page int
}

func (s *TabSurface) loadOffice() error {
	ext := strings.ToLower(filepath.Ext(s.Path))
	if ext == ".doc" || ext == ".ppt" {
		return s.loadLegacyOffice()
	}
	return s.openOfficeData(s.PreviewBytes, ext)
}

func readOffice(data []byte, ext string) (*office.Package, officeContent, error) {
	pkg, err := office.Open(data, ext)
	if err != nil {
		return nil, nil, err
	}
	var content officeContent
	if ext == ".docx" {
		content, err = newWordDocument(pkg)
	} else {
		content, err = newSlideDeck(pkg)
	}
	return pkg, content, err
}

func (s *TabSurface) openOfficeData(data []byte, ext string) error {
	pkg, content, err := readOffice(data, ext)
	if err != nil {
		return err
	}
	s.office = &officeView{pkg: pkg, content: content, data: data, images: make(map[string]ui.ImageSource)}
	s.DiskFingerprint = files.TextFingerprint(string(data), false)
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
	var bitmap image.Image
	if strings.EqualFold(filepath.Ext(name), ".wmf") {
		bitmap = office.MetafilePreview(raw)
	} else {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 || int64(cfg.Width)*int64(cfg.Height) > 16<<20 {
			return nil
		}
		bitmap, _, err = image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
	}
	if bitmap == nil {
		return nil
	}
	size := bitmap.Bounds().Size()
	pixels := int64(size.X) * int64(size.Y)
	// Bound the resident previews, not the number of images in a document.
	// Leave enough room for the thumbnail rail alongside the current slide.
	if pixels > 2<<20 {
		scale := math.Sqrt(float64(2<<20) / float64(pixels))
		w, h := max(1, int(float64(size.X)*scale)), max(1, int(float64(size.Y)*scale))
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
	v.draft = office.Draft{}
	v.active = nil
	v.value = ""
	v.submit, v.cancel, v.focus = false, false, false
	v.dirty.Store(false)
}

func (s *TabSurface) finishOfficeEdit() bool { return s.saveOffice() == nil }

func (s *TabSurface) saveOffice() error {
	v := s.office
	if edit := v.chartEdit; edit != nil && edit.table != nil && edit.table.Changed() {
		if err := s.applyOfficeLayout(&officeLayout{apply: edit.table.Apply}); err != nil {
			return err
		}
		v.chartEdit = nil
		v.dirty.Store(false)
		return nil
	}
	if v.active == nil {
		return nil
	}
	if before := v.text(v.active); before != v.value {
		v.draft.Update(v.pkg, v.active, v.value, -1)
		rollback, err := v.draft.Apply(v.pkg)
		if err != nil {
			return s.officeError(err)
		}
		data, err := v.pkg.Bytes()
		if err == nil {
			err = s.persistOffice(data)
		}
		if err != nil {
			rollback()
			v.focus = true
			return s.officeError(err)
		}
		v.record(data)
		if w, ok := v.content.(*wordDocument); ok {
			w.invalidate()
		}
	}
	v.endEdit()
	s.setSourceSaveStatus("")
	return nil
}

func (s *TabSurface) officeError(err error) error {
	if edit := s.office.chartEdit; edit != nil {
		edit.message = chartEditError(err)
		return err
	}
	s.setSourceSaveStatus(sourceSaveErrorText(err))
	return err
}
func (s *TabSurface) persistOffice(data []byte) error {
	if s.office.pkg.ReadOnly || s.office.legacy {
		return errors.New(theme.Tr("此文件只读。", "This file is read-only."))
	}
	if int64(len(data)) > files.PreviewLimit {
		return errors.New(theme.Tr("编辑后文件超过 16 MiB。", "Edited file exceeds 16 MiB."))
	}
	return s.writeOfficeBytes(data)
}

// Snapshots share the immutable bytes already used by the current package.
// They also restore XML runs, relationships and object positions exactly.
func (v *officeView) snapshot() officeSnapshot {
	snap := officeSnapshot{data: v.data, paragraph: slices.Index(v.content.paragraphs(), v.selected), page: -1}
	if d, ok := v.content.(*slideDeck); ok {
		snap.page = d.current
	}
	return snap
}
func (v *officeView) record(data []byte) {
	v.undo = append(v.undo, v.snapshot())
	v.redo = nil
	left := 64 << 20
	for i := len(v.undo) - 1; i >= 0; i-- {
		left -= len(v.undo[i].data)
		if left < 0 || len(v.undo)-i > 100 {
			v.undo = slices.Clone(v.undo[i+1:])
			break
		}
	}
	v.data = data
	v.find.scanned = ""
	v.find.hits = nil
	v.find.index = 0
}

type officeLayout struct {
	apply  func(*office.Editor)
	format func(*office.Editor, *office.Node)
	after  func(officeContent)
}

// Defer structural changes until all controls in this frame have released
// their references to the old tree. A drag has one commit on pointer-up.
func (s *TabSurface) queueOfficeLayout(apply func(*office.Editor), after func(officeContent)) {
	v := s.office
	if v != nil && !v.pkg.ReadOnly && !v.legacy && !v.playing && v.layout == nil {
		v.layout = &officeLayout{apply: apply, after: after}
	}
}

func (s *TabSurface) commitOfficeLayout() {
	v := s.office
	job := v.layout
	v.layout = nil
	if job == nil || v.chartEdit != nil || !s.finishOfficeEdit() {
		return
	}
	_ = s.applyOfficeLayout(job)
}

func (s *TabSurface) applyOfficeLayout(job *officeLayout) error {
	v := s.office
	source, anchor := v.pkg, v.selected
	if job.format != nil {
		// A soft break creates new drawing runs when saved. Split and format
		// the actual saved nodes so both halves receive the selected style.
		if source.HasTextChanges() {
			i := slices.Index(v.content.paragraphs(), anchor)
			fresh, doc, err := readOffice(v.data, strings.ToLower(filepath.Ext(s.Path)))
			if err != nil || i < 0 || i >= len(doc.paragraphs()) || fresh.Text(doc.paragraphs()[i]) != v.text(anchor) {
				return s.officeError(errors.New(theme.Tr("未找到原来的文字选区。", "The text selection is no longer available.")))
			}
			source, anchor = fresh, doc.paragraphs()[i]
		}
		job.apply = func(e *office.Editor) { job.format(e, anchor) }
	}
	data, resolve, err := source.Layout(anchor, job.apply)
	if err != nil {
		return s.officeError(err)
	}
	if bytes.Equal(data, v.data) {
		return nil
	}
	pkg, content, err := readOffice(data, strings.ToLower(filepath.Ext(s.Path)))
	if err == nil {
		err = s.persistOffice(data)
	}
	if err != nil {
		return s.officeError(err)
	}
	v.record(data)
	v.restore(pkg, content, resolve(pkg))
	if job.after != nil {
		job.after(content)
	}
	s.setSourceSaveStatus("")
	return nil
}

func (v *officeView) restore(pkg *office.Package, content officeContent, selected *office.Node) {
	v.charts = nil
	v.chartEdit = nil
	previous := v.content
	v.pkg, v.content, v.selected, v.next = pkg, content, selected, nil
	v.find = officeFind{}
	v.playing = false
	v.show = slidePreview{}
	v.format = officeFormatting{}
	content.restore(previous)
}

func (s *TabSurface) officeHistory(redo bool) {
	v := s.office
	from, to := &v.undo, &v.redo
	if redo {
		from, to = to, from
	}
	if v.chartEdit != nil || v.active != nil && v.value != v.text(v.active) || v.pkg.ReadOnly || v.playing || len(*from) == 0 {
		return
	}
	i := len(*from) - 1
	target := (*from)[i]
	pkg, content, err := readOffice(target.data, strings.ToLower(filepath.Ext(s.Path)))
	if err == nil {
		err = s.persistOffice(target.data)
	}
	if err != nil {
		s.officeError(err)
		return
	}
	v.endEdit()
	*to = append(*to, v.snapshot())
	(*from)[i] = officeSnapshot{}
	*from = (*from)[:i]
	v.data = target.data
	var selected *office.Node
	if ps := content.paragraphs(); target.paragraph >= 0 && target.paragraph < len(ps) {
		selected = ps[target.paragraph]
	}
	v.restore(pkg, content, selected)
	if d, ok := content.(*slideDeck); ok {
		d.selectPage(min(len(d.pages)-1, max(0, target.page)))
	} else if selected != nil {
		content.reveal(selected)
	}
	s.setSourceSaveStatus("")
}
