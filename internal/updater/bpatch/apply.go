package bpatch

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// ApplyFile applies a KindFile BPATCH01 patch to basePath and atomically writes outPath.
// Returns the verified lowercase hex SHA-256 of outPath.
func ApplyFile(patchPath, basePath, outPath string, expected *Header) (string, error) {
	outPath = filepath.Clean(outPath)
	patchF, err := os.Open(patchPath)
	if err != nil {
		return "", err
	}
	defer patchF.Close()

	pfi, err := patchF.Stat()
	if err != nil {
		return "", err
	}
	cur := &patchCursor{file: patchF, size: pfi.Size()}

	hdrRaw := make([]byte, HeaderSize)
	if err := cur.readFull(hdrRaw); err != nil {
		return "", fmt.Errorf("bpatch: read header: %w", err)
	}
	hdr, err := ParseHeader(strings.NewReader(string(hdrRaw)))
	if err != nil {
		return "", err
	}
	if err := checkExpectedHeader(hdr, expected, KindFile); err != nil {
		return "", err
	}

	if err := cur.checkBase(hdr, basePath); err != nil {
		return "", err
	}

	opCount, err := cur.readUint32()
	if err != nil {
		return "", fmt.Errorf("bpatch: read op count: %w", err)
	}
	if opCount != 1 {
		return "", fmt.Errorf("bpatch: file patch must have exactly 1 operation, got %d", opCount)
	}

	opType, err := cur.readUint8()
	if err != nil {
		return "", err
	}
	if hdr.Codec == CodecChunks && opType != OpWriteLiteral {
		return "", errors.New("bpatch: chunked file must be a literal")
	}
	relPath, err := cur.readString16(MaxRelPathLen)
	if err != nil {
		return "", err
	}
	if err := validateSafeRelPath(relPath); err != nil {
		return "", err
	}
	permRaw, err := cur.readUint32()
	if err != nil {
		return "", err
	}
	perm := os.FileMode(permRaw & 0o777)

	outDir := filepath.Dir(outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", err
	}
	tmpF, err := os.CreateTemp(outDir, ".bpatch-file-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmpF.Name()
	cleanup := true
	defer func() {
		if tmpF != nil {
			_ = tmpF.Close()
		}
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	var outHash [32]byte
	switch opType {
	case OpCopyLocal:
		baseRel, err := cur.readString16(MaxRelPathLen)
		if err != nil {
			return "", err
		}
		if err := validateSafeRelPath(baseRel); err != nil {
			return "", err
		}
		expSHA, err := cur.readHash()
		if err != nil {
			return "", err
		}
		expSize, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		if err := applyCopyLocalToFile(basePath, tmpF, expSHA, expSize); err != nil {
			return "", err
		}
		outHash = expSHA
	case OpWriteLiteral:
		expSHA, err := cur.readHash()
		if err != nil {
			return "", err
		}
		rawSize, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		compSize, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		if rawSize > MaxSingleFileSize {
			return "", fmt.Errorf("bpatch: literal size %d exceeds limit %d", rawSize, MaxSingleFileSize)
		}
		secOff, secLen, err := cur.reserveSection(compSize, MaxCompressedSize)
		if err != nil {
			return "", err
		}
		if err := applyWriteLiteralToFile(patchF, hdr.Codec, secOff, secLen, rawSize, expSHA, tmpF); err != nil {
			return "", err
		}
		outHash = expSHA
	case OpBsdiffFile, OpBsdiffEditor:
		baseRel, err := cur.readString16(MaxRelPathLen)
		if err != nil {
			return "", err
		}
		if err := validateSafeRelPath(baseRel); err != nil {
			return "", err
		}
		baseSHA, err := cur.readHash()
		if err != nil {
			return "", err
		}
		targetSHA, err := cur.readHash()
		if err != nil {
			return "", err
		}
		newSize, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		ctrlCompLen, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		diffCompLen, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		extraCompLen, err := cur.readUint64()
		if err != nil {
			return "", err
		}
		if newSize > MaxSingleFileSize {
			return "", fmt.Errorf("bpatch: target file size %d exceeds limit %d", newSize, MaxSingleFileSize)
		}
		ctrlOff, ctrlLen, err := cur.reserveSection(ctrlCompLen, MaxCompressedSize)
		if err != nil {
			return "", err
		}
		diffOff, diffLen, err := cur.reserveSection(diffCompLen, MaxCompressedSize)
		if err != nil {
			return "", err
		}
		extraOff, extraLen, err := cur.reserveSection(extraCompLen, MaxCompressedSize)
		if err != nil {
			return "", err
		}
		if err := applyBsdiffToFile(patchF, hdr.Codec, opType, basePath, baseSHA, targetSHA, newSize,
			ctrlOff, ctrlLen, diffOff, diffLen, extraOff, extraLen, tmpF); err != nil {
			return "", err
		}
		outHash = targetSHA
	default:
		return "", fmt.Errorf("bpatch: unsupported op type %d for file patch", opType)
	}

	if cur.off != cur.size {
		return "", fmt.Errorf("bpatch: unexpected trailing bytes (%d remaining)", cur.size-cur.off)
	}
	if outHash != hdr.ToSHA256 {
		return "", fmt.Errorf("bpatch: output sha256 mismatch: got %s, want %s", hex.EncodeToString(outHash[:]), hdr.ToHex())
	}

	if perm != 0 {
		_ = tmpF.Chmod(perm)
	}
	if err := tmpF.Close(); err != nil {
		tmpF = nil
		return "", err
	}
	tmpF = nil

	if err := os.Rename(tmpPath, outPath); err != nil {
		return "", err
	}
	cleanup = false
	return hdr.ToHex(), nil
}

// ApplyMacBundle applies a KindMacBundle BPATCH01 patch to baseAppDir, stages into a fresh
// temporary directory, verifies HashMacBundle == Header.ToSHA256, then moves to outAppDir.
func ApplyMacBundle(patchPath, baseAppDir, outAppDir string, expected *Header) (string, error) {
	baseAppDir = filepath.Clean(baseAppDir)
	outAppDir = filepath.Clean(outAppDir)

	patchF, err := os.Open(patchPath)
	if err != nil {
		return "", err
	}
	defer patchF.Close()

	pfi, err := patchF.Stat()
	if err != nil {
		return "", err
	}
	cur := &patchCursor{file: patchF, size: pfi.Size()}

	hdrRaw := make([]byte, HeaderSize)
	if err := cur.readFull(hdrRaw); err != nil {
		return "", fmt.Errorf("bpatch: read header: %w", err)
	}
	hdr, err := ParseHeader(strings.NewReader(string(hdrRaw)))
	if err != nil {
		return "", err
	}
	if err := checkExpectedHeader(hdr, expected, KindMacBundle); err != nil {
		return "", err
	}

	if err := cur.checkBase(hdr, baseAppDir); err != nil {
		return "", err
	}

	opCount, err := cur.readUint32()
	if err != nil {
		return "", fmt.Errorf("bpatch: read op count: %w", err)
	}
	if opCount == 0 || opCount > MaxOpCount {
		return "", fmt.Errorf("bpatch: invalid bundle op count %d", opCount)
	}

	parentDir := filepath.Dir(outAppDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return "", err
	}
	tmpDir, err := os.MkdirTemp(parentDir, ".bpatch-bundle-*")
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	seenPaths := make(map[string]struct{}, opCount)
	for i := uint32(0); i < opCount; i++ {
		opType, err := cur.readUint8()
		if err != nil {
			return "", fmt.Errorf("bpatch: op %d read type: %w", i, err)
		}
		if hdr.Codec == CodecChunks && opType != OpWriteLiteral && opType != OpSymlink {
			return "", errors.New("bpatch: unexpected operation in chunked bundle")
		}
		relPath, err := cur.readString16(MaxRelPathLen)
		if err != nil {
			return "", fmt.Errorf("bpatch: op %d read relpath: %w", i, err)
		}
		if err := validateSafeRelPath(relPath); err != nil {
			return "", fmt.Errorf("bpatch: op %d invalid relpath: %w", i, err)
		}
		if _, dup := seenPaths[relPath]; dup {
			return "", fmt.Errorf("bpatch: duplicate relpath %q", relPath)
		}
		seenPaths[relPath] = struct{}{}

		permRaw, err := cur.readUint32()
		if err != nil {
			return "", fmt.Errorf("bpatch: op %d read perm: %w", i, err)
		}
		perm := os.FileMode(permRaw & 0o777)

		dstFullPath, err := prepareBundleDestPath(tmpDir, relPath)
		if err != nil {
			return "", fmt.Errorf("bpatch: op %d (%s): %w", i, relPath, err)
		}

		switch opType {
		case OpCopyLocal:
			baseRel, err := cur.readString16(MaxRelPathLen)
			if err != nil {
				return "", err
			}
			baseFull, err := resolveSafeBaseRegularFile(baseAppDir, baseRel)
			if err != nil {
				return "", fmt.Errorf("bpatch: op %d copy base %q: %w", i, baseRel, err)
			}
			expSHA, err := cur.readHash()
			if err != nil {
				return "", err
			}
			expSize, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			if err := writeDestFile(dstFullPath, perm, func(f *os.File) error {
				return applyCopyLocalToFile(baseFull, f, expSHA, expSize)
			}); err != nil {
				return "", fmt.Errorf("bpatch: op %d copy %q: %w", i, relPath, err)
			}

		case OpWriteLiteral:
			expSHA, err := cur.readHash()
			if err != nil {
				return "", err
			}
			rawSize, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			compSize, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			if rawSize > MaxSingleFileSize {
				return "", fmt.Errorf("bpatch: op %d literal size %d exceeds limit", i, rawSize)
			}
			secOff, secLen, err := cur.reserveSection(compSize, MaxCompressedSize)
			if err != nil {
				return "", err
			}
			if err := writeDestFile(dstFullPath, perm, func(f *os.File) error {
				return applyWriteLiteralToFile(patchF, hdr.Codec, secOff, secLen, rawSize, expSHA, f)
			}); err != nil {
				return "", fmt.Errorf("bpatch: op %d literal %q: %w", i, relPath, err)
			}

		case OpBsdiffFile, OpBsdiffEditor:
			baseRel, err := cur.readString16(MaxRelPathLen)
			if err != nil {
				return "", err
			}
			baseFull, err := resolveSafeBaseRegularFile(baseAppDir, baseRel)
			if err != nil {
				return "", fmt.Errorf("bpatch: op %d bsdiff base %q: %w", i, baseRel, err)
			}
			baseSHA, err := cur.readHash()
			if err != nil {
				return "", err
			}
			targetSHA, err := cur.readHash()
			if err != nil {
				return "", err
			}
			newSize, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			ctrlCompLen, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			diffCompLen, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			extraCompLen, err := cur.readUint64()
			if err != nil {
				return "", err
			}
			if newSize > MaxSingleFileSize {
				return "", fmt.Errorf("bpatch: op %d target size %d exceeds limit", i, newSize)
			}
			ctrlOff, ctrlLen, err := cur.reserveSection(ctrlCompLen, MaxCompressedSize)
			if err != nil {
				return "", err
			}
			diffOff, diffLen, err := cur.reserveSection(diffCompLen, MaxCompressedSize)
			if err != nil {
				return "", err
			}
			extraOff, extraLen, err := cur.reserveSection(extraCompLen, MaxCompressedSize)
			if err != nil {
				return "", err
			}
			if err := writeDestFile(dstFullPath, perm, func(f *os.File) error {
				return applyBsdiffToFile(patchF, hdr.Codec, opType, baseFull, baseSHA, targetSHA, newSize,
					ctrlOff, ctrlLen, diffOff, diffLen, extraOff, extraLen, f)
			}); err != nil {
				return "", fmt.Errorf("bpatch: op %d bsdiff %q: %w", i, relPath, err)
			}

		case OpSymlink:
			linkTarget, err := cur.readString16(MaxLinkTargetLen)
			if err != nil {
				return "", err
			}
			if err := validateSafeSymlinkTarget(relPath, linkTarget); err != nil {
				return "", fmt.Errorf("bpatch: op %d symlink %q: %w", i, relPath, err)
			}
			if err := os.Symlink(linkTarget, dstFullPath); err != nil {
				return "", fmt.Errorf("bpatch: op %d create symlink %q: %w", i, relPath, err)
			}

		default:
			return "", fmt.Errorf("bpatch: op %d unsupported op type %d", i, opType)
		}
	}

	if cur.off != cur.size {
		return "", fmt.Errorf("bpatch: unexpected trailing bytes (%d remaining)", cur.size-cur.off)
	}

	actualHash, actualHex, err := HashMacBundle(tmpDir)
	if err != nil {
		return "", fmt.Errorf("bpatch: verify staged bundle hash: %w", err)
	}
	if actualHash != hdr.ToSHA256 {
		return "", fmt.Errorf("bpatch: staged bundle hash mismatch: got %s, want %s", actualHex, hdr.ToHex())
	}

	if _, err := os.Lstat(outAppDir); err == nil {
		if err := os.RemoveAll(outAppDir); err != nil {
			return "", fmt.Errorf("bpatch: replace existing outAppDir: %w", err)
		}
	}
	if err := os.Rename(tmpDir, outAppDir); err != nil {
		return "", err
	}
	cleanup = false
	return actualHex, nil
}

// prepareBundleDestPath verifies no parent component is a symlink and creates missing parent directories.
func prepareBundleDestPath(rootDir, relPath string) (string, error) {
	parts := strings.Split(relPath, "/")
	cur := rootDir
	for i := 0; i < len(parts)-1; i++ {
		cur = filepath.Join(cur, parts[i])
		fi, err := os.Lstat(cur)
		if err == nil {
			if fi.Mode()&fs.ModeSymlink != 0 {
				return "", fmt.Errorf("parent component %q is a symlink", parts[i])
			}
			if !fi.IsDir() {
				return "", fmt.Errorf("parent component %q is not a directory", parts[i])
			}
		} else if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(cur, 0o755); err != nil {
				return "", err
			}
		} else {
			return "", err
		}
	}
	dst := filepath.Join(cur, parts[len(parts)-1])
	if _, err := os.Lstat(dst); err == nil {
		return "", fmt.Errorf("destination %q already exists", relPath)
	}
	return dst, nil
}

// resolveSafeBaseRegularFile validates baseRel and ensures no component along the path inside baseDir is a symlink.
func resolveSafeBaseRegularFile(baseDir, baseRel string) (string, error) {
	if err := validateSafeRelPath(baseRel); err != nil {
		return "", err
	}
	parts := strings.Split(baseRel, "/")
	cur := baseDir
	for i, seg := range parts {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("base path component %q is a symlink", seg)
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return "", fmt.Errorf("base path component %q is not a directory", seg)
			}
		} else if !fi.Mode().IsRegular() {
			return "", fmt.Errorf("base path %q is not a regular file", baseRel)
		}
	}
	return cur, nil
}

