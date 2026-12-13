//go:build darwin

package app

import (
	"unicode/utf8"
	"unsafe"

	"block/internal/plugins"

	"github.com/ebitengine/purego/objc"
)

const (
	pbHTML            = "public.html"
	pbLegacyHTML      = "Apple HTML pasteboard type"
	pbPlainText       = "public.plain-text"
	pbLegacyText      = "NSStringPboardType"
	pbUTF16Text       = "public.utf16-plain-text"
	pbUTF16ExtText    = "public.utf16-external-plain-text"
	pbMarkdown        = "net.daringfireball.markdown"
	pbMarkdownMIME    = "text/markdown"
	pbMarkdownMyGo    = "dev.mygo.mime.746578742f6d61726b646f776e"
	pbMarkdownPublic  = "public.markdown"
	pbJPEG            = "public.jpeg"
	pbWebP            = "org.webmproject.webp"
	pbGIF             = "com.compuserve.gif"
	maxMacTIFFRawSize = 64 * 1024 * 1024
)

// readRichClipboardOnMain reads requested representations from the macOS general pasteboard.
// Must be called on the main thread.
func readRichClipboardOnMain(req plugins.ClipboardReadRequest) (plugins.ClipboardReadResult, error) {
	return readRichPasteboard(mbSend(mbClass("NSPasteboard"), "generalPasteboard"), req)
}

func readRichPasteboard(pb objc.ID, req plugins.ClipboardReadRequest) (plugins.ClipboardReadResult, error) {
	var out plugins.ClipboardReadResult
	out.AvailableFormats = []string{}
	if pb == 0 {
		return out, nil
	}
	pool := mbSend(mbClass("NSAutoreleasePool"), "new")
	defer mbSend(pool, "drain")

	var (
		hasText     bool
		hasHTML     bool
		hasMarkdown bool
		hasImage    bool
	)
	typeSet := map[string]bool{}
	if types := mbSend(pb, "types"); types != 0 {
		count := objc.Send[uint](types, objc.RegisterName("count"))
		for i := uint(0); i < count; i++ {
			name := mbGoString(mbSend(types, "objectAtIndex:", i))
			if name == "" {
				continue
			}
			typeSet[name] = true
			switch name {
			case pbText, pbPlainText, pbLegacyText, pbUTF16Text, pbUTF16ExtText:
				hasText = true
			case pbHTML, pbLegacyHTML:
				hasHTML = true
			case pbMarkdown, pbMarkdownMIME, pbMarkdownMyGo, pbMarkdownPublic:
				hasMarkdown = true
			case pbPNG, pbTIFF, pbJPEG, pbWebP, pbGIF:
				hasImage = true
			}
		}
	}
	if hasText {
		out.AvailableFormats = append(out.AvailableFormats, plugins.ClipboardFormatText)
	}
	if hasHTML {
		out.AvailableFormats = append(out.AvailableFormats, plugins.ClipboardFormatHTML)
	}
	if hasMarkdown {
		out.AvailableFormats = append(out.AvailableFormats, plugins.ClipboardFormatMarkdown)
	}
	if hasImage {
		out.AvailableFormats = append(out.AvailableFormats, plugins.ClipboardFormatImage)
	}

	if req.Text && hasText {
		text, found, err := readPasteboardText(pb, typeSet, []string{pbText, pbPlainText, pbLegacyText, pbUTF16Text, pbUTF16ExtText}, plugins.MaxClipboardTextBytes)
		if err != nil {
			return plugins.ClipboardReadResult{}, err
		}
		if found {
			out.Text = text
		}
	}
	if req.HTML && hasHTML {
		markup, found, err := readPasteboardText(pb, typeSet, []string{pbHTML, pbLegacyHTML}, plugins.MaxClipboardHTMLBytes)
		if err != nil {
			return plugins.ClipboardReadResult{}, err
		}
		if found {
			out.HTML = markup
			out.HasHTML = true
		}
	}
	if req.Markdown && hasMarkdown {
		md, found, err := readPasteboardText(pb, typeSet, []string{pbMarkdown, pbMarkdownMIME, pbMarkdownMyGo, pbMarkdownPublic}, plugins.MaxClipboardMarkdownBytes)
		if err != nil {
			return plugins.ClipboardReadResult{}, err
		}
		if found {
			out.Markdown = md
			out.HasMarkdown = true
		}
	}
	if req.Image && hasImage {
		imgBytes, imgMIME, err := readPasteboardImage(pb, typeSet)
		if err != nil {
			return plugins.ClipboardReadResult{}, err
		}
		if len(imgBytes) > 0 {
			out.ImageData = imgBytes
			out.ImageMIME = imgMIME
		}
	}
	return out, nil
}

