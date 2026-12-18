package bpatch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/klauspost/compress/zstd"
)

// Chunk patches use the normal literal/symlink operations. Literals are a
// sequence of independent Zstandard frames. The trailer is the installer
// fingerprint, then (offset, length, SHA-256 of frame) records and a uint32
// index length, all big endian. FromSHA256 authenticates this index instead
// of a specific old executable. The complete patch digest is still required.
const (
	chunkRecordSize = 8 + sha256.Size
	maxIndexSize    = 4 << 20
	maxChunkSize    = 64 << 10
)

type chunkIndex []byte

var ErrIncompatibleInstaller = errors.New("bpatch: incompatible installer")

// A rolling Gear hash puts boundaries back in sync after insertions. Use the
// same table and compression settings on the build machine and the client.
var gear = func() (t [256]uint64) {
	for i := range t {
		z := uint64(i) + 0x9e3779b97f4a7c15
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		t[i] = z ^ (z >> 31)
	}
	return
}()

func nextChunk(b []byte) int {
	var h uint64
	for i := 4096; i < len(b); i++ {
		h = (h << 1) + gear[b[i]]
		if h&16383 == 0 {
			return i + 1
		}
	}
	return len(b)
}

func walkFrames(ctx context.Context, path string, visit func(raw, frame []byte, hash [32]byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(maxChunkSize),
		zstd.WithEncoderLevel(zstd.SpeedBetterCompression), zstd.WithEncoderCRC(false), zstd.WithZeroFrames(true))
	if err != nil {
		return err
	}
	defer enc.Close()
	r := bufio.NewReaderSize(f, maxChunkSize)
	var frame []byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		buf, err := r.Peek(maxChunkSize)
		if err != nil && err != io.EOF {
			return err
		}
		if len(buf) == 0 && frame != nil {
			return nil
		}
		n := nextChunk(buf)
		frame = enc.EncodeAll(buf[:n], frame[:0])
		if err := visit(buf[:n], frame, sha256.Sum256(frame)); err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		_, _ = r.Discard(n)
	}
}

func (index *chunkIndex) writeLiteral(f *os.File, w *bufio.Writer, op plannedOp) error {
	if _, err := w.Write(op.targetSHA[:]); err != nil {
		return err
	}
	if err := writeUint64(w, op.rawSize); err != nil {
		return err
	}
	if err := writeUint64(w, 0); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	start, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	off := start
	err = packChunkFrames(op, func(frame []byte, reusable bool) error {
		if off+int64(len(frame)) > int64(MaxCompressedSize) || len(*index)+chunkRecordSize+32 > maxIndexSize {
			return errors.New("bpatch: chunk patch exceeds size limit")
		}
		if reusable {
			hash := sha256.Sum256(frame)
			*index = binary.BigEndian.AppendUint32(*index, uint32(off))
			*index = binary.BigEndian.AppendUint32(*index, uint32(len(frame)))
			*index = append(*index, hash[:]...)
		}
		off += int64(len(frame))
		_, err := w.Write(frame)
		return err
	})
	if err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, err = f.WriteAt(binary.BigEndian.AppendUint64(nil, uint64(off-start)), start-8)
	return err
}

func (index chunkIndex) finish(f *os.File, hdr *Header, installer [32]byte) error {
	raw := append(installer[:], index...)
	hdr.FromSHA256 = sha256.Sum256(raw)
	if _, err := f.Write(raw); err != nil {
		return err
	}
	if err := writeUint32(f, uint32(len(raw))); err != nil {
		return err
	}
	_, err := f.WriteAt(hdr.FromSHA256[:], 16)
	return err
}

func IndexSize(tail []byte, size int64) (int64, error) {
	if len(tail) < 4 {
		return 0, io.ErrUnexpectedEOF
	}
	n := int64(binary.BigEndian.Uint32(tail[len(tail)-4:]))
	if n < 32+chunkRecordSize || n > maxIndexSize || (n-32)%chunkRecordSize != 0 || n+4+HeaderSize >= size {
		return 0, errors.New("bpatch: invalid chunk index length")
	}
	return n + 4, nil
}

func (c *patchCursor) checkBase(h Header, path string) error {
	if h.Codec == CodecChunks {
		var tail [4]byte
		if _, err := c.file.ReadAt(tail[:], c.size-4); err != nil {
			return err
		}
		n, err := IndexSize(tail[:], c.size)
		if err != nil {
			return err
		}
		c.size -= n
		index := make([]byte, n-4)
		if _, err := c.file.ReadAt(index, c.size); err != nil {
			return err
		}
		if sha256.Sum256(index) != h.FromSHA256 {
			return errors.New("bpatch: chunk index checksum mismatch")
		}
		return nil
	}
	hash := HashFile
	if h.Kind == KindMacBundle {
		hash = HashMacBundleBase
	}
	sum, _, err := hash(path)
	if err != nil {
		return fmt.Errorf("bpatch: hash base: %w", err)
	}
	if sum != h.FromSHA256 {
		return fmt.Errorf("bpatch: base sha256 mismatch: got %x, want %s", sum, h.FromHex())
	}
	return nil
}