func writeDestFile(dstPath string, perm os.FileMode, fn func(*os.File) error) error {
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	if err := fn(f); err != nil {
		return err
	}
	if perm != 0 {
		_ = f.Chmod(perm)
	}
	err = f.Close()
	f = nil
	return err
}

func applyCopyLocalToFile(basePath string, dst *os.File, expectedSHA [32]byte, expectedSize uint64) error {
	if expectedSize > MaxSingleFileSize {
		return fmt.Errorf("bpatch: copy size %d exceeds limit %d", expectedSize, MaxSingleFileSize)
	}
	src, err := os.Open(basePath)
	if err != nil {
		return err
	}
	defer src.Close()

	fi, err := src.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("bpatch: base %q is not a regular file", basePath)
	}
	if uint64(fi.Size()) != expectedSize {
		return fmt.Errorf("bpatch: base size mismatch: got %d, want %d", fi.Size(), expectedSize)
	}

	h := sha256.New()
	bw := bufio.NewWriterSize(dst, 64*1024)
	buf := make([]byte, 64*1024)
	n, err := io.CopyBuffer(io.MultiWriter(bw, h), io.LimitReader(src, int64(expectedSize)+1), buf)
	if err != nil {
		return err
	}
	if uint64(n) != expectedSize {
		return fmt.Errorf("bpatch: copied %d bytes, expected %d", n, expectedSize)
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	if sum != expectedSHA {
		return fmt.Errorf("bpatch: local copy sha256 mismatch: got %s, want %s",
			hex.EncodeToString(sum[:]), hex.EncodeToString(expectedSHA[:]))
	}
	return nil
}

