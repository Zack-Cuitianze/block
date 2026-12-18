//go:build !js

package editor

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"slices"
	"strconv"
	"time"

	"block/internal/media"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

type collabClipboardWatch struct {
	generation uint64 // main thread only
}

// EnableCollabClipboard completes a multi-image copy from the LAN web
// editor. Clipboard events in Chromium can write HTML but not native file
// lists. No network listener or clipboard history is involved.
func EnableCollabClipboard() {
	go pruneClipboardBatches()
	var watch collabClipboardWatch
	mygo.Clipboard.OnChanged(func() {
		watch.generation++
		watch.read(watch.generation, 0)
	})
}

func (w *collabClipboardWatch) read(seq uint64, attempt int) {
	if seq != w.generation {
		return
	}
	formats := mygo.Clipboard.Formats()
	// On macOS the change count can advance at clearContents, before
	// Chromium has registered its items. Completing the same write need
	// not cause another notification. Only retry an empty format list.
	if len(formats) == 0 && attempt < 5 {
		time.AfterFunc((10*time.Millisecond)<<attempt, func() {
			mygo.RunOnMain(func() { w.read(seq, attempt+1) })
		})
		return
	}
	token := collabClipboardToken(formats)
	if token == "" {
		return
	}
	markup, err := mygo.Clipboard.ReadFormat(transfer.HTML)
	if err != nil || len(markup) > 64<<20 {
		return
	}
	go func() {
		var batch clipboardBatch
		published := false
		if batch.fromWeb(token, markup) {
			data := clipboardFiles(batch.paths, nil, true)
			mygo.RunOnMain(func() {
				// A new native write may precede its own notification.
				if seq == w.generation && len(data.Items()) == len(batch.paths) &&
					collabClipboardToken(mygo.Clipboard.Formats()) == token {
					published = batch.publish(data) == nil
				}
			})
		}
		if !published {
			batch.discard()
		}
	}()
}

// Inspect formats first. Never request text, file paths, source URLs (which
// can contain an invitation key), or HTML from an unmarked clipboard.
func collabClipboardToken(formats []transfer.Format) string {
	if !slices.Contains(formats, transfer.HTML) || slices.Contains(formats, transfer.Text) ||
		slices.Contains(formats, transfer.PNG) || slices.Contains(formats, transfer.FileList) {
		return ""
	}
	for _, f := range formats {
		switch f {
		case "org.chromium.web-custom-data", "Chromium Web Custom MIME Data Format", "chromium/x-web-custom-data":
			raw, err := mygo.Clipboard.ReadFormat(f)
			if err == nil {
				return chromiumImageToken(raw)
			}
		}
	}
	return ""
}

// Chromium's Web Custom Data is a length-prefixed Pickle containing a
// string map. Accept only one entry with the exact clipboard.js key and
// a rand.Text() value. Strings are UTF-16LE padded to four-byte boundaries.
func chromiumImageToken(raw []byte) string {
	const key = "application/x-block-collab-images"
	const tokenLen = 26
	const value = 12 + ((2*len(key) + 3) &^ 3)
	const size = value + 4 + 2*tokenLen
	u32 := binary.LittleEndian.Uint32
	// Windows may expose a rounded allocation size after the Pickle.
	if len(raw) < size || len(raw) > size+15 || u32(raw) != uint32(size-4) || u32(raw[4:]) != 1 ||
		u32(raw[8:]) != uint32(len(key)) || u32(raw[value:]) != tokenLen {
		return ""
	}
	for i := range len(key) {
		if raw[12+2*i] != key[i] || raw[13+2*i] != 0 {
			return ""
		}
	}
	var token [tokenLen]byte
	for i := range token {
		c := raw[value+4+2*i]
		if raw[value+5+2*i] != 0 || !(c >= 'A' && c <= 'Z' || c >= '2' && c <= '7') {
			return ""
		}
		token[i] = c
	}
	return string(token[:])
}

// Treat even a matching marker as untrusted. Only unpack inline raster
// bytes from our exact fragment, never fetch URLs or forward the markup.
func (b *clipboardBatch) fromWeb(token string, markup []byte) bool {
	_, body, ok := bytes.Cut(markup, []byte(`<div data-block-copy="`+token+`" data-block-images="`))
	if !ok {
		return false
	}
	number, body, ok := bytes.Cut(body, []byte(`">`))
	if !ok || len(number) > 2 {
		return false
	}
	count, err := strconv.Atoi(string(number))
	if err != nil || count < 2 || count > maxImportedFiles {
		return false
	}
	for {
		tag, rest, ok := bytes.Cut(bytes.TrimSpace(body), []byte(">"))
		if !ok {
			return false
		}
		body = rest
		switch {
		case bytes.Equal(tag, []byte("</div")):
			return len(b.paths) == count && len(bytes.TrimSpace(bytes.TrimRight(body, "\x00"))) == 0
		case bytes.Equal(tag, []byte("<p")), bytes.HasPrefix(tag, []byte(`<p align="`)), bytes.Equal(tag, []byte("</p")):
			continue
		}
		src, ok := bytes.CutPrefix(tag, []byte(`<img src="data:`))
		if !ok || len(b.paths) >= count {
			return false
		}
		mime, src, ok := bytes.Cut(src, []byte(";base64,"))
		if !ok || len(mime) > 16 {
			return false
		}
		encoded, _, ok := bytes.Cut(src, []byte(`"`))
		if !ok || len(encoded) > base64.StdEncoding.EncodedLen(media.MaxImageBytes) {
			return false
		}
		raw := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
		n, err := base64.StdEncoding.Decode(raw, encoded)
		if err != nil || !b.add(token, raw[:n], string(mime)) {
			return false
		}
	}
}
