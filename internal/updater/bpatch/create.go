package bpatch

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

const (
	// Files smaller than 64 KiB are written as compressed literals rather than 3-stream bsdiff.
	minBsdiffFileSize = 64 * 1024

	// Stream-level dictionary/window caps to guarantee client Apply memory stays < 30 MiB.
	xzDictCtrl    = 4 << 20  // <= 4 MiB
	xzDictDiff    = 16 << 20 // <= 16 MiB
	xzDictExtra   = 8 << 20  // <= 8 MiB
	xzDictLiteral = 16 << 20 // <= 16 MiB

	brLGWinCtrl    = 22 // <= 4 MiB
	brLGWinDiff    = 24 // <= 16 MiB
	brLGWinExtra   = 22 // <= 4 MiB
	brLGWinLiteral = 22 // <= 4 MiB
)

// CreateOptions configures patch generation.
type CreateOptions struct {
	// Codec forces CodecBrotli, CodecXZ or the base-independent CodecChunks.
	// Zero (default) compresses with both codecs and selects the smaller patch.
	Codec uint8
	// DiffEngine selects the bsdiff generator: "" or "auto" (hdiffz -> bsdiff -> go),
	// "hdiffz", "bsdiff", "fast" or "go".
	DiffEngine string
	// InstallerSHA binds a Windows chunk index to compatible installer scripts.
	InstallerSHA [32]byte
	// SkipVerify disables the post-build in-process Apply self-check when true.
	SkipVerify bool
}

type plannedOp struct {
	opType         uint8
	relPath        string
	perm           uint32
	baseRelPath    string
	baseSHA        [32]byte
	targetSHA      [32]byte
	rawSize        uint64
	rawPath        string // for OpWriteLiteral
	chunkReference string // optional compression hint, never a required base
	bsdiff         *bsdiffStreams
	linkTarget     string
}

func cleanupPlan(ops []plannedOp) {
	for i := range ops {
		if ops[i].bsdiff != nil {
			ops[i].bsdiff.Close()
			ops[i].bsdiff = nil
		}
	}
}

