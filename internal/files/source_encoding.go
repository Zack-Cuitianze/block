package files

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"block/internal/model"
	"block/internal/theme"
	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

func sourceBOM(data []byte) (model.TextEncoding, int) {
	switch {
	case bytes.HasPrefix(data, utf8BOM):
		return model.TextEncodingUTF8, len(utf8BOM)
	case bytes.HasPrefix(data, utf16LEBOM):
		return model.TextEncodingUTF16LE, len(utf16LEBOM)
	case bytes.HasPrefix(data, utf16BEBOM):
		return model.TextEncodingUTF16BE, len(utf16BEBOM)
	}
	return model.TextEncodingUTF8, 0
}

func binaryTextError() string {
	return theme.Tr("包含二进制内容", "File contains binary data")
}

// A NUL in UTF-16 often belongs to a printable ASCII unit. Reject a large
// file early only when both byte orders contain invalid text in the prefix.
func binarySourcePrefix(data []byte, size int64) bool {
	if _, n := sourceBOM(data); n != 0 || IsBinaryPlist(data) || !hasBinaryControls(data) {
		return false
	}
	// Leave the last unit for the full read if it starts a surrogate pair.
	valid := func(order binary.ByteOrder) bool {
		head := data
		if u := order.Uint16(head[len(head)-2:]); u >= 0xd800 && u <= 0xdbff {
			head = head[:len(head)-2]
		}
		return utf16Evidence(head, order) != 0
	}
	return size%2 != 0 || !valid(binary.LittleEndian) && !valid(binary.BigEndian)
}

func binarySignature(data []byte) bool {
	kind := http.DetectContentType(data)
	return kind != "application/octet-stream" && !strings.HasPrefix(kind, "text/")
}

func invalidTextUnit(u uint16) bool {
	return u < 0x20 && u != '\t' && u != '\n' && u != '\r' || u == 0xfffe || u == 0xffff
}

// Honor explicit encodings and BOMs. Otherwise keep valid UTF-8 intact,
// then prefer exact GBK round trips over coincidental UTF-16 surrogate
// pairs. ASCII units and line breaks in UTF-16 always include a NUL.
func decodeText(data []byte, forced *model.TextEncoding) (src model.SourceFile, uncertain bool, reason string) {
	enc, skip := sourceBOM(data)
	body := data[skip:]
	src.BOM = skip != 0
	if forced != nil {
		if src.BOM && *forced != enc {
			return src, false, theme.Tr("所选编码与文件的 BOM 不符", "The selected encoding conflicts with the file BOM")
		}
		enc = *forced
	}
	if enc == model.TextEncodingUTF8 {
		controls := hasBinaryControls(body)
		if !controls && utf8.Valid(body) {
			src.Text = ownedText(body)
			return src, false, ""
		}
		if forced == nil && !src.BOM && !binarySignature(body) {
			if !controls {
				if text, ok := decodeGBK(body); ok {
					src.Text, src.Encoding = text, model.TextEncodingGBK
					return src, false, ""
				}
			}
			enc, uncertain = inferUTF16(body)
			if uncertain {
				return src, true, theme.Tr("无法确定文本编码，请在右上角“页面操作”中选择“按编码重新打开”。", "Encoding is uncertain. Choose Reopen with encoding in the Page actions menu.")
			}
		}
		if enc == model.TextEncodingUTF8 {
			if controls {
				return src, false, binaryTextError()
			}
			return src, false, theme.Tr("无法无损解码此文件", "Cannot decode this file without data loss")
		}
	}
	src.Encoding = enc
	switch enc {
	case model.TextEncodingGBK:
		var ok bool
		if src.Text, ok = decodeGBK(body); !ok {
			return src, false, theme.Tr("无法按 GBK 无损解码此文件", "Cannot decode this file as GBK without data loss")
		}
	case model.TextEncodingUTF16LE, model.TextEncodingUTF16BE:
		src.Text, reason = decodeUTF16(body, enc)
	default:
		reason = theme.Tr("不支持此编码", "Unsupported encoding")
	}
	return src, false, reason
}

// A single stray zero or just an even byte count is not a text signature.
// Require consecutive ASCII units, line separators or a surrogate pair.
// Short all-Han strings can also be valid in both orders.
func inferUTF16(data []byte) (model.TextEncoding, bool) {
	if len(data) == 0 || len(data)%2 != 0 {
		return model.TextEncodingUTF8, false
	}
	le := utf16Evidence(data, binary.LittleEndian)
	be := utf16Evidence(data, binary.BigEndian)
	if le > be && le >= 2 {
		return model.TextEncodingUTF16LE, false
	}
	if be > le && be >= 2 {
		return model.TextEncodingUTF16BE, false
	}
	return model.TextEncodingUTF8, max(le, be) > 0
}

