package bpatch

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	Magic      = "BPATCH01"
	HeaderSize = 80

	CodecBrotli uint8 = 1
	CodecXZ     uint8 = 2
	CodecChunks uint8 = 3

	KindFile      uint8 = 1
	KindMacBundle uint8 = 2

	FormatBrotli = "bpatch-br-v1"
	FormatXZ     = "bpatch-xz-v1"
	FormatChunks = "bpatch-chunks-v1"
	// Reserved in the existing delta asset namespace. No specific base is required.
	ChunkBaseline = "0.0.0"

	OpCopyLocal    uint8 = 1
	OpWriteLiteral uint8 = 2
	OpBsdiffFile   uint8 = 3
	OpSymlink      uint8 = 4
	OpBsdiffEditor uint8 = 5

	// Safety limits against malformed patches or decompression bombs.
	MaxSingleFileSize uint64 = 512 << 20 // 512 MiB
	MaxCompressedSize uint64 = 512 << 20 // 512 MiB
	MaxOpCount        uint32 = 100_000
	MaxXZDictCap      int64  = 32 << 20 // 32 MiB
	MaxRelPathLen            = 4096
	MaxLinkTargetLen         = 4096
)

// Header is the 80-byte self-describing big-endian BPATCH01 header.
type Header struct {
	Codec      uint8
	Kind       uint8
	Flags      uint16
	FromSHA256 [32]byte
	ToSHA256   [32]byte
}

// FormatName returns the canonical feed format string for the header codec.
func (h Header) FormatName() string {
	switch h.Codec {
	case CodecBrotli:
		return FormatBrotli
	case CodecXZ:
		return FormatXZ
	case CodecChunks:
		return FormatChunks
	default:
		return ""
	}
}

// FromHex returns the lowercase 64-character hex string of FromSHA256.
func (h Header) FromHex() string {
	return hex.EncodeToString(h.FromSHA256[:])
}

// ToHex returns the lowercase 64-character hex string of ToSHA256.
func (h Header) ToHex() string {
	return hex.EncodeToString(h.ToSHA256[:])
}

// MarshalBinary encodes the header into its canonical 80-byte representation.
func (h Header) MarshalBinary() ([]byte, error) {
	if err := validateHeaderFields(h); err != nil {
		return nil, err
	}
	buf := make([]byte, HeaderSize)
	copy(buf[0:8], Magic)
	buf[8] = h.Codec
	buf[9] = h.Kind
	binary.BigEndian.PutUint16(buf[10:12], h.Flags)
	binary.BigEndian.PutUint32(buf[12:16], 0) // Reserved
	copy(buf[16:48], h.FromSHA256[:])
	copy(buf[48:80], h.ToSHA256[:])
	return buf, nil
}

func validateHeaderFields(h Header) error {
	if h.Codec != CodecBrotli && h.Codec != CodecXZ && h.Codec != CodecChunks {
		return fmt.Errorf("bpatch: unsupported codec %d", h.Codec)
	}
	if h.Kind != KindFile && h.Kind != KindMacBundle {
		return fmt.Errorf("bpatch: unsupported kind %d", h.Kind)
	}
	if h.Flags != 0 {
		return fmt.Errorf("bpatch: unsupported flags 0x%04x", h.Flags)
	}
	return nil
}

// ParseHeader reads and validates an 80-byte BPATCH01 header from r.
func ParseHeader(r io.Reader) (Header, error) {
	var raw [HeaderSize]byte
	if _, err := io.ReadFull(r, raw[:]); err != nil {
		return Header{}, fmt.Errorf("bpatch: read header: %w", err)
	}
	if string(raw[0:8]) != Magic {
		return Header{}, fmt.Errorf("bpatch: invalid magic %q", string(raw[0:8]))
	}
	var h Header
	h.Codec = raw[8]
	h.Kind = raw[9]
	h.Flags = binary.BigEndian.Uint16(raw[10:12])
	reserved := binary.BigEndian.Uint32(raw[12:16])
	if reserved != 0 {
		return Header{}, fmt.Errorf("bpatch: non-zero reserved header field 0x%08x", reserved)
	}
	copy(h.FromSHA256[:], raw[16:48])
	copy(h.ToSHA256[:], raw[48:80])
	if err := validateHeaderFields(h); err != nil {
		return Header{}, err
	}
	return h, nil
}

