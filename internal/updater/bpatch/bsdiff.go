package bpatch

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"encoding/binary"
	"errors"
	"fmt"
	"index/suffixarray"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

type bsdiffStreams struct {
	editor    bool
	dir       string
	ctrlPath  string
	diffPath  string
	extraPath string
	ctrlSize  int64
	diffSize  int64
	extraSize int64
}

func (s *bsdiffStreams) operation() uint8 {
	if s.editor {
		return OpBsdiffEditor
	}
	return OpBsdiffFile
}

func (s *bsdiffStreams) Close() {
	if s != nil && s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
}

// generateBsdiff produces uncompressed bsdiff ctrl/diff/extra temp files for basePath -> targetPath.
// engine may be "", "auto" (hdiffz -> bsdiff -> go), "hdiffz", "bsdiff", "fast" or "go".
func generateBsdiff(basePath, targetPath, engine string) (*bsdiffStreams, error) {
	if engine == "" {
		engine = "auto"
	}

	tmpDir, err := os.MkdirTemp("", "bpatch-bsdiff-*")
	if err != nil {
		return nil, err
	}
	streams := &bsdiffStreams{
		dir:       tmpDir,
		ctrlPath:  filepath.Join(tmpDir, "ctrl.raw"),
		diffPath:  filepath.Join(tmpDir, "diff.raw"),
		extraPath: filepath.Join(tmpDir, "extra.raw"),
	}

	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			streams.Close()
		}
	}()

	switch engine {
	case "auto":
		if tryExternalBsdiff("hdiffz", []string{"-BSD"}, basePath, targetPath, streams) == nil {
			cleanupOnErr = false
			return streams, nil
		}
		if tryExternalBsdiff("bsdiff", nil, basePath, targetPath, streams) == nil {
			cleanupOnErr = false
			return streams, nil
		}
		if err := generateBsdiffGo(basePath, targetPath, streams, false); err != nil {
			return nil, err
		}
		cleanupOnErr = false
		return streams, nil
	case "hdiffz":
		if err := tryExternalBsdiff("hdiffz", []string{"-BSD"}, basePath, targetPath, streams); err != nil {
			return nil, err
		}
		cleanupOnErr = false
		return streams, nil
	case "bsdiff":
		if err := tryExternalBsdiff("bsdiff", nil, basePath, targetPath, streams); err != nil {
			return nil, err
		}
		cleanupOnErr = false
		return streams, nil
	case "go", "fast":
		if err := generateBsdiffGo(basePath, targetPath, streams, engine == "fast"); err != nil {
			return nil, err
		}
		cleanupOnErr = false
		return streams, nil
	default:
		return nil, fmt.Errorf("bpatch: unknown diff engine %q", engine)
	}
}

func tryExternalBsdiff(binName string, prefixArgs []string, basePath, targetPath string, out *bsdiffStreams) error {
	binPath, err := exec.LookPath(binName)
	if err != nil {
		return err
	}
	bsdiffOut := filepath.Join(out.dir, "ext.bsdiff")
	defer os.Remove(bsdiffOut)

	args := append(append([]string{}, prefixArgs...), basePath, targetPath, bsdiffOut)
	cmd := exec.Command(binPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s failed: %w (%s)", binName, err, stderr.String())
	}

	return unpackBSDIFF40(bsdiffOut, out)
}