func utf16Evidence(data []byte, order binary.ByteOrder) int {
	var prevASCII, hasBreak, hasPair, consecutive bool
	var han, punctuation, ascii, highBytes int
	for i := 0; i < len(data); i += 2 {
		u := order.Uint16(data[i:])
		if invalidTextUnit(u) {
			return 0
		}
		switch {
		case u < 0x7f:
			ascii++
			consecutive = consecutive || prevASCII
			hasBreak = hasBreak || u == '\n' || u == '\r' || u == '\t'
		case utf16.IsSurrogate(rune(u)):
			i += 2
			if i >= len(data) || utf16.DecodeRune(rune(u), rune(order.Uint16(data[i:]))) == utf8.RuneError {
				return 0
			}
			hasPair = true
		case u >= 0x4e00 && u <= 0x9fff:
			han++
			if byte(u) >= 0x80 {
				highBytes++
			}
		case u >= 0x3000 && u <= 0x303f || u >= 0xff01 && u <= 0xff60:
			punctuation++
		case !unicode.IsGraphic(rune(u)) && !unicode.In(rune(u), unicode.Cf, unicode.Co) && !unicode.IsSpace(rune(u)):
			return 0
		}
		prevASCII = u < 0x7f
	}
	switch {
	case hasBreak || hasPair:
		return 4
	case consecutive || ascii == 1 && len(data) == 2:
		return 3
	// NUL-separated ASCII can look like all Han in the opposite byte
	// order. Leave that case for explicit selection.
	case han >= 4 && (han+punctuation)*2 == len(data) &&
		(highBytes >= 2 || bytes.IndexByte(data, 0) < 0 && hasBinaryControls(data)):
		return 2
	default:
		return 1
	}
}

func decodeUTF16(data []byte, enc model.TextEncoding) (string, string) {
	var order binary.ByteOrder = binary.LittleEndian
	if enc == model.TextEncodingUTF16BE {
		order = binary.BigEndian
	}
	if len(data)%2 != 0 {
		return "", theme.Tr("不是有效的 UTF-16", "Not valid UTF-16")
	}
	var b strings.Builder
	b.Grow(len(data))
	for i := 0; i < len(data); i += 2 {
		u := order.Uint16(data[i:])
		r := rune(u)
		if utf16.IsSurrogate(r) {
			if i+2 >= len(data) {
				return "", theme.Tr("不是有效的 UTF-16", "Not valid UTF-16")
			}
			r = utf16.DecodeRune(r, rune(order.Uint16(data[i+2:])))
			if r == utf8.RuneError {
				return "", theme.Tr("不是有效的 UTF-16", "Not valid UTF-16")
			}
			i += 2
		}
		if invalidTextUnit(u) {
			return "", binaryTextError()
		}
		b.WriteRune(r)
	}
	return b.String(), ""
}

// The decoder substitutes U+FFFD for malformed input and a few byte pairs
// have non-canonical mappings. Require exact round trips in bounded chunks.
func decodeGBK(data []byte) (string, bool) {
	if hasBinaryControls(data) || bytes.IndexByte(data, 0x7f) >= 0 {
		return "", false
	}
	dec, enc := simplifiedchinese.GBK.NewDecoder(), simplifiedchinese.GBK.NewEncoder()
	var decoded, check [16 << 10]byte
	var text strings.Builder
	text.Grow(len(data))
	for len(data) > 0 {
		n, used, err := dec.Transform(decoded[:], data, true)
		if used == 0 || err != nil && err != transform.ErrShortDst {
			return "", false
		}
		written, read, err := enc.Transform(check[:], decoded[:n], true)
		if err != nil || read != n || !bytes.Equal(check[:written], data[:used]) {
			return "", false
		}
		text.Write(decoded[:n])
		data = data[used:]
	}
	return text.String(), true
}

type sourceEncoder struct {
	transform.Transformer
	gbk bool
}

func (e sourceEncoder) Transform(dst, src []byte, atEOF bool) (int, int, error) {
	n, used, err := e.Transformer.Transform(dst, src, atEOF)
	// Validate only complete input runes consumed by this transform. A
	// snapshot chunk can end in the middle of a multi-byte character.
	chunk := src[:used]
	if !utf8.Valid(chunk) || hasBinaryControls(chunk) || e.gbk && bytes.IndexByte(chunk, 0x7f) >= 0 ||
		!e.gbk && (bytes.ContainsRune(chunk, 0xfffe) || bytes.ContainsRune(chunk, 0xffff)) {
		return 0, 0, errors.New(theme.Tr("内容包含无效文本或二进制控制符，原文件未修改", "Invalid text or binary controls. The original file was not changed."))
	}
	if e.gbk && err != nil && err != transform.ErrShortSrc && err != transform.ErrShortDst {
		r, _ := utf8.DecodeRune(src[used:])
		err = fmt.Errorf(theme.Tr("GBK 无法无损保存字符 %q，原文件未修改", "GBK cannot represent %q. The original file was not changed."), r)
	}
	return n, used, err
}