// ByteRange is half-open. Keep the largest reusable spans to avoid turning
// a fragmented update into thousands of HTTP requests.
type ByteRange struct{ Start, End int64 }

// ReuseChunks fills a private staging file from matching local frames and
// returns the gaps. Only caller-supplied installation paths are read, never
// paths from a remote index. A changed encoder can only cause a cache miss.
func ReuseChunks(ctx context.Context, dst *os.File, base string, h Header, installer [32]byte, size int64, tail []byte, fullSize int64) ([]ByteRange, error) {
	n, err := IndexSize(tail, size)
	if err != nil {
		return nil, err
	}
	start := size - int64(len(tail))
	if h.Codec != CodecChunks || start < 0 || int64(len(tail)) < n {
		return nil, errors.New("bpatch: incomplete chunk index")
	}
	index := tail[int64(len(tail))-n : len(tail)-4]
	if sha256.Sum256(index) != h.FromSHA256 {
		return nil, errors.New("bpatch: mismatched chunk index")
	}
	if !bytes.Equal(index[:32], installer[:]) {
		return nil, ErrIncompatibleInstaller
	}
	if _, err := dst.WriteAt(tail, start); err != nil {
		return nil, err
	}

	wanted := make(map[[32]byte][]ByteRange)
	prev := int64(HeaderSize)
	for b := index[32:]; len(b) > 0; b = b[chunkRecordSize:] {
		off := int64(binary.BigEndian.Uint32(b))
		length := int64(binary.BigEndian.Uint32(b[4:]))
		if off < prev || length < 1 || length > 2*maxChunkSize || off+length > size-n {
			return nil, errors.New("bpatch: invalid chunk position")
		}
		prev = off + length
		if off < start {
			key := [32]byte(b[8:chunkRecordSize])
			wanted[key] = append(wanted[key], ByteRange{off, prev})
		}
	}

	paths := []string{base}
	if h.Kind == KindMacBundle {
		paths = nil
		for _, name := range []string{macBundleMainBinaryRel, "Contents/Resources/AppIcon.icns", "Contents/Resources/DocumentIcon.icns"} {
			if path, err := resolveSafeBaseRegularFile(base, name); err == nil {
				paths = append(paths, path)
			}
		}
	}
	var hits []ByteRange
	for _, path := range paths {
		err = walkFrames(ctx, path, func(_ []byte, frame []byte, key [32]byte) error {
			locs := wanted[key]
			for _, loc := range locs {
				if int64(len(frame)) != loc.End-loc.Start {
					return errors.New("bpatch: frame length mismatch")
				}
				loc.End = min(loc.End, start)
				if _, err := dst.WriteAt(frame[:loc.End-loc.Start], loc.Start); err != nil {
					return err
				}
				hits = append(hits, loc)
			}
			if len(locs) != 0 {
				delete(wanted, key)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Start < hits[j].Start })
	spans := hits[:0]
	for _, hit := range hits {
		if k := len(spans); k > 0 && spans[k-1].End == hit.Start {
			spans[k-1].End = hit.End
		} else {
			spans = append(spans, hit)
		}
	}
	// Normally use at most 16 requests. If discarding the smaller hits would
	// force a full download, keep enough to beat it, up to 64 requests.
	// With no fullSize, reproduce the first indexed clients' transfer plan.
	const usualSpans, maxSpans = 15, 63
	if len(spans) > usualSpans {
		sort.Slice(spans, func(i, j int) bool { return spans[i].End-spans[i].Start > spans[j].End-spans[j].Start })
		transfer, keep := size, 0
		for keep < min(len(spans), maxSpans) && (keep < usualSpans || (fullSize > 0 && transfer >= fullSize)) {
			transfer -= spans[keep].End - spans[keep].Start
			keep++
		}
		spans = spans[:keep]
		sort.Slice(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })
	}
	var gaps []ByteRange
	var pos int64
	for _, span := range spans {
		if span.Start > pos {
			gaps = append(gaps, ByteRange{pos, span.Start})
		}
		pos = span.End
	}
	if pos < start {
		gaps = append(gaps, ByteRange{pos, start})
	}
	return gaps, nil
}