func unpackBSDIFF40(patchPath string, out *bsdiffStreams) error {
	f, err := os.Open(patchPath)
	if err != nil {
		return err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return err
	}
	fileSize := fi.Size()
	if fileSize < 32 {
		return errors.New("bpatch: BSDIFF40 file too short")
	}

	var hdr [32]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return err
	}
	if string(hdr[0:8]) != "BSDIFF40" {
		return fmt.Errorf("bpatch: unexpected external diff magic %q", string(hdr[0:8]))
	}
	ctrlBZLen := offtin(hdr[8:16])
	diffBZLen := offtin(hdr[16:24])
	newSize := offtin(hdr[24:32])
	if ctrlBZLen < 0 || diffBZLen < 0 || newSize < 0 || 32+ctrlBZLen+diffBZLen > fileSize {
		return errors.New("bpatch: corrupt BSDIFF40 header lengths")
	}
	extraBZLen := fileSize - (32 + ctrlBZLen + diffBZLen)

	var errCtrl, errDiff, errExtra error
	out.ctrlSize, errCtrl = extractBzip2Section(f, 32, ctrlBZLen, out.ctrlPath)
	if errCtrl != nil {
		return fmt.Errorf("bpatch: unpack BSDIFF40 ctrl: %w", errCtrl)
	}
	out.diffSize, errDiff = extractBzip2Section(f, 32+ctrlBZLen, diffBZLen, out.diffPath)
	if errDiff != nil {
		return fmt.Errorf("bpatch: unpack BSDIFF40 diff: %w", errDiff)
	}
	out.extraSize, errExtra = extractBzip2Section(f, 32+ctrlBZLen+diffBZLen, extraBZLen, out.extraPath)
	if errExtra != nil {
		return fmt.Errorf("bpatch: unpack BSDIFF40 extra: %w", errExtra)
	}
	return nil
}

func extractBzip2Section(f *os.File, off, length int64, dstPath string) (int64, error) {
	dst, err := os.Create(dstPath)
	if err != nil {
		return 0, err
	}
	defer func() {
		if dst != nil {
			dst.Close()
		}
	}()
	sr := io.NewSectionReader(f, off, length)
	bz := bzip2.NewReader(sr)
	buf := make([]byte, 64*1024)
	n, err := io.CopyBuffer(dst, bz, buf)
	if err != nil {
		return 0, err
	}
	if err := dst.Close(); err != nil {
		dst = nil
		return 0, err
	}
	dst = nil
	return n, nil
}