// ReadHeaderFile opens path and parses its 80-byte BPATCH01 header.
func ReadHeaderFile(path string) (Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return Header{}, err
	}
	defer f.Close()
	return ParseHeader(f)
}

func checkExpectedHeader(actual Header, expected *Header, requiredKind uint8) error {
	if actual.Kind != requiredKind {
		return fmt.Errorf("bpatch: header kind mismatch: got %d, want %d", actual.Kind, requiredKind)
	}
	if expected == nil {
		return nil
	}
	if expected.Codec != 0 && actual.Codec != expected.Codec {
		return fmt.Errorf("bpatch: header codec mismatch: got %d, want %d", actual.Codec, expected.Codec)
	}
	if expected.Kind != 0 && actual.Kind != expected.Kind {
		return fmt.Errorf("bpatch: expected kind mismatch: got %d, want %d", actual.Kind, expected.Kind)
	}
	var zero [32]byte
	if expected.FromSHA256 != zero && actual.FromSHA256 != expected.FromSHA256 {
		return fmt.Errorf("bpatch: header from_sha256 mismatch: got %s, want %s", actual.FromHex(), expected.FromHex())
	}
	if expected.ToSHA256 != zero && actual.ToSHA256 != expected.ToSHA256 {
		return fmt.Errorf("bpatch: header to_sha256 mismatch: got %s, want %s", actual.ToHex(), expected.ToHex())
	}
	return nil
}

// validateSafeRelPath enforces slash-normalized relative paths without traversal.
func validateSafeRelPath(rel string) error {
	if rel == "" {
		return errors.New("bpatch: empty relative path")
	}
	if len(rel) > MaxRelPathLen {
		return fmt.Errorf("bpatch: relative path too long (%d bytes)", len(rel))
	}
	if !utf8.ValidString(rel) {
		return errors.New("bpatch: relative path is not valid UTF-8")
	}
	if strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return fmt.Errorf("bpatch: illegal character in path %q", rel)
	}
	if strings.HasPrefix(rel, "/") || strings.HasSuffix(rel, "/") {
		return fmt.Errorf("bpatch: path must not start or end with '/': %q", rel)
	}
	// Reject Windows drive prefix like "C:foo"
	if len(rel) >= 2 && rel[1] == ':' {
		return fmt.Errorf("bpatch: drive prefix not allowed in path %q", rel)
	}
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("bpatch: unsafe path segment %q in %q", seg, rel)
		}
	}
	return nil
}

// validateSafeSymlinkTarget ensures symlink targets stay relative and inside the bundle root.
func validateSafeSymlinkTarget(relPath, target string) error {
	if target == "" {
		return errors.New("bpatch: empty symlink target")
	}
	if len(target) > MaxLinkTargetLen {
		return fmt.Errorf("bpatch: symlink target too long (%d bytes)", len(target))
	}
	if !utf8.ValidString(target) {
		return errors.New("bpatch: symlink target is not valid UTF-8")
	}
	if strings.ContainsRune(target, 0) || strings.ContainsRune(target, '\\') {
		return fmt.Errorf("bpatch: illegal character in symlink target %q", target)
	}
	if strings.HasPrefix(target, "/") {
		return fmt.Errorf("bpatch: absolute symlink target not allowed: %q", target)
	}
	if len(target) >= 2 && target[1] == ':' {
		return fmt.Errorf("bpatch: drive prefix not allowed in symlink target %q", target)
	}
	dir := path.Dir(relPath)
	if dir == "." {
		dir = ""
	}
	joined := path.Clean(path.Join(dir, target))
	if joined == ".." || strings.HasPrefix(joined, "../") || strings.HasPrefix(joined, "/") {
		return fmt.Errorf("bpatch: symlink %q -> %q escapes bundle root", relPath, target)
	}
	return nil
}

