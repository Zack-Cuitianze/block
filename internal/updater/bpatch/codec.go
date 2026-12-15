package bpatch

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// newDecompressor returns a streaming decompressor for the given SectionReader.
// For XZ, it validates the declared LZMA2 dictionary cap before initializing the decoder
// and configures DictCap to lzma.MinDictCap so ulikunitz/xz allocates only what the stream requires.
func newDecompressor(codec uint8, sr *io.SectionReader) (io.Reader, error) {
	switch codec {
	case CodecBrotli:
		return brotli.NewReader(sr), nil
	case CodecChunks:
		dec, err := zstd.NewReader(sr, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<20))
		if err != nil {
			return nil, err
		}
		return dec.IOReadCloser(), nil
	case CodecXZ:
		if err := validateXZDictCap(sr, MaxXZDictCap); err != nil {
			return nil, err
		}
		if _, err := sr.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		return xz.ReaderConfig{
			DictCap:      lzma.MinDictCap,
			SingleStream: true,
		}.NewReader(sr)
	default:
		return nil, fmt.Errorf("bpatch: unsupported codec %d", codec)
	}
}

var xzStreamMagic = [6]byte{0xFD, '7', 'z', 'X', 'Z', 0x00}

// validateXZDictCap inspects the XZ stream header and first block header to guard against
// malicious LZMA2 streams claiming huge dictionary allocations (e.g. 1+ GiB).
func validateXZDictCap(sr *io.SectionReader, maxDict int64) error {
	if _, err := sr.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var hdr [12]byte
	if _, err := io.ReadFull(sr, hdr[:]); err != nil {
		return fmt.Errorf("bpatch: read xz stream header: %w", err)
	}
	if !bytes.Equal(hdr[:6], xzStreamMagic[:]) {
		return errors.New("bpatch: invalid xz stream magic")
	}

	var bhsByte [1]byte
	if _, err := io.ReadFull(sr, bhsByte[:]); err != nil {
		return fmt.Errorf("bpatch: read xz block header size: %w", err)
	}
	if bhsByte[0] == 0 {
		// Empty XZ stream (no blocks, directly followed by index).
		return nil
	}
	headerSize := (int(bhsByte[0]) + 1) * 4
	if headerSize < 8 || headerSize > 1024 {
		return fmt.Errorf("bpatch: invalid xz block header size %d", headerSize)
	}
	bh := make([]byte, headerSize)
	bh[0] = bhsByte[0]
	if _, err := io.ReadFull(sr, bh[1:]); err != nil {
		return fmt.Errorf("bpatch: read xz block header: %w", err)
	}

	// Parse block header fields (excluding leading size byte and trailing 4-byte CRC32).
	body := bh[1 : headerSize-4]
	if len(body) < 1 {
		return errors.New("bpatch: truncated xz block header")
	}
	flags := body[0]
	filterCount := int(flags&0x03) + 1
	if filterCount != 1 {
		return fmt.Errorf("bpatch: unsupported xz filter count %d", filterCount)
	}
	pos := 1
	if flags&0x40 != 0 {
		// Compressed size uvarint
		_, n := binary.Uvarint(body[pos:])
		if n <= 0 {
			return errors.New("bpatch: invalid xz compressed size field")
		}
		pos += n
	}
	if flags&0x80 != 0 {
		// Uncompressed size uvarint
		_, n := binary.Uvarint(body[pos:])
		if n <= 0 {
			return errors.New("bpatch: invalid xz uncompressed size field")
		}
		pos += n
	}
	if pos >= len(body) {
		return errors.New("bpatch: missing xz filter descriptor")
	}
	filterID, n := binary.Uvarint(body[pos:])
	if n <= 0 || filterID != 0x21 {
		return fmt.Errorf("bpatch: unsupported xz filter id 0x%x", filterID)
	}
	pos += n
	propSize, n := binary.Uvarint(body[pos:])
	if n <= 0 || propSize != 1 {
		return fmt.Errorf("bpatch: invalid lzma2 filter property size %d", propSize)
	}
	pos += n
	if pos >= len(body) {
		return errors.New("bpatch: missing lzma2 dict property byte")
	}
	dc, err := lzma.DecodeDictCap(body[pos])
	if err != nil {
		return fmt.Errorf("bpatch: invalid lzma2 dict property: %w", err)
	}
	if dc > maxDict {
		return fmt.Errorf("bpatch: xz dictionary %d exceeds limit %d", dc, maxDict)
	}
	return nil
}

// chooseXZDict picks an LZMA2 dictionary size suited to rawSize and bounded by maxDict.
func chooseXZDict(rawSize int64, maxDict int) int {
	if maxDict < 64<<10 {
		maxDict = 64 << 10
	}
	var d int
	switch {
	case rawSize <= 64<<10:
		d = 64 << 10
	case rawSize <= 256<<10:
		d = 256 << 10
	case rawSize <= 1<<20:
		d = 1 << 20
	case rawSize <= 2<<20:
		d = 2 << 20
	case rawSize <= 4<<20:
		d = 4 << 20
	case rawSize <= 8<<20:
		d = 8 << 20
	default:
		d = 16 << 20
	}
	if d > maxDict {
		d = maxDict
	}
	return d
}