// generateBsdiffGo computes a classic Colin Percival bsdiff in pure Go using
// either a sampled index or Go's SA-IS suffix array (with qsufsort fallback).
func generateBsdiffGo(basePath, targetPath string, out *bsdiffStreams, fast bool) error {
	oldData, err := os.ReadFile(basePath)
	if err != nil {
		return err
	}
	newData, err := os.ReadFile(targetPath)
	if err != nil {
		return err
	}

	ctrlF, err := os.Create(out.ctrlPath)
	if err != nil {
		return err
	}
	defer ctrlF.Close()

	diffF, err := os.Create(out.diffPath)
	if err != nil {
		return err
	}
	defer diffF.Close()

	extraF, err := os.Create(out.extraPath)
	if err != nil {
		return err
	}
	defer extraF.Close()

	ctrlW := bufio.NewWriterSize(ctrlF, 64*1024)
	diffW := bufio.NewWriterSize(diffF, 64*1024)
	extraW := bufio.NewWriterSize(extraF, 64*1024)

	var ctrlN, diffN, extraN int64

	oldData, newData, editor := editorDiffInputs(oldData, newData)
	if editor != nil {
		if err := binary.Write(ctrlW, binary.BigEndian, editor); err != nil {
			return err
		}
		ctrlN = int64(binary.Size(editor))
		out.editor = true
	}

	oldSize := len(oldData)
	newSize := len(newData)

	var search func([]byte) (int, int)
	if fast {
		search = sampledMatches(oldData)
	} else {
		sa := buildSuffixArray(oldData)
		search = func(target []byte) (int, int) { return searchSuffix(sa, oldData, target) }
	}

	// A better match can move the base cursor repeatedly without producing
	// bytes. Fold those seeks into the previous tuple: deployed readers
	// reject long runs of zero-progress tuples. Only an initial seek can
	// need its own tuple.
	var ctrlBuf [24]byte
	var add, copyLen, seek int64
	flushCtrl := func() error {
		if add == 0 && copyLen == 0 && seek == 0 {
			return nil
		}
		offtout(add, ctrlBuf[0:8])
		offtout(copyLen, ctrlBuf[8:16])
		offtout(seek, ctrlBuf[16:24])
		if _, err := ctrlW.Write(ctrlBuf[:]); err != nil {
			return err
		}
		ctrlN += 24
		return nil
	}
	scan, matchLen, pos := 0, 0, 0
	lastScan, lastPos, lastOffset := 0, 0, 0

	for scan < newSize {
		oldScore := 0
		scan += matchLen
		for scsc := scan; scan < newSize; scan++ {
			pos, matchLen = search(newData[scan:])
			for ; scsc < scan+matchLen; scsc++ {
				if scsc+lastOffset >= 0 && scsc+lastOffset < oldSize && oldData[scsc+lastOffset] == newData[scsc] {
					oldScore++
				}
			}
			if (matchLen == oldScore && matchLen != 0) || matchLen > oldScore+8 {
				break
			}
			if scan+lastOffset >= 0 && scan+lastOffset < oldSize && oldData[scan+lastOffset] == newData[scan] {
				oldScore--
			}
		}

		if matchLen != oldScore || scan == newSize {
			s, sf, lenf := 0, 0, 0
			for i := 0; lastScan+i < scan && lastPos+i < oldSize; {
				if oldData[lastPos+i] == newData[lastScan+i] {
					s++
				}
				i++
				if s*2-i > sf*2-lenf {
					sf = s
					lenf = i
				}
			}

			lenb := 0
			if scan < newSize {
				s, sb := 0, 0
				for i := 1; scan >= lastScan+i && pos >= i; i++ {
					if oldData[pos-i] == newData[scan-i] {
						s++
					}
					if s*2-i > sb*2-lenb {
						sb = s
						lenb = i
					}
				}
			}

			if lastScan+lenf > scan-lenb {
				overlap := (lastScan + lenf) - (scan - lenb)
				s, ss, lens := 0, 0, 0
				for i := 0; i < overlap; i++ {
					if newData[lastScan+lenf-overlap+i] == oldData[lastPos+lenf-overlap+i] {
						s++
					}
					if newData[scan-lenb+i] == oldData[pos-lenb+i] {
						s--
					}
					if s > ss {
						ss = s
						lens = i + 1
					}
				}
				lenf += lens - overlap
				lenb -= lens
			}

			for i := 0; i < lenf; i++ {
				if err := diffW.WriteByte(newData[lastScan+i] - oldData[lastPos+i]); err != nil {
					return err
				}
			}
			diffN += int64(lenf)

			extraLen := (scan - lenb) - (lastScan + lenf)
			if extraLen > 0 {
				if _, err := extraW.Write(newData[lastScan+lenf : scan-lenb]); err != nil {
					return err
				}
				extraN += int64(extraLen)
			}

			if lenf != 0 || extraLen != 0 {
				if err := flushCtrl(); err != nil {
					return err
				}
				add, copyLen, seek = int64(lenf), int64(extraLen), 0
			}
			seek += int64((pos - lenb) - (lastPos + lenf))

			lastScan = scan - lenb
			lastPos = pos - lenb
			lastOffset = pos - scan
		}
	}

	if err := flushCtrl(); err != nil {
		return err
	}
	if err := ctrlW.Flush(); err != nil {
		return err
	}
	if err := diffW.Flush(); err != nil {
		return err
	}
	if err := extraW.Flush(); err != nil {
		return err
	}
	if err := ctrlF.Close(); err != nil {
		return err
	}
	if err := diffF.Close(); err != nil {
		return err
	}
	if err := extraF.Close(); err != nil {
		return err
	}

	out.ctrlSize = ctrlN
	out.diffSize = diffN
	out.extraSize = extraN
	return nil
}

// A sampled match index makes it practical to ship direct patches with the
// installers. Collisions only affect compression: every match is byte-checked
// and the same bsdiff streams and post-build verification are used.
func sampledMatches(base []byte) func([]byte) (int, int) {
	const bits = 23
	index := make([]int32, 1<<bits)
	key := func(b []byte) uint64 {
		return (binary.LittleEndian.Uint64(b) * 0x9e3779b185ebca87) >> (64 - bits)
	}
	for i := 0; i+8 <= len(base); i += 8 {
		index[key(base[i:])] = int32(i)
	}
	return func(target []byte) (int, int) {
		if len(target) < 8 {
			return 0, 0
		}
		i := int(index[key(target)])
		if len(base)-i < 8 || binary.LittleEndian.Uint64(base[i:]) != binary.LittleEndian.Uint64(target) {
			return 0, 0
		}
		return i, commonPrefixLen(base[i:], target)
	}
}