// SourceTextEncoder shares the same header and lossless conversion between
// stream saves, atomic writes, recovery copies and byte counts. UTF-8 needs
// no transform.
func SourceTextEncoder(enc model.TextEncoding, bom bool) ([]byte, transform.Transformer, error) {
	var header []byte
	var encoder transform.Transformer
	switch enc {
	case model.TextEncodingUTF8:
		header = utf8BOM
	case model.TextEncodingUTF16LE:
		header = utf16LEBOM
		encoder = sourceEncoder{Transformer: textunicode.UTF16(textunicode.LittleEndian, textunicode.IgnoreBOM).NewEncoder()}
	case model.TextEncodingUTF16BE:
		header = utf16BEBOM
		encoder = sourceEncoder{Transformer: textunicode.UTF16(textunicode.BigEndian, textunicode.IgnoreBOM).NewEncoder()}
	case model.TextEncodingGBK:
		if bom {
			return nil, nil, errors.New(theme.Tr("GBK 不支持 BOM，原文件未修改", "GBK does not support a BOM. The original file was not changed."))
		}
		encoder = sourceEncoder{Transformer: simplifiedchinese.GBK.NewEncoder(), gbk: true}
	default:
		return nil, nil, errors.New(theme.Tr("不支持此编码", "Unsupported encoding"))
	}
	if !bom {
		header = nil
	}
	return bytes.Clone(header), encoder, nil
}

// EncodedSourceByteLen returns the exact disk size, or -1 if text cannot be encoded.
func EncodedSourceByteLen(text string, bom bool, enc model.TextEncoding) int64 {
	header, encoder, err := SourceTextEncoder(enc, bom)
	if err != nil {
		return -1
	}
	n := int64(len(text))
	if encoder != nil {
		n, err = io.Copy(io.Discard, transform.NewReader(strings.NewReader(text), encoder))
		if err != nil {
			return -1
		}
	}
	return int64(len(header)) + n
}

// EncodeSourceText returns nil when a lossless conversion is impossible.
func EncodeSourceText(text string, bom bool, enc model.TextEncoding) []byte {
	data, _ := encodeSourceText(text, bom, enc)
	return data
}

func encodeSourceText(text string, bom bool, enc model.TextEncoding) ([]byte, error) {
	header, encoder, err := SourceTextEncoder(enc, bom)
	if err != nil {
		return nil, err
	}
	body := []byte(text)
	if encoder != nil && len(body) > 0 {
		body, _, err = transform.Bytes(encoder, body)
		if err != nil {
			return nil, err
		}
	}
	if len(header) == 0 {
		return body, nil
	}
	return append(header, body...), nil
}

// DetectFileTextEncoding reports the editor's detected encoding. Callers
// writing an existing file must check classification and version as well.
func DetectFileTextEncoding(path string) (bool, model.TextEncoding) {
	if cf, err := ClassifyFile(path); err == nil {
		if cf.Source != nil {
			return cf.Source.BOM, cf.Source.Encoding
		}
		if cf.Kind == model.OpenKindMarkdown {
			return strings.HasPrefix(cf.Text, "\ufeff"), model.TextEncodingUTF8
		}
	}
	return false, model.TextEncodingUTF8
}

// ReopenSource reads the original verified file with an explicit codec.
// Reuse the same root, identity and complete-snapshot checks as initial open.
func ReopenSource(target model.VerifiedFileTarget, enc model.TextEncoding) (model.ClassifiedFile, error) {
	decode := func(path string, f *os.File, info os.FileInfo) (model.ClassifiedFile, error) {
		data, err := readFileSnapshot(f, info)
		if err != nil {
			return model.ClassifiedFile{}, err
		}
		if binarySignature(data) || IsBinaryPlist(data) {
			return model.ClassifiedFile{}, errors.New(binaryTextError())
		}
		cf := classifySource(path, data, &enc)
		if cf.Kind == model.OpenKindBlocked {
			return model.ClassifiedFile{}, errors.New(cf.Reason)
		}
		return cf, nil
	}
	if target.ConfineRoot != "" {
		cf, _, _, _, _, err := inspectFileInRoot(target.ConfineRoot, target.ConfineRel, target.ConfineRootInfo, target.RootIdentity, target.FileInfo, target.FileIdentity, decode)
		return cf, err
	}
	f, info, err := OpenRegularNonBlockNoFollow(target.AbsPath)
	if err != nil {
		return model.ClassifiedFile{}, err
	}
	defer f.Close()
	if target.FileInfo != nil && !os.SameFile(target.FileInfo, info) ||
		target.FileIdentity != "" && !FileIdentityMatches(info, f, target.FileIdentity) {
		return model.ClassifiedFile{}, errors.New(theme.Tr("目标文件身份已变化", "Target file identity changed"))
	}
	return decode(target.AbsPath, f, info)
}