// CreateFilePatch builds a minimal BPATCH01 patch for basePath -> targetPath and writes outPath.
// By default it compares brotli (-q 11) and xz (9e, auto dict) and picks the smaller result,
// then runs an in-process ApplyFile verification before returning.
func CreateFilePatch(basePath, targetPath, outPath string, opts CreateOptions) (Header, error) {
	basePath = filepath.Clean(basePath)
	targetPath = filepath.Clean(targetPath)
	outPath = filepath.Clean(outPath)

	targetInfo, err := os.Stat(targetPath)
	if err != nil {
		return Header{}, err
	}
	if !targetInfo.Mode().IsRegular() {
		return Header{}, fmt.Errorf("bpatch: target %q is not a regular file", targetPath)
	}
	if uint64(targetInfo.Size()) > MaxSingleFileSize {
		return Header{}, fmt.Errorf("bpatch: target file size %d exceeds limit %d", targetInfo.Size(), MaxSingleFileSize)
	}

	var fromSHA [32]byte
	var baseSize int64
	if opts.Codec != CodecChunks {
		baseInfo, err := os.Stat(basePath)
		if err != nil {
			return Header{}, err
		}
		if !baseInfo.Mode().IsRegular() {
			return Header{}, fmt.Errorf("bpatch: base %q is not a regular file", basePath)
		}
		baseSize = baseInfo.Size()
		fromSHA, _, err = HashFile(basePath)
		if err != nil {
			return Header{}, err
		}
	}
	toSHA, _, err := HashFile(targetPath)
	if err != nil {
		return Header{}, err
	}

	perm := uint32(targetInfo.Mode().Perm() & 0o777)
	var op plannedOp
	if opts.Codec != CodecChunks && baseSize == targetInfo.Size() && fromSHA == toSHA {
		op = plannedOp{
			opType:      OpCopyLocal,
			relPath:     "file",
			perm:        perm,
			baseRelPath: "file",
			targetSHA:   toSHA,
			rawSize:     uint64(targetInfo.Size()),
		}
	} else if targetInfo.Size() < minBsdiffFileSize || baseSize == 0 {
		op = plannedOp{
			opType:    OpWriteLiteral,
			relPath:   "file",
			perm:      perm,
			targetSHA: toSHA,
			rawSize:   uint64(targetInfo.Size()),
			rawPath:   targetPath,
		}
	} else {
		streams, err := generateBsdiff(basePath, targetPath, opts.DiffEngine)
		if err != nil {
			return Header{}, err
		}
		op = plannedOp{
			opType:      streams.operation(),
			relPath:     "file",
			perm:        perm,
			baseRelPath: "file",
			baseSHA:     fromSHA,
			targetSHA:   toSHA,
			rawSize:     uint64(targetInfo.Size()),
			bsdiff:      streams,
		}
	}

	if opts.Codec == CodecChunks && basePath != "-" {
		op.chunkReference = basePath
	}
	ops := []plannedOp{op}
	defer cleanupPlan(ops)

	hdr, winnerPath, workDir, err := buildSmallestPatch(KindFile, fromSHA, toSHA, ops, opts)
	if err != nil {
		return Header{}, err
	}
	defer os.RemoveAll(workDir)

	if !opts.SkipVerify {
		verifyOut := filepath.Join(workDir, "verify.out")
		gotHex, err := ApplyFile(winnerPath, basePath, verifyOut, &hdr)
		if err != nil {
			return Header{}, fmt.Errorf("bpatch: self-verify ApplyFile failed: %w", err)
		}
		if gotHex != hdr.ToHex() {
			return Header{}, fmt.Errorf("bpatch: self-verify hash mismatch: got %s, want %s", gotHex, hdr.ToHex())
		}
	}

	if err := atomicCopyFile(winnerPath, outPath); err != nil {
		return Header{}, err
	}
	return hdr, nil
}