func applyWriteLiteralToFile(patchF *os.File, codec uint8, secOff, secLen int64, rawSize uint64, expectedSHA [32]byte, dst *os.File) error {
	sr := io.NewSectionReader(patchF, secOff, secLen)
	dec, err := newDecompressor(codec, sr)
	if err != nil {
		return err
	}
	if closer, ok := dec.(io.Closer); ok {
		defer closer.Close()
	}
	h := sha256.New()
	bw := bufio.NewWriterSize(dst, 64*1024)
	buf := make([]byte, 64*1024)
	n, err := io.CopyBuffer(io.MultiWriter(bw, h), io.LimitReader(dec, int64(rawSize)+1), buf)
	if err != nil {
		return err
	}
	if uint64(n) != rawSize {
		return fmt.Errorf("bpatch: literal decoded %d bytes, expected %d", n, rawSize)
	}
	if err := expectEOF(dec); err != nil {
		return fmt.Errorf("bpatch: literal stream trailing data: %w", err)
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	if sum != expectedSHA {
		return fmt.Errorf("bpatch: literal sha256 mismatch: got %s, want %s",
			hex.EncodeToString(sum[:]), hex.EncodeToString(expectedSHA[:]))
	}
	return nil
}

// applyBsdiffToFile streams 3 independent compressed SectionReaders (ctrl/diff/extra) and
// reads baseFile via ReadAt in 64 KiB chunks so memory stays strictly bounded (< 30 MiB).
func applyBsdiffToFile(
	patchF *os.File,
	codec, opType uint8,
	basePath string,
	baseSHA [32]byte,
	targetSHA [32]byte,
	newSize uint64,
	ctrlOff, ctrlLen int64,
	diffOff, diffLen int64,
	extraOff, extraLen int64,
	dst *os.File,
) error {
	baseF, err := os.Open(basePath)
	if err != nil {
		return err
	}
	defer baseF.Close()

	bfi, err := baseF.Stat()
	if err != nil {
		return err
	}
	if !bfi.Mode().IsRegular() {
		return fmt.Errorf("bpatch: base %q is not a regular file", basePath)
	}
	oldSize := bfi.Size()
	if oldSize < 0 || uint64(oldSize) > MaxSingleFileSize {
		return fmt.Errorf("bpatch: base file size %d exceeds limit", oldSize)
	}

	// Stream-hash base file before applying.
	baseHasher := sha256.New()
	hashBuf := make([]byte, 64*1024)
	if _, err := io.CopyBuffer(baseHasher, baseF, hashBuf); err != nil {
		return err
	}
	var actualBaseSHA [32]byte
	copy(actualBaseSHA[:], baseHasher.Sum(nil))
	if actualBaseSHA != baseSHA {
		return fmt.Errorf("bpatch: bsdiff base sha256 mismatch: got %s, want %s",
			hex.EncodeToString(actualBaseSHA[:]), hex.EncodeToString(baseSHA[:]))
	}

	ctrlSR := io.NewSectionReader(patchF, ctrlOff, ctrlLen)
	diffSR := io.NewSectionReader(patchF, diffOff, diffLen)
	extraSR := io.NewSectionReader(patchF, extraOff, extraLen)

	ctrlDec, err := newDecompressor(codec, ctrlSR)
	if err != nil {
		return fmt.Errorf("bpatch: open ctrl decoder: %w", err)
	}
	diffDec, err := newDecompressor(codec, diffSR)
	if err != nil {
		return fmt.Errorf("bpatch: open diff decoder: %w", err)
	}
	extraDec, err := newDecompressor(codec, extraSR)
	if err != nil {
		return fmt.Errorf("bpatch: open extra decoder: %w", err)
	}

	const chunkSize = 64 * 1024
	diffBuf := make([]byte, chunkSize)
	oldBuf := make([]byte, chunkSize)
	extraBuf := make([]byte, chunkSize)
	var ctrlRaw [24]byte

	outHasher := sha256.New()
	bw := bufio.NewWriterSize(dst, chunkSize)
	outW := io.MultiWriter(bw, outHasher)
	var source io.ReaderAt = baseF
	packedSize := newSize
	if opType == OpBsdiffEditor {
		var d editorDelta
		if err := d.read(ctrlDec, uint64(oldSize), newSize); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(dst.Name()), ".bpatch-editor-*")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		source, oldSize, err = d.expandBase(baseF, oldSize, tmp)
		if err != nil {
			return err
		}
		newSize = newSize - d.GzipSize + d.RawSize
		outW = d.writer(outW)
	}

	var oldPos int64
	var newPos int64
	targetSize := int64(newSize)
	maxCtrlTuples := targetSize + 1024
	var ctrlTuples int64
	consecutiveZeroProgress := 0

	for newPos < targetSize {
		ctrlTuples++
		if ctrlTuples > maxCtrlTuples {
			return errors.New("bpatch: corrupt bsdiff ctrl: tuple count exceeds limit")
		}
		if _, err := io.ReadFull(ctrlDec, ctrlRaw[:]); err != nil {
			return fmt.Errorf("bpatch: read bsdiff ctrl: %w", err)
		}
		addLen := offtin(ctrlRaw[0:8])
		copyLen := offtin(ctrlRaw[8:16])
		seekOff := offtin(ctrlRaw[16:24])

		if addLen < 0 || copyLen < 0 {
			return errors.New("bpatch: corrupt bsdiff ctrl: negative length")
		}
		if addLen == 0 && copyLen == 0 {
			consecutiveZeroProgress++
			if consecutiveZeroProgress > 1024 {
				return errors.New("bpatch: corrupt bsdiff ctrl: consecutive zero-progress tuples")
			}
		} else {
			consecutiveZeroProgress = 0
		}
		if addLen > targetSize-newPos {
			return errors.New("bpatch: corrupt bsdiff ctrl: addLen exceeds newSize")
		}

		for rem := addLen; rem > 0; {
			n := int64(chunkSize)
			if rem < n {
				n = rem
			}
			if _, err := io.ReadFull(diffDec, diffBuf[:n]); err != nil {
				return fmt.Errorf("bpatch: read bsdiff diff: %w", err)
			}
			if err := addBaseOverlap(source, oldSize, oldPos, n, diffBuf[:n], oldBuf[:n]); err != nil {
				return err
			}
			if _, err := outW.Write(diffBuf[:n]); err != nil {
				return err
			}
			oldPos += n
			newPos += n
			rem -= n
		}

		if copyLen > targetSize-newPos {
			return errors.New("bpatch: corrupt bsdiff ctrl: copyLen exceeds newSize")
		}

		for rem := copyLen; rem > 0; {
			n := int64(chunkSize)
			if rem < n {
				n = rem
			}
			if _, err := io.ReadFull(extraDec, extraBuf[:n]); err != nil {
				return fmt.Errorf("bpatch: read bsdiff extra: %w", err)
			}
			if _, err := outW.Write(extraBuf[:n]); err != nil {
				return err
			}
			newPos += n
			rem -= n
		}

		if (seekOff > 0 && oldPos > math.MaxInt64-seekOff) || (seekOff < 0 && oldPos < math.MinInt64-seekOff) {
			return errors.New("bpatch: corrupt bsdiff ctrl: oldPos overflow")
		}
		oldPos += seekOff
	}

	if err := expectEOF(ctrlDec); err != nil {
		return fmt.Errorf("bpatch: bsdiff ctrl trailing data: %w", err)
	}
	if err := expectEOF(diffDec); err != nil {
		return fmt.Errorf("bpatch: bsdiff diff trailing data: %w", err)
	}
	if err := expectEOF(extraDec); err != nil {
		return fmt.Errorf("bpatch: bsdiff extra trailing data: %w", err)
	}

	if err := bw.Flush(); err != nil {
		return err
	}
	if opType == OpBsdiffEditor {
		if info, err := dst.Stat(); err != nil || info.Size() != int64(packedSize) {
			return errors.New("bpatch: repacked editor size mismatch")
		}
	}
	var actualTargetSHA [32]byte
	copy(actualTargetSHA[:], outHasher.Sum(nil))
	if actualTargetSHA != targetSHA {
		return fmt.Errorf("bpatch: bsdiff output sha256 mismatch: got %s, want %s",
			hex.EncodeToString(actualTargetSHA[:]), hex.EncodeToString(targetSHA[:]))
	}
	return nil
}

