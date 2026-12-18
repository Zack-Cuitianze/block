package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"time"

	"block/internal/updater/bpatch"
)

// Set by the Windows build from the installer and file-association scripts.
// Replacing just block.exe cannot perform a change to either of those.
var BuildInstallerSHA256 string

var errChunksUnavailable = errors.New("no compatible reusable chunks")

func downloadChunkPatch(ctx context.Context, cand LabeledURL, dest string, sel *deltaSelection, fullSize int64, progress DownloadProgressCallback) (int64, error) {
	var installer [32]byte
	if runtime.GOOS == "windows" {
		hash, err := decodeSHA256Hex32(BuildInstallerSHA256)
		if err != nil || hash == installer {
			return 0, errChunksUnavailable
		}
		installer = hash
	}

	delta := sel.Delta
	size, digest := delta.Size, delta.EffectiveSHA256()
	if size > int64(bpatch.MaxCompressedSize) {
		return 0, errChunksUnavailable
	}
	// Fetch the index once and reuse the validated redirect for this asset.
	// The mirror issues one short-lived download ticket per reservation.
	source := cand.URL
	readTail := func(start int64, buf []byte) error {
		stream, _, err := openDownloadBytes(ctx, source, digest, start, start+int64(len(buf)), size)
		if err != nil {
			return err
		}
		defer stream.Close()
		source = stream.resolvedURL
		_, err = io.ReadFull(stream, buf)
		return err
	}
	tail := make([]byte, min(size/2, 256<<10))
	if err := readTail(size-int64(len(tail)), tail); err != nil {
		return 0, err
	}
	n, err := bpatch.IndexSize(tail, size)
	if err != nil {
		return 0, err
	}
	if n > int64(len(tail)) {
		missing := make([]byte, n-int64(len(tail)), n)
		if err := readTail(size-n, missing); err != nil {
			return 0, err
		}
		tail = append(missing, tail...)
	}

	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	gaps, err := bpatch.ReuseChunks(ctx, f, sel.BasePath, sel.ExpectedHdr, installer, size, tail, fullSize)
	if err != nil {
		if errors.Is(err, bpatch.ErrIncompatibleInstaller) {
			return 0, fmt.Errorf("%w: installer changed", errChunksUnavailable)
		}
		return 0, err
	}
	done := int64(len(tail))
	total := done
	for _, gap := range gaps {
		total += gap.End - gap.Start
	}
	if total >= size || total >= fullSize {
		logInfo("download.delta_chunks_skipped", "asset", delta.Name, "transfer_bytes", total, "reused_bytes", size-total, "full_bytes", fullSize)
		return 0, errChunksUnavailable
	}
	logInfo("download.delta_chunks", "asset", delta.Name, "transfer_bytes", total, "reused_bytes", size-total, "ranges", len(gaps))

	start := time.Now()
	var lastTick time.Time
	var mu sync.Mutex
	advance := func(n int) {
		mu.Lock()
		defer mu.Unlock()
		done += int64(n)
		if progress != nil && (time.Since(lastTick) >= 80*time.Millisecond || done == total) {
			lastTick = time.Now()
			speed := float64(done-int64(len(tail))) / (1 << 20) / max(0.05, time.Since(start).Seconds())
			progress(done, total, speed, cand.Channel, done == total)
		}
	}
	advance(0)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var failed sync.Once
	var failure error
	queue := make(chan bpatch.ByteRange, len(gaps))
	for _, gap := range gaps {
		queue <- gap
	}
	close(queue)
	for range min(4, len(gaps)) {
		wg.Go(func() {
			buf := make([]byte, 64<<10)
			for gap := range queue {
				if ctx.Err() != nil {
					return
				}
				if err := fetchChunkRange(ctx, source, digest, size, gap, f, buf, advance); err != nil {
					failed.Do(func() { failure = err; cancel() })
					return
				}
			}
		})
	}
	wg.Wait()
	if failure != nil {
		return 0, failure
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := VerifyFileSHA256(dest, digest); err != nil {
		return 0, fmt.Errorf("assembled chunk patch: %w", err)
	}
	return total, nil
}

func fetchChunkRange(ctx context.Context, source, digest string, size int64, gap bpatch.ByteRange, f *os.File, buf []byte, advance func(int)) error {
	stream, _, err := openDownloadBytes(ctx, source, digest, gap.Start, gap.End, size)
	if err != nil {
		return err
	}
	defer stream.Close()
	for pos := gap.Start; pos < gap.End; {
		n, err := io.ReadFull(stream, buf[:min(int64(len(buf)), gap.End-pos)])
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(buf[:n], pos); err != nil {
			return err
		}
		pos += int64(n)
		advance(n)
	}
	return nil
}
