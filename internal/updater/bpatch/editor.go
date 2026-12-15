package bpatch

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"block/internal/collab/webasset"
)

// OpBsdiffEditor starts its control stream with these five big-endian
// uint64s. Diff the executable with the editor expanded, but retain the
// original file sizes and SHA-256s in the operation and bundle header.
type editorDelta struct {
	BaseOffset   uint64
	BaseGzipSize uint64
	TargetOffset uint64
	RawSize      uint64
	GzipSize     uint64
}

const maxEditorSize = 64 << 20

func inflateEditor(dst io.Writer, src io.Reader) (int64, error) {
	r, err := gzip.NewReader(src)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	r.Multistream(false)
	if r.Name != webasset.EditorName() {
		return 0, errors.New("bpatch: incompatible editor gzip member")
	}
	n, err := io.Copy(dst, io.LimitReader(r, maxEditorSize+1))
	if n == 0 || n > maxEditorSize {
		return 0, errors.New("bpatch: invalid expanded editor size")
	}
	return n, err
}

// Only the release builder holds both executables in memory. An older
// client, another Go version or an unchanged member uses normal bsdiff.
func editorDiffInputs(old, next []byte) ([]byte, []byte, *editorDelta) {
	// The filename immediately follows the fixed ten-byte gzip header.
	name := []byte(webasset.EditorName() + "\x00")
	a, b := bytes.Index(old, name)-10, bytes.Index(next, name)-10
	if a < 0 || b < 0 {
		return old, next, nil
	}
	expand := func(data []byte, off int) ([]byte, int, int) {
		src := bytes.NewReader(data[off:])
		var buf bytes.Buffer
		buf.Grow(len(data) + 32<<20)
		buf.Write(data[:off])
		n, err := inflateEditor(&buf, src)
		if err != nil || uint64(buf.Len()+src.Len()) > MaxSingleFileSize {
			return nil, 0, 0
		}
		packed := len(data) - off - src.Len()
		buf.Write(data[off+packed:])
		return buf.Bytes(), int(n), packed
	}
	target, raw, size := expand(next, b)
	if target == nil || size > raw || (a+size <= len(old) && bytes.Equal(old[a:a+size], next[b:b+size])) {
		return old, next, nil
	}
	base, _, oldSize := expand(old, a)
	if base == nil {
		return old, next, nil
	}
	return base, target, &editorDelta{
		BaseOffset: uint64(a), BaseGzipSize: uint64(oldSize),
		TargetOffset: uint64(b), RawSize: uint64(raw), GzipSize: uint64(size),
	}
}

func (d *editorDelta) read(ctrl io.Reader, baseSize, targetSize uint64) error {
	if err := binary.Read(ctrl, binary.BigEndian, d); err != nil {
		return err
	}
	if d.BaseOffset >= baseSize || d.BaseGzipSize == 0 || d.BaseGzipSize > baseSize-d.BaseOffset ||
		d.TargetOffset >= targetSize || d.GzipSize == 0 || d.GzipSize > targetSize-d.TargetOffset ||
		d.RawSize < d.GzipSize || d.RawSize > maxEditorSize ||
		targetSize-d.GzipSize+d.RawSize > MaxSingleFileSize {
		return errors.New("bpatch: invalid editor region")
	}
	return nil
}

// bsdiff needs random access to the expanded base. Only the editor goes
// to temporary storage. Read both unchanged regions from the installed file.
type editorBase [3]*io.SectionReader

func (d editorDelta) expandBase(base io.ReaderAt, size int64, tmp *os.File) (editorBase, int64, error) {
	start, packed := int64(d.BaseOffset), int64(d.BaseGzipSize)
	n, err := inflateEditor(tmp, io.NewSectionReader(base, start, packed))
	if err != nil {
		return editorBase{}, 0, err
	}
	if size-packed+n > int64(MaxSingleFileSize) {
		return editorBase{}, 0, errors.New("bpatch: expanded base too large")
	}
	return editorBase{
		io.NewSectionReader(base, 0, start),
		io.NewSectionReader(tmp, 0, n),
		io.NewSectionReader(base, start+packed, size-start-packed),
	}, size - packed + n, nil
}

func (parts editorBase) ReadAt(p []byte, off int64) (int, error) {
	read := 0
	for _, part := range parts {
		if off >= part.Size() {
			off -= part.Size()
			continue
		}
		n, err := part.ReadAt(p[read:], off)
		read += n
		if read == len(p) || err != io.EOF {
			return read, err
		}
		off = 0
	}
	return read, io.EOF
}

// The output is sequential. Recreate just the gzip member on the way to
// the final SHA-256 check, without writing an expanded target to disk.
type editorWriter struct {
	dst               io.Writer
	gz                *gzip.Writer
	before, remaining int64
}

func (d editorDelta) writer(dst io.Writer) *editorWriter {
	return &editorWriter{dst: dst, gz: webasset.EditorWriter(dst), before: int64(d.TargetOffset), remaining: int64(d.RawSize)}
}

func (w *editorWriter) Write(p []byte) (int, error) {
	size := len(p)
	if w.before > 0 {
		n, err := w.dst.Write(p[:min(int64(len(p)), w.before)])
		if err != nil {
			return n, err
		}
		w.before -= int64(n)
		p = p[n:]
	}
	if len(p) > 0 && w.remaining > 0 {
		n, err := w.gz.Write(p[:min(int64(len(p)), w.remaining)])
		if err != nil {
			return size - len(p) + n, err
		}
		w.remaining -= int64(n)
		p = p[n:]
		if w.remaining == 0 {
			if err := w.gz.Close(); err != nil {
				return size - len(p), err
			}
		}
	}
	if len(p) > 0 {
		n, err := w.dst.Write(p)
		return size - len(p) + n, err
	}
	return size, nil
}