// offtout encodes a signed 64-bit integer in standard bsdiff sign-magnitude little-endian format.
func offtout(x int64, buf []byte) {
	var y uint64
	if x < 0 {
		y = uint64(-x)
	} else {
		y = uint64(x)
	}
	binary.LittleEndian.PutUint64(buf, y)
	if x < 0 {
		buf[7] |= 0x80
	}
}

// offtin decodes a standard bsdiff sign-magnitude little-endian 64-bit integer.
func offtin(buf []byte) int64 {
	y := binary.LittleEndian.Uint64(buf)
	neg := (y & (1 << 63)) != 0
	mag := y &^ (1 << 63)
	if neg {
		return -int64(mag)
	}
	return int64(mag)
}

func writeUint8(w io.Writer, v uint8) error {
	var b [1]byte
	b[0] = v
	_, err := w.Write(b[:])
	return err
}

func writeUint16(w io.Writer, v uint16) error {
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], v)
	_, err := w.Write(b[:])
	return err
}

func writeUint32(w io.Writer, v uint32) error {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	_, err := w.Write(b[:])
	return err
}

func writeUint64(w io.Writer, v uint64) error {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	_, err := w.Write(b[:])
	return err
}

func writeString16(w io.Writer, s string) error {
	if len(s) > 0xFFFF {
		return fmt.Errorf("bpatch: string exceeds uint16 length (%d)", len(s))
	}
	if err := writeUint16(w, uint16(len(s))); err != nil {
		return err
	}
	if len(s) == 0 {
		return nil
	}
	_, err := io.WriteString(w, s)
	return err
}

// patchCursor tracks exact byte position while reading metadata sequentially from an *os.File.
type patchCursor struct {
	file *os.File
	off  int64
	size int64
}

func (c *patchCursor) readFull(dst []byte) error {
	n := int64(len(dst))
	if n > c.size-c.off {
		return io.ErrUnexpectedEOF
	}
	readN, err := c.file.ReadAt(dst, c.off)
	if err != nil && !(err == io.EOF && readN == len(dst)) {
		return err
	}
	if readN != len(dst) {
		return io.ErrUnexpectedEOF
	}
	c.off += n
	return nil
}

func (c *patchCursor) readUint8() (uint8, error) {
	var b [1]byte
	if err := c.readFull(b[:]); err != nil {
		return 0, err
	}
	return b[0], nil
}

func (c *patchCursor) readUint16() (uint16, error) {
	var b [2]byte
	if err := c.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b[:]), nil
}

func (c *patchCursor) readUint32() (uint32, error) {
	var b [4]byte
	if err := c.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]), nil
}

func (c *patchCursor) readUint64() (uint64, error) {
	var b [8]byte
	if err := c.readFull(b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b[:]), nil
}

func (c *patchCursor) readString16(maxLen int) (string, error) {
	n, err := c.readUint16()
	if err != nil {
		return "", err
	}
	if int(n) > maxLen {
		return "", fmt.Errorf("bpatch: string length %d exceeds limit %d", n, maxLen)
	}
	buf := make([]byte, n)
	if err := c.readFull(buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func (c *patchCursor) readHash() ([32]byte, error) {
	var h [32]byte
	if err := c.readFull(h[:]); err != nil {
		return h, err
	}
	return h, nil
}

func (c *patchCursor) reserveSection(length uint64, limit uint64) (int64, int64, error) {
	if length > limit {
		return 0, 0, fmt.Errorf("bpatch: section length %d exceeds limit %d", length, limit)
	}
	rem := uint64(c.size - c.off)
	if length > rem {
		return 0, 0, io.ErrUnexpectedEOF
	}
	start := c.off
	c.off += int64(length)
	return start, int64(length), nil
}
