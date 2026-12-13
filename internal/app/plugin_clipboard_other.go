//go:build !darwin

package app

import (
	"errors"

	"block/internal/plugins"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// readRichClipboardOnMain reads requested representations via mygo.Clipboard on Windows and Linux.
// Must be called on the main thread.
func readRichClipboardOnMain(req plugins.ClipboardReadRequest) (plugins.ClipboardReadResult, error) {
	var out plugins.ClipboardReadResult
	var (
		hasText     bool
		hasHTML     bool
		hasMarkdown bool
		hasImage    bool
	)
	for _, f := range mygo.Clipboard.Formats() {
		switch f {
		case transfer.Text:
			hasText = true
		case transfer.HTML:
			hasHTML = true
		case transfer.Markdown:
			hasMarkdown = true
		case transfer.PNG, transfer.Format("image/jpeg"), transfer.Format("image/webp"), transfer.Format("image/gif"):
			hasImage = true
		}
	}

	if req.Text {
		raw, err := mygo.Clipboard.ReadFormat(transfer.Text)
		if err != nil && !errors.Is(err, transfer.ErrFormat) {
			return plugins.ClipboardReadResult{}, err
		}
		if err == nil {
			if len(raw) > plugins.MaxClipboardTextBytes {
				return plugins.ClipboardReadResult{}, plugins.ErrClipboardTooLarge
			}
			out.Text = string(raw)
			hasText = true
		}
	}
	if req.HTML {
		raw, err := mygo.Clipboard.ReadFormat(transfer.HTML)
		if err != nil && !errors.Is(err, transfer.ErrFormat) {
			return plugins.ClipboardReadResult{}, err
		}
		if err == nil {
			if len(raw) > plugins.MaxClipboardHTMLBytes {
				return plugins.ClipboardReadResult{}, plugins.ErrClipboardTooLarge
			}
			out.HTML = string(raw)
			out.HasHTML = true
			hasHTML = true
		}
	}
	if req.Markdown {
		raw, err := mygo.Clipboard.ReadFormat(transfer.Markdown)
		if err != nil && !errors.Is(err, transfer.ErrFormat) {
			return plugins.ClipboardReadResult{}, err
		}
		if err == nil {
			if len(raw) > plugins.MaxClipboardMarkdownBytes {
				return plugins.ClipboardReadResult{}, plugins.ErrClipboardTooLarge
			}
			out.Markdown = string(raw)
			out.HasMarkdown = true
			hasMarkdown = true
		}
	}
	if req.Image {
		imageCandidates := []struct {
			format transfer.Format
			mime   string
		}{
			{transfer.PNG, "image/png"},
			{transfer.Format("image/jpeg"), "image/jpeg"},
			{transfer.Format("image/webp"), "image/webp"},
			{transfer.Format("image/gif"), "image/gif"},
		}
		for _, cand := range imageCandidates {
			raw, err := mygo.Clipboard.ReadFormat(cand.format)
			if errors.Is(err, transfer.ErrFormat) {
				continue
			}
			if err != nil {
				return plugins.ClipboardReadResult{}, err
			}
			if len(raw) == 0 {
				continue
			}
			if len(raw) > plugins.MaxClipboardImageBytes {
				return plugins.ClipboardReadResult{}, plugins.ErrClipboardTooLarge
			}
			out.ImageData = raw
			out.ImageMIME = cand.mime
			hasImage = true
			break
		}
	}

	out.AvailableFormats = make([]string, 0, 4)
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
	return out, nil
}