// CreateMacBundlePatch builds a minimal BPATCH01 patch for baseAppDir -> targetAppDir and writes outPath.
// By default it compares brotli (-q 11) and xz (9e, auto dict) and picks the smaller result,
// then runs an in-process ApplyMacBundle verification before returning.
func CreateMacBundlePatch(baseAppDir, targetAppDir, outPath string, opts CreateOptions) (Header, error) {
	baseAppDir = filepath.Clean(baseAppDir)
	targetAppDir = filepath.Clean(targetAppDir)
	outPath = filepath.Clean(outPath)

	var fromSHA [32]byte
	if opts.Codec != CodecChunks {
		var err error
		fromSHA, _, err = HashMacBundleBase(baseAppDir)
		if err != nil {
			return Header{}, fmt.Errorf("bpatch: hash base bundle binary: %w", err)
		}
	}
	toSHA, _, err := HashMacBundle(targetAppDir)
	if err != nil {
		return Header{}, fmt.Errorf("bpatch: hash target bundle: %w", err)
	}

	type targetItem struct {
		relPath    string
		fullPath   string
		isSymlink  bool
		linkTarget string
		perm       uint32
		size       int64
	}

	var items []targetItem
	err = filepath.WalkDir(targetAppDir, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if fullPath == targetAppDir {
			return nil
		}
		relOS, err := filepath.Rel(targetAppDir, fullPath)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relOS)
		if err := validateSafeRelPath(rel); err != nil {
			return err
		}
		typ := d.Type()
		if typ.IsDir() {
			return nil
		}
		if typ&fs.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(fullPath)
			if err != nil {
				return err
			}
			if err := validateSafeSymlinkTarget(rel, linkTarget); err != nil {
				return err
			}
			items = append(items, targetItem{
				relPath:    rel,
				fullPath:   fullPath,
				isSymlink:  true,
				linkTarget: linkTarget,
			})
			return nil
		}
		if typ.IsRegular() {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if uint64(fi.Size()) > MaxSingleFileSize {
				return fmt.Errorf("bpatch: bundle file %q exceeds max size", rel)
			}
			items = append(items, targetItem{
				relPath:  rel,
				fullPath: fullPath,
				perm:     uint32(fi.Mode().Perm() & 0o777),
				size:     fi.Size(),
			})
			return nil
		}
		return fmt.Errorf("bpatch: unsupported file mode %v for %q", typ, rel)
	})
	if err != nil {
		return Header{}, err
	}

	sort.Slice(items, func(i, j int) bool {
		return items[i].relPath < items[j].relPath
	})

	ops := make([]plannedOp, 0, len(items))
	// Capture the populated slice, including any streams created before an error.
	defer func() { cleanupPlan(ops) }()

	for _, item := range items {
		if item.isSymlink {
			ops = append(ops, plannedOp{
				opType:     OpSymlink,
				relPath:    item.relPath,
				perm:       0,
				linkTarget: item.linkTarget,
			})
			continue
		}

		targetSHA, _, err := HashFile(item.fullPath)
		if err != nil {
			return Header{}, err
		}

		if opts.Codec == CodecChunks {
			var reference string
			if baseAppDir != "-" && item.relPath == macBundleMainBinaryRel {
				reference, _ = resolveSafeBaseRegularFile(baseAppDir, item.relPath)
			}
			ops = append(ops, plannedOp{opType: OpWriteLiteral, relPath: item.relPath, perm: item.perm,
				targetSHA: targetSHA, rawSize: uint64(item.size), rawPath: item.fullPath, chunkReference: reference})
			continue
		}
		baseFull, baseErr := resolveSafeBaseRegularFile(baseAppDir, item.relPath)
		if baseErr == nil {
			baseInfo, statErr := os.Stat(baseFull)
			if statErr == nil && baseInfo.Mode().IsRegular() {
				baseSHA, _, hashErr := HashFile(baseFull)
				if hashErr == nil {
					if baseInfo.Size() == item.size && baseSHA == targetSHA {
						ops = append(ops, plannedOp{
							opType:      OpCopyLocal,
							relPath:     item.relPath,
							perm:        item.perm,
							baseRelPath: item.relPath,
							targetSHA:   targetSHA,
							rawSize:     uint64(item.size),
						})
						continue
					}
					if item.size >= minBsdiffFileSize && baseInfo.Size() > 0 {
						streams, err := generateBsdiff(baseFull, item.fullPath, opts.DiffEngine)
						if err != nil {
							return Header{}, fmt.Errorf("bpatch: bsdiff %q: %w", item.relPath, err)
						}
						ops = append(ops, plannedOp{
							opType:      streams.operation(),
							relPath:     item.relPath,
							perm:        item.perm,
							baseRelPath: item.relPath,
							baseSHA:     baseSHA,
							targetSHA:   targetSHA,
							rawSize:     uint64(item.size),
							bsdiff:      streams,
						})
						continue
					}
				}
			}
		}

		ops = append(ops, plannedOp{
			opType:    OpWriteLiteral,
			relPath:   item.relPath,
			perm:      item.perm,
			targetSHA: targetSHA,
			rawSize:   uint64(item.size),
			rawPath:   item.fullPath,
		})
	}

	hdr, winnerPath, workDir, err := buildSmallestPatch(KindMacBundle, fromSHA, toSHA, ops, opts)
	if err != nil {
		return Header{}, err
	}
	defer os.RemoveAll(workDir)

	if !opts.SkipVerify {
		verifyDir := filepath.Join(workDir, "verify.app")
		gotHex, err := ApplyMacBundle(winnerPath, baseAppDir, verifyDir, &hdr)
		if err != nil {
			return Header{}, fmt.Errorf("bpatch: self-verify ApplyMacBundle failed: %w", err)
		}
		if gotHex != hdr.ToHex() {
			return Header{}, fmt.Errorf("bpatch: self-verify bundle hash mismatch: got %s, want %s", gotHex, hdr.ToHex())
		}
	}

	if err := atomicCopyFile(winnerPath, outPath); err != nil {
		return Header{}, err
	}
	return hdr, nil
}

