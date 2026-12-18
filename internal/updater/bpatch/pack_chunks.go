package bpatch

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
)

// Compress changing code together instead of resetting the dictionary every
// few KiB. Keep identical frames and already-compressed resources (including
// the embedded web editor) individually reusable. The reference influences
// packing only: all literal bytes are present and any installation can use
// the index. Older readers already fetch gaps between its records.
func packChunkFrames(op plannedOp, emit func(frame []byte, reusable bool) error) error {
	ctx := context.Background()
	if op.chunkReference == "" {
		return walkFrames(ctx, op.rawPath, func(_, frame []byte, _ [32]byte) error {
			return emit(frame, true)
		})
	}
	known := make(map[[32]byte]bool)
	if err := walkFrames(ctx, op.chunkReference, func(_, _ []byte, hash [32]byte) error {
		known[hash] = true
		return nil
	}); err != nil {
		return err
	}

	const minGroup = 256 << 10
	var pending []byte
	var small [][]byte
	flush := func() error {
		if len(pending) >= minGroup {
			// The streaming decoder in the first indexed clients limits the
			// Zstd window to 1 MiB. Only the packaging runner needs zstd.
			cmd := exec.Command("zstd", "-q", "--single-thread", "-19", "--zstd=wlog=20", "--no-check", "-c")
			cmd.Stdin = bytes.NewReader(pending)
			frame, err := cmd.Output()
			if err != nil {
				return fmt.Errorf("bpatch: compress chunk group: %w", err)
			}
			if err := emit(frame, false); err != nil {
				return err
			}
		} else {
			for _, frame := range small {
				if err := emit(frame, true); err != nil {
					return err
				}
			}
		}
		pending = pending[:0]
		small = nil
		return nil
	}
	first := true // Always leave a nonempty index, even for unrelated files.
	err := walkFrames(ctx, op.rawPath, func(raw, frame []byte, hash [32]byte) error {
		if first || known[hash] || len(frame)*100 >= len(raw)*97 {
			first = false
			if err := flush(); err != nil {
				return err
			}
			return emit(frame, true)
		}
		pending = append(pending, raw...)
		if len(pending) < minGroup {
			small = append(small, bytes.Clone(frame))
		}
		if len(pending) >= 16<<20 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}