func readPasteboardText(pb objc.ID, typeSet map[string]bool, candidates []string, maxBytes int) (string, bool, error) {
	for _, typ := range candidates {
		if !typeSet[typ] {
			continue
		}
		nsTyp := mbString(typ)
		isUTF16 := typ == pbUTF16Text || typ == pbUTF16ExtText
		rawLimit := uint(maxBytes)
		if isUTF16 {
			rawLimit = uint(maxBytes) * 4
		}
		data := mbSend(pb, "dataForType:", nsTyp)
		if data == 0 {
			continue
		}
		raw, ok, oversized := cbNSDataBytes(data, rawLimit)
		if oversized {
			return "", false, plugins.ErrClipboardTooLarge
		}
		if !ok {
			continue
		}
		if !isUTF16 && utf8.Valid(raw) {
			return string(raw), true, nil
		}
		s := mbGoString(mbSend(pb, "stringForType:", nsTyp))
		if len(s) > maxBytes {
			return "", false, plugins.ErrClipboardTooLarge
		}
		return s, true, nil
	}
	return "", false, nil
}

func readPasteboardImage(pb objc.ID, typeSet map[string]bool) ([]byte, string, error) {
	direct := []struct {
		uti  string
		mime string
	}{
		{pbPNG, "image/png"},
		{pbJPEG, "image/jpeg"},
		{pbWebP, "image/webp"},
		{pbGIF, "image/gif"},
	}
	for _, entry := range direct {
		if !typeSet[entry.uti] {
			continue
		}
		data := mbSend(pb, "dataForType:", mbString(entry.uti))
		if data == 0 {
			continue
		}
		raw, ok, oversized := cbNSDataBytes(data, uint(plugins.MaxClipboardImageBytes))
		if oversized {
			return nil, "", plugins.ErrClipboardTooLarge
		}
		if ok && len(raw) > 0 {
			return raw, entry.mime, nil
		}
	}
	if typeSet[pbTIFF] {
		tiff := mbSend(pb, "dataForType:", mbString(pbTIFF))
		if tiff != 0 {
			tiffLen := objc.Send[uint](tiff, objc.RegisterName("length"))
			if tiffLen > maxMacTIFFRawSize {
				return nil, "", plugins.ErrClipboardTooLarge
			}
			if tiffLen > 0 {
				if rep := mbSend(mbClass("NSBitmapImageRep"), "imageRepWithData:", tiff); rep != 0 {
					props := mbSend(mbClass("NSDictionary"), "dictionary")
					pngData := mbSend(rep, "representationUsingType:properties:", uint(bitmapTypePNG), props)
					raw, ok, oversized := cbNSDataBytes(pngData, uint(plugins.MaxClipboardImageBytes))
					if oversized {
						return nil, "", plugins.ErrClipboardTooLarge
					}
					if ok && len(raw) > 0 {
						return raw, "image/png", nil
					}
				}
			}
		}
	}
	return nil, "", nil
}

func cbNSDataBytes(data objc.ID, maxBytes uint) ([]byte, bool, bool) {
	if data == 0 {
		return nil, false, false
	}
	n := objc.Send[uint](data, objc.RegisterName("length"))
	if n > maxBytes {
		return nil, false, true
	}
	if n == 0 {
		return []byte{}, true, false
	}
	ptr := objc.Send[unsafe.Pointer](data, objc.RegisterName("bytes"))
	if ptr == nil {
		return nil, false, false
	}
	return append([]byte(nil), unsafe.Slice((*byte)(ptr), n)...), true, false
}