func buildSmallestPatch(kind uint8, fromSHA, toSHA [32]byte, ops []plannedOp, opts CreateOptions) (Header, string, string, error) {
	workDir, err := os.MkdirTemp("", "bpatch-pack-*")
	if err != nil {
		return Header{}, "", "", err
	}

	var codecs []uint8
	switch opts.Codec {
	case 0:
		codecs = []uint8{CodecBrotli, CodecXZ}
	case CodecBrotli, CodecXZ, CodecChunks:
		codecs = []uint8{opts.Codec}
	default:
		_ = os.RemoveAll(workDir)
		return Header{}, "", "", fmt.Errorf("bpatch: unsupported codec %d", opts.Codec)
	}

	type candidate struct {
		hdr  Header
		path string
		size int64
		err  error
	}

	results := make([]candidate, len(codecs))
	var wg sync.WaitGroup
	for i, c := range codecs {
		wg.Add(1)
		go func(idx int, codec uint8) {
			defer wg.Done()
			hdr := Header{
				Codec:      codec,
				Kind:       kind,
				Flags:      0,
				FromSHA256: fromSHA,
				ToSHA256:   toSHA,
			}
			candDir := filepath.Join(workDir, fmt.Sprintf("codec-%d", codec))
			if err := os.MkdirAll(candDir, 0o755); err != nil {
				results[idx] = candidate{err: err}
				return
			}
			candPath := filepath.Join(candDir, "patch.bpatch")
			sz, err := packPatchFile(&hdr, ops, candDir, candPath, opts.InstallerSHA)
			results[idx] = candidate{hdr: hdr, path: candPath, size: sz, err: err}
		}(i, c)
	}
	wg.Wait()

	var winner *candidate
	var firstErr error
	for i := range results {
		if results[i].err != nil {
			if firstErr == nil {
				firstErr = results[i].err
			}
			continue
		}
		if winner == nil || results[i].size < winner.size {
			winner = &results[i]
		}
	}
	if winner == nil {
		_ = os.RemoveAll(workDir)
		return Header{}, "", "", firstErr
	}
	return winner.hdr, winner.path, workDir, nil
}