// chooseBrotliLGWin picks a standard RFC 7932 brotli window (10..24) bounded by maxLGWin.
func chooseBrotliLGWin(rawSize int64, maxLGWin int) int {
	if maxLGWin < 16 {
		maxLGWin = 16
	}
	if maxLGWin > 24 {
		maxLGWin = 24
	}
	var w int
	switch {
	case rawSize <= 64<<10:
		w = 16
	case rawSize <= 256<<10:
		w = 18
	case rawSize <= 1<<20:
		w = 20
	case rawSize <= 4<<20:
		w = 22
	default:
		w = 24
	}
	if w > maxLGWin {
		w = maxLGWin
	}
	return w
}

// compressFileToFile compresses rawPath into compPath using codec.
// For XZ, prefers the native `xz` CLI (--lzma2=preset=6,dict=...) and falls back to ulikunitz/xz.
// For Brotli, prefers the native `brotli` CLI (-q 9 -w ...) and falls back to andybalholm/brotli.
func compressFileToFile(codec uint8, rawPath, compPath string, rawSize int64, maxXZDict int, maxBrotliLGWin int) (int64, error) {
	switch codec {
	case CodecXZ:
		dict := chooseXZDict(rawSize, maxXZDict)
		if err := compressXZCLI(rawPath, compPath, dict); err == nil {
			fi, err := os.Stat(compPath)
			if err == nil {
				return fi.Size(), nil
			}
		}
		return compressXZGo(rawPath, compPath, dict)
	case CodecBrotli:
		lgwin := chooseBrotliLGWin(rawSize, maxBrotliLGWin)
		if err := compressBrotliCLI(rawPath, compPath, lgwin); err == nil {
			fi, err := os.Stat(compPath)
			if err == nil {
				return fi.Size(), nil
			}
		}
		return compressBrotliGo(rawPath, compPath, lgwin)
	default:
		return 0, fmt.Errorf("bpatch: unsupported codec %d", codec)
	}
}

func compressXZCLI(rawPath, compPath string, dict int) error {
	xzBin, err := exec.LookPath("xz")
	if err != nil {
		return err
	}
	inF, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer inF.Close()

	outF, err := os.Create(compPath)
	if err != nil {
		return err
	}
	defer func() {
		if outF != nil {
			outF.Close()
		}
	}()

	lzmaArg := fmt.Sprintf("--lzma2=preset=6,dict=%d", dict)
	cmd := exec.Command(xzBin, "-c", "--format=xz", "--check=crc64", "--threads=1", lzmaArg)
	cmd.Stdin = inF
	cmd.Stdout = outF
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		outF.Close()
		outF = nil
		_ = os.Remove(compPath)
		return fmt.Errorf("xz cli failed: %w (%s)", err, stderr.String())
	}
	err = outF.Close()
	outF = nil
	return err
}

func compressXZGo(rawPath, compPath string, dict int) (int64, error) {
	inF, err := os.Open(rawPath)
	if err != nil {
		return 0, err
	}
	defer inF.Close()

	outF, err := os.Create(compPath)
	if err != nil {
		return 0, err
	}
	defer func() {
		if outF != nil {
			outF.Close()
		}
	}()

	w, err := xz.WriterConfig{DictCap: dict}.NewWriter(outF)
	if err != nil {
		return 0, err
	}
	buf := make([]byte, 64*1024)
	if _, err := io.CopyBuffer(w, inF, buf); err != nil {
		w.Close()
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	if err := outF.Close(); err != nil {
		outF = nil
		return 0, err
	}
	outF = nil
	fi, err := os.Stat(compPath)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func compressBrotliCLI(rawPath, compPath string, lgwin int) error {
	brBin, err := exec.LookPath("brotli")
	if err != nil {
		return err
	}
	inF, err := os.Open(rawPath)
	if err != nil {
		return err
	}
	defer inF.Close()

	outF, err := os.Create(compPath)
	if err != nil {
		return err
	}
	defer func() {
		if outF != nil {
			outF.Close()
		}
	}()

	cmd := exec.Command(brBin, "-c", "-q", "9", "-w", strconv.Itoa(lgwin))
	cmd.Stdin = inF
	cmd.Stdout = outF
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		outF.Close()
		outF = nil
		_ = os.Remove(compPath)
		return fmt.Errorf("brotli cli failed: %w (%s)", err, stderr.String())
	}
	err = outF.Close()
	outF = nil
	return err
}

func compressBrotliGo(rawPath, compPath string, lgwin int) (int64, error) {
	inF, err := os.Open(rawPath)
	if err != nil {
		return 0, err
	}
	defer inF.Close()

	outF, err := os.Create(compPath)
	if err != nil {
		return 0, err
	}
	defer func() {
		if outF != nil {
			outF.Close()
		}
	}()

	w := brotli.NewWriterOptions(outF, brotli.WriterOptions{
		Quality: 9,
		LGWin:   lgwin,
	})
	buf := make([]byte, 64*1024)
	if _, err := io.CopyBuffer(w, inF, buf); err != nil {
		w.Close()
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	if err := outF.Close(); err != nil {
		outF = nil
		return 0, err
	}
	outF = nil
	fi, err := os.Stat(compPath)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}