// buildSuffixArray uses Go's O(N) SA-IS index/suffixarray and extracts the raw []int32 table
// via streaming Index.Write decoding (zero extra copy of data), falling back to qsufsort if needed.
func buildSuffixArray(data []byte) []int32 {
	if sa, ok := extractStdlibSuffixArray(data); ok {
		return sa
	}
	return qsufsort(data)
}

type saStreamDecoder struct {
	expectedN int
	sa        []int32
	count     int

	state     int // 0=read dataLen(10), 1=skip data, 2=read chunkLen(10), 3=read chunkBody
	skipRem   int
	hdrBuf    [binary.MaxVarintLen64]byte
	hdrPos    int
	chunkBuf  []byte
	chunkNeed int
	chunkPos  int
	failed    bool
}

func (d *saStreamDecoder) Write(p []byte) (int, error) {
	if d.failed {
		return len(p), nil
	}
	origLen := len(p)
	for len(p) > 0 {
		switch d.state {
		case 0:
			need := binary.MaxVarintLen64 - d.hdrPos
			take := min(need, len(p))
			copy(d.hdrBuf[d.hdrPos:], p[:take])
			d.hdrPos += take
			p = p[take:]
			if d.hdrPos == binary.MaxVarintLen64 {
				n, w := binary.Varint(d.hdrBuf[:])
				if w <= 0 || int(n) != d.expectedN {
					d.failed = true
					return origLen, nil
				}
				d.hdrPos = 0
				d.skipRem = d.expectedN
				if d.skipRem == 0 {
					d.state = 2
				} else {
					d.state = 1
				}
			}
		case 1:
			take := min(d.skipRem, len(p))
			d.skipRem -= take
			p = p[take:]
			if d.skipRem == 0 {
				d.state = 2
			}
		case 2:
			need := binary.MaxVarintLen64 - d.hdrPos
			take := min(need, len(p))
			copy(d.hdrBuf[d.hdrPos:], p[:take])
			d.hdrPos += take
			p = p[take:]
			if d.hdrPos == binary.MaxVarintLen64 {
				chunkSize, w := binary.Varint(d.hdrBuf[:])
				if w <= 0 || chunkSize < binary.MaxVarintLen64 || chunkSize > 1<<20 {
					d.failed = true
					return origLen, nil
				}
				d.hdrPos = 0
				d.chunkNeed = int(chunkSize) - binary.MaxVarintLen64
				if cap(d.chunkBuf) < d.chunkNeed {
					d.chunkBuf = make([]byte, d.chunkNeed)
				} else {
					d.chunkBuf = d.chunkBuf[:d.chunkNeed]
				}
				d.chunkPos = 0
				d.state = 3
			}
		case 3:
			need := d.chunkNeed - d.chunkPos
			take := min(need, len(p))
			copy(d.chunkBuf[d.chunkPos:], p[:take])
			d.chunkPos += take
			p = p[take:]
			if d.chunkPos == d.chunkNeed {
				buf := d.chunkBuf[:d.chunkNeed]
				for off := 0; off < len(buf); {
					v, w := binary.Uvarint(buf[off:])
					if w <= 0 || d.count >= d.expectedN || v >= uint64(d.expectedN) {
						d.failed = true
						return origLen, nil
					}
					d.sa[d.count] = int32(v)
					d.count++
					off += w
				}
				d.state = 2
			}
		}
	}
	return origLen, nil
}

func extractStdlibSuffixArray(data []byte) ([]int32, bool) {
	n := len(data)
	if n == 0 {
		return nil, true
	}
	idx := suffixarray.New(data)
	dec := &saStreamDecoder{
		expectedN: n,
		sa:        make([]int32, n),
	}
	if err := idx.Write(dec); err != nil {
		return nil, false
	}
	if dec.failed || dec.count != n {
		return nil, false
	}
	return dec.sa, true
}