func packPatchFile(hdr *Header, ops []plannedOp, scratchDir, outPath string, installerSHA [32]byte) (int64, error) {
	hdrBytes, err := hdr.MarshalBinary()
	if err != nil {
		return 0, err
	}

	f, err := os.Create(outPath)
	if err != nil {
		return 0, err
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	bw := bufio.NewWriterSize(f, 64*1024)
	if _, err := bw.Write(hdrBytes); err != nil {
		return 0, err
	}
	if err := writeUint32(bw, uint32(len(ops))); err != nil {
		return 0, err
	}

	var chunks chunkIndex
	for i, op := range ops {
		if err := writeUint8(bw, op.opType); err != nil {
			return 0, err
		}
		if err := writeString16(bw, op.relPath); err != nil {
			return 0, err
		}
		if err := writeUint32(bw, op.perm&0o777); err != nil {
			return 0, err
		}

		switch op.opType {
		case OpCopyLocal:
			if err := writeString16(bw, op.baseRelPath); err != nil {
				return 0, err
			}
			if _, err := bw.Write(op.targetSHA[:]); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, op.rawSize); err != nil {
				return 0, err
			}

		case OpWriteLiteral:
			if hdr.Codec == CodecChunks {
				if err := chunks.writeLiteral(f, bw, op); err != nil {
					return 0, err
				}
				continue
			}
			compPath := filepath.Join(scratchDir, fmt.Sprintf("lit-%d.comp", i))
			compSize, err := compressFileToFile(hdr.Codec, op.rawPath, compPath, int64(op.rawSize), xzDictLiteral, brLGWinLiteral)
			if err != nil {
				return 0, err
			}
			if _, err := bw.Write(op.targetSHA[:]); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, op.rawSize); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, uint64(compSize)); err != nil {
				return 0, err
			}
			if err := copyFileToWriter(bw, compPath); err != nil {
				return 0, err
			}
			_ = os.Remove(compPath)

		case OpBsdiffFile, OpBsdiffEditor:
			ctrlComp := filepath.Join(scratchDir, fmt.Sprintf("bs-%d-ctrl.comp", i))
			diffComp := filepath.Join(scratchDir, fmt.Sprintf("bs-%d-diff.comp", i))
			extraComp := filepath.Join(scratchDir, fmt.Sprintf("bs-%d-extra.comp", i))

			var ctrlLen, diffLen, extraLen int64
			var errCtrl, errDiff, errExtra error
			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				ctrlLen, errCtrl = compressFileToFile(hdr.Codec, op.bsdiff.ctrlPath, ctrlComp, op.bsdiff.ctrlSize, xzDictCtrl, brLGWinCtrl)
			}()
			go func() {
				defer wg.Done()
				diffLen, errDiff = compressFileToFile(hdr.Codec, op.bsdiff.diffPath, diffComp, op.bsdiff.diffSize, xzDictDiff, brLGWinDiff)
			}()
			go func() {
				defer wg.Done()
				extraLen, errExtra = compressFileToFile(hdr.Codec, op.bsdiff.extraPath, extraComp, op.bsdiff.extraSize, xzDictExtra, brLGWinExtra)
			}()
			wg.Wait()

			if errCtrl != nil {
				return 0, errCtrl
			}
			if errDiff != nil {
				return 0, errDiff
			}
			if errExtra != nil {
				return 0, errExtra
			}

			if err := writeString16(bw, op.baseRelPath); err != nil {
				return 0, err
			}
			if _, err := bw.Write(op.baseSHA[:]); err != nil {
				return 0, err
			}
			if _, err := bw.Write(op.targetSHA[:]); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, op.rawSize); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, uint64(ctrlLen)); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, uint64(diffLen)); err != nil {
				return 0, err
			}
			if err := writeUint64(bw, uint64(extraLen)); err != nil {
				return 0, err
			}
			if err := copyFileToWriter(bw, ctrlComp); err != nil {
				return 0, err
			}
			if err := copyFileToWriter(bw, diffComp); err != nil {
				return 0, err
			}
			if err := copyFileToWriter(bw, extraComp); err != nil {
				return 0, err
			}
			_ = os.Remove(ctrlComp)
			_ = os.Remove(diffComp)
			_ = os.Remove(extraComp)

		case OpSymlink:
			if err := writeString16(bw, op.linkTarget); err != nil {
				return 0, err
			}

		default:
			return 0, fmt.Errorf("bpatch: unsupported planned op %d", op.opType)
		}
	}

	if err := bw.Flush(); err != nil {
		return 0, err
	}
	if hdr.Codec == CodecChunks {
		if err := chunks.finish(f, hdr, installerSHA); err != nil {
			return 0, err
		}
	}
	if err := f.Close(); err != nil {
		f = nil
		return 0, err
	}
	f = nil

	fi, err := os.Stat(outPath)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func copyFileToWriter(w io.Writer, srcPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, 64*1024)
	_, err = io.CopyBuffer(w, f, buf)
	return err
}

func atomicCopyFile(srcPath, dstPath string) error {
	parentDir := filepath.Dir(dstPath)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return err
	}
	tmpF, err := os.CreateTemp(parentDir, ".bpatch-out-*")
	if err != nil {
		return err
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

	if err := copyFileToWriter(tmpF, srcPath); err != nil {
		return err
	}
	if err := tmpF.Close(); err != nil {
		tmpF = nil
		return err
	}
	tmpF = nil

	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