// addBaseOverlap adds baseF[oldPos : oldPos+n] (for bytes falling within [0, oldSize)) into diffChunk.
func addBaseOverlap(baseF io.ReaderAt, oldSize, oldPos, n int64, diffChunk, oldBuf []byte) error {
	start := oldPos
	if start < 0 {
		start = 0
	}
	end := oldPos + n
	if end > oldSize {
		end = oldSize
	}
	if start >= end {
		return nil
	}
	readLen := end - start
	offInChunk := start - oldPos
	if err := readFullAt(baseF, oldBuf[:readLen], start); err != nil {
		return fmt.Errorf("bpatch: read base at %d: %w", start, err)
	}
	for i := int64(0); i < readLen; i++ {
		diffChunk[offInChunk+i] += oldBuf[i]
	}
	return nil
}

func readFullAt(f io.ReaderAt, dst []byte, off int64) error {
	for len(dst) > 0 {
		n, err := f.ReadAt(dst, off)
		dst = dst[n:]
		off += int64(n)
		if err != nil {
			if err == io.EOF && len(dst) == 0 {
				return nil
			}
			return err
		}
	}
	return nil
}

func expectEOF(r io.Reader) error {
	var b [1]byte
	n, err := r.Read(b[:])
	if n > 0 {
		return errors.New("unexpected extra decompressed bytes")
	}
	if err == nil {
		// Some readers may return (0, nil) once before EOF.
		n, err = r.Read(b[:])
		if n > 0 {
			return errors.New("unexpected extra decompressed bytes")
		}
	}
	if err == io.EOF {
		return nil
	}
	return err
}