func searchSuffix(sa []int32, oldData, target []byte) (pos int, length int) {
	if len(sa) == 0 || len(target) == 0 {
		return 0, 0
	}
	lo, hi := 0, len(sa)-1
	for hi-lo >= 2 {
		mid := lo + (hi-lo)/2
		if comparePrefix(oldData[sa[mid]:], target) < 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	x := commonPrefixLen(oldData[sa[lo]:], target)
	y := commonPrefixLen(oldData[sa[hi]:], target)
	if x > y {
		return int(sa[lo]), x
	}
	return int(sa[hi]), y
}

func comparePrefix(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if c := bytes.Compare(a[:n], b[:n]); c != 0 {
		return c
	}
	if len(a) < len(b) {
		return -1
	}
	return 0
}

func commonPrefixLen(a, b []byte) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// qsufsort is a fallback Larsson-Sadakane suffix array builder (returns sorted indices 0..len-1).
func qsufsort(oldData []byte) []int32 {
	n := len(oldData)
	I := make([]int32, n+1)
	V := make([]int32, n+1)
	var buckets [256]int32

	for _, b := range oldData {
		buckets[b]++
	}
	for i := 1; i < 256; i++ {
		buckets[i] += buckets[i-1]
	}
	for i := 255; i > 0; i-- {
		buckets[i] = buckets[i-1]
	}
	buckets[0] = 0

	for i := 0; i < n; i++ {
		buckets[oldData[i]]++
		I[buckets[oldData[i]]] = int32(i)
	}
	I[0] = int32(n)
	for i := 0; i < n; i++ {
		V[i] = buckets[oldData[i]]
	}
	V[n] = 0
	for i := 1; i < 256; i++ {
		if buckets[i] == buckets[i-1]+1 {
			I[buckets[i]] = -1
		}
	}
	I[0] = -1

	for h := int32(1); I[0] != -int32(n+1); h += h {
		var length int32
		var i int32
		for i < int32(n+1) {
			if I[i] < 0 {
				length -= I[i]
				i -= I[i]
			} else {
				if length != 0 {
					I[i-length] = -length
				}
				length = V[I[i]] + 1 - i
				qsufSplit(I, V, i, length, h)
				i += length
				length = 0
			}
		}
		if length != 0 {
			I[i-length] = -length
		}
	}

	for i := 0; i < n+1; i++ {
		I[V[i]] = int32(i)
	}
	// I[0] == n (empty suffix sentinel); I[1:] are sorted indices 0..n-1.
	return I[1:]
}

func qsufSplit(I, V []int32, start, length, h int32) {
	if length < 16 {
		for k := start; k < start+length; {
			j := int32(1)
			x := V[I[k]+h]
			for i := int32(1); k+i < start+length; i++ {
				if V[I[k+i]+h] < x {
					x = V[I[k+i]+h]
					j = 0
				}
				if V[I[k+i]+h] == x {
					I[k+j], I[k+i] = I[k+i], I[k+j]
					j++
				}
			}
			for i := int32(0); i < j; i++ {
				V[I[k+i]] = k + j - 1
			}
			if j == 1 {
				I[k] = -1
			}
			k += j
		}
		return
	}

	x := V[I[start+length/2]+h]
	var jj, kk int32
	for i := start; i < start+length; i++ {
		if V[I[i]+h] < x {
			jj++
		}
		if V[I[i]+h] == x {
			kk++
		}
	}
	jj += start
	kk += jj

	i := start
	j := int32(0)
	k := int32(0)
	for i < jj {
		if V[I[i]+h] < x {
			i++
		} else if V[I[i]+h] == x {
			I[i], I[jj+j] = I[jj+j], I[i]
			j++
		} else {
			I[i], I[kk+k] = I[kk+k], I[i]
			k++
		}
	}
	for jj+j < kk {
		if V[I[jj+j]+h] == x {
			j++
		} else {
			I[jj+j], I[kk+k] = I[kk+k], I[jj+j]
			k++
		}
	}

	if jj > start {
		qsufSplit(I, V, start, jj-start, h)
	}
	for idx := int32(0); idx < kk-jj; idx++ {
		V[I[jj+idx]] = kk - 1
	}
	if jj == kk-1 {
		I[jj] = -1
	}
	if start+length > kk {
		qsufSplit(I, V, kk, start+length-kk, h)
	}
}
