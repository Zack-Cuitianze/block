package app

import (
	"bytes"
	"crypto/rand"
	"errors"
	"image"
	"path"
	"strings"

	"block/internal/files"
	"block/internal/office"
	"block/internal/theme"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Shape, picture and table frames share non-visual metadata but require
// different tag names and a different order for blipFill and the transform.
func slideNewFrame(e *office.Editor, tree *office.Node, kind, id, title string) (*office.Node, *office.Node) {
	n := e.Insert(tree, tree.Child("extLst"), "p:"+strings.ToLower(kind[:1])+kind[1:])
	nv := e.Append(n, "p:nv"+kind+"Pr")
	meta := e.Append(nv, "p:cNvPr")
	e.SetAttr(meta, "id", id)
	e.SetAttr(meta, "name", title)
	opts := e.Append(nv, "p:cNv"+kind+"Pr")
	e.Append(nv, "p:nvPr")
	return n, opts
}

func slideNewTransform(e *office.Editor, xf *office.Node, rect ui.Rect) {
	off, ext := e.Append(xf, "a:off"), e.Append(xf, "a:ext")
	e.SetAttr(off, "x", slideUnits(rect.X))
	e.SetAttr(off, "y", slideUnits(rect.Y))
	e.SetAttr(ext, "cx", slideUnits(rect.W))
	e.SetAttr(ext, "cy", slideUnits(rect.H))
}

func slideNewProperties(e *office.Editor, n *office.Node, rect ui.Rect, geometry string) *office.Node {
	prop := e.Append(n, "p:spPr")
	slideNewTransform(e, e.Append(prop, "a:xfrm"), rect)
	geom := e.Append(prop, "a:prstGeom")
	e.SetAttr(geom, "prst", geometry)
	e.Append(geom, "a:avLst")
	return prop
}

func slideNewText(e *office.Editor, body *office.Node, color, size string) {
	e.SetAttr(e.Append(body, "a:bodyPr"), "anchor", "ctr")
	e.Append(body, "a:lstStyle")
	pp := e.Append(e.Append(body, "a:p"), "a:pPr")
	e.SetAttr(pp, "algn", "ctr")
	e.Append(pp, "a:buNone")
	def := e.Append(pp, "a:defRPr")
	e.SetAttr(def, "sz", size)
	e.SetAttr(e.Append(e.Append(def, "a:solidFill"), "a:schemeClr"), "val", color)
}

func (w *slideDeck) insertObject(s *TabSurface, geometry string) {
	title := theme.Tr("形状", "Shape")
	text := geometry == "text"
	rect := ui.Rect{W: w.width * 0.28, H: w.height * 0.26}
	if text {
		title = theme.Tr("文本框", "Text Box")
		geometry = "rect"
		rect.W, rect.H = w.width*0.42, min(w.height/2, max(w.height*0.12, 40))
	}
	w.addObject(s, title, rect, text, func(e *office.Editor, tree *office.Node, id, title string, r ui.Rect) {
		n, opts := slideNewFrame(e, tree, "Sp", id, title)
		prop := slideNewProperties(e, n, r, geometry)
		color := "lt1"
		if text {
			e.SetAttr(opts, "txBox", "1")
			color = "tx1"
			e.Append(prop, "a:noFill")
		} else {
			e.SetAttr(e.Append(e.Append(prop, "a:solidFill"), "a:schemeClr"), "val", "accent1")
		}
		e.Append(e.Append(prop, "a:ln"), "a:noFill")
		slideNewText(e, e.Append(n, "p:txBody"), color, "2200")
	})
}

func (w *slideDeck) insertTable(s *TabSurface) {
	rect := ui.Rect{W: w.width * .6, H: w.height * .3}
	w.addObject(s, theme.Tr("表格", "Table"), rect, true, func(e *office.Editor, tree *office.Node, id, title string, r ui.Rect) {
		n, _ := slideNewFrame(e, tree, "GraphicFrame", id, title)
		slideNewTransform(e, e.Append(n, "p:xfrm"), r)
		data := e.Append(e.Append(n, "a:graphic"), "a:graphicData")
		e.SetAttr(data, "uri", strings.TrimSuffix(data.Space, "/main")+"/table")
		tbl := e.Append(data, "a:tbl")
		e.Append(tbl, "a:tblPr")
		grid := e.Append(tbl, "a:tblGrid")
		for range 3 {
			e.SetAttr(e.Append(grid, "a:gridCol"), "w", slideUnits(r.W/3))
		}
		for i := range 3 {
			row := e.Append(tbl, "a:tr")
			e.SetAttr(row, "h", slideUnits(r.H/3))
			ink, bg := "tx1", "lt1"
			if i == 0 {
				ink, bg = "lt1", "accent1"
			}
			for range 3 {
				cell := e.Append(row, "a:tc")
				slideNewText(e, e.Append(cell, "a:txBody"), ink, "1600")
				props := e.Append(cell, "a:tcPr")
				e.SetAttr(props, "anchor", "ctr")
				for _, line := range []string{"a:lnL", "a:lnR", "a:lnT", "a:lnB"} {
					edge := e.Append(props, line)
					e.SetAttr(edge, "w", slideUnits(.6))
					e.SetAttr(e.Append(e.Append(edge, "a:solidFill"), "a:schemeClr"), "val", "lt2")
				}
				e.SetAttr(e.Append(e.Append(props, "a:solidFill"), "a:schemeClr"), "val", bg)
			}
		}
	})
}

// Paste the original image bytes as a new internal media part. Never resolve a
// clipboard URL or replace an existing part which another slide could share.
func (w *slideDeck) pastePicture(s *TabSurface, svc ui.Services) {
	if !w.editEnabled(s) {
		return
	}
	raw := svc.ReadClipboardData(transfer.PNG, "image/jpeg", "image/gif")
	for _, format := range []transfer.Format{transfer.PNG, "image/jpeg", "image/gif"} {
		data, err := raw.Read(format)
		if err != nil || len(data) == 0 || int64(len(data)) > files.PreviewLimit {
			continue
		}
		cfg, kind, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || kind != "png" && kind != "jpeg" && kind != "gif" || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 || int64(cfg.Width)*int64(cfg.Height) > 16<<20 {
			continue
		}
		if _, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			continue
		}
		iw, ih := float32(cfg.Width), float32(cfg.Height)
		scale := min(.75, w.width*.7/iw, w.height*.7/ih)
		w.addObject(s, theme.Tr("图片", "Picture"), ui.Rect{W: iw * scale, H: ih * scale}, false, func(e *office.Editor, tree *office.Node, id, title string, r ui.Rect) {
			rels, err := w.pkg.XML(path.Join(path.Dir(tree.Part), "_rels", path.Base(tree.Part)+".rels"))
			if err != nil {
				e.Fail(err)
				return
			}
			types, err := w.pkg.XML("[Content_Types].xml")
			if err != nil {
				e.Fail(err)
				return
			}
			rid := "rIdBlock" + rand.Text()
			file := path.Join(path.Dir(w.pkg.Main), "media", rid+"."+kind)
			e.AddPart(file, data)
			rel := e.Append(rels, "Relationship")
			e.SetAttr(rel, "xmlns", rels.Space)
			e.SetAttr(rel, "Id", rid)
			e.SetAttr(rel, "Target", "/"+file)
			e.SetAttr(rel, "Type", strings.TrimSuffix(strings.Replace(tree.Space, "/presentationml/", "/officeDocument/", 1), "/main")+"/relationships/image")
			typ := e.Append(types, "Override")
			e.SetAttr(typ, "xmlns", types.Space)
			e.SetAttr(typ, "PartName", "/"+file)
			e.SetAttr(typ, "ContentType", "image/"+kind)
			n, opts := slideNewFrame(e, tree, "Pic", id, title)
			e.SetAttr(e.Append(opts, "a:picLocks"), "noChangeAspect", "1")
			fill := e.Append(n, "p:blipFill")
			e.SetAttr(e.Append(fill, "a:blip"), "r:embed", rid)
			e.Append(e.Append(fill, "a:stretch"), "a:fillRect")
			slideNewProperties(e, n, r, "rect")
		})
		return
	}
	s.officeError(errors.New(theme.Tr("请复制一张可预览的 PNG、JPEG 或 GIF 图片。", "Copy a supported PNG, JPEG or GIF image first.")))
}
