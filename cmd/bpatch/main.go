package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"block/internal/updater/bpatch"
)

type diffResult struct {
	Format        string `json:"format"`
	Codec         uint8  `json:"codec"`
	Kind          uint8  `json:"kind"`
	FromSHA256    string `json:"from_sha256"`
	ToSHA256      string `json:"to_sha256"`
	PatchSHA256   string `json:"patch_sha256"`
	Size          int64  `json:"size"`
	TransferBytes int64  `json:"transfer_bytes,omitempty"`
}

type inspectResult struct {
	Format     string `json:"format"`
	Codec      uint8  `json:"codec"`
	Kind       uint8  `json:"kind"`
	FromSHA256 string `json:"from_sha256"`
	ToSHA256   string `json:"to_sha256"`
	Size       int64  `json:"size"`
}

type applyResult struct {
	ToSHA256 string `json:"to_sha256"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	sub := os.Args[1]
	args := os.Args[2:]

	var err error
	switch sub {
	case "diff-file":
		err = runDiff(args, false)
	case "diff-bundle":
		err = runDiff(args, true)
	case "apply-file":
		err = runApply(args, false)
	case "apply-bundle":
		err = runApply(args, true)
	case "inspect":
		err = runInspect(args)
	case "hash-file":
		err = runHashFile(args)
	case "hash-bundle":
		err = runHashBundle(args, false)
	case "hash-bundle-base":
		err = runHashBundle(args, true)
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", sub)
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "bpatch %s: %v\n", sub, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `Usage:
  bpatch diff-file [--codec auto|brotli|xz|chunks] [--engine auto|hdiffz|bsdiff|go|fast] [--installer-sha256 hex] <base|-> <target> <out>
  bpatch diff-bundle [--codec auto|brotli|xz|chunks] [--engine auto|hdiffz|bsdiff|go|fast] <base.app|-> <target.app> <out>
  bpatch apply-file <patch> <base> <out>
  bpatch apply-bundle <patch> <base.app> <out.app>
  bpatch inspect <patch>
  bpatch hash-file <file>
  bpatch hash-bundle <app>
  bpatch hash-bundle-base <app>`)
}

func parseCodecFlag(s string) (uint8, error) {
	switch s {
	case "", "auto":
		return 0, nil
	case "brotli", "br", bpatch.FormatBrotli:
		return bpatch.CodecBrotli, nil
	case "xz", bpatch.FormatXZ:
		return bpatch.CodecXZ, nil
	case "chunks", bpatch.FormatChunks:
		return bpatch.CodecChunks, nil
	default:
		return 0, fmt.Errorf("invalid codec %q (expected auto, brotli, xz, or chunks)", s)
	}
}

func runDiff(args []string, isBundle bool) error {
	name := "diff-file"
	if isBundle {
		name = "diff-bundle"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	codecStr := fs.String("codec", "auto", "compression codec: auto, brotli, xz, chunks")
	engine := fs.String("engine", "auto", "bsdiff engine: auto, hdiffz, bsdiff, go, fast")
	installer := fs.String("installer-sha256", "", "Windows installer fingerprint for chunk patches")
	skipVerify := fs.Bool("skip-verify", false, "skip post-creation apply verification")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 3 {
		return fmt.Errorf("expected 3 positional arguments: <base> <target> <out>")
	}
	codec, err := parseCodecFlag(*codecStr)
	if err != nil {
		return err
	}
	opts := bpatch.CreateOptions{
		Codec:      codec,
		DiffEngine: *engine,
		SkipVerify: *skipVerify,
	}
	if *installer != "" {
		sum, err := hex.DecodeString(*installer)
		if err != nil || len(sum) != 32 || isBundle || codec != bpatch.CodecChunks {
			return fmt.Errorf("invalid installer fingerprint or patch kind")
		}
		copy(opts.InstallerSHA[:], sum)
	}

	basePath := fs.Arg(0)
	targetPath := fs.Arg(1)
	outPath := fs.Arg(2)

	var hdr bpatch.Header
	if isBundle {
		hdr, err = bpatch.CreateMacBundlePatch(basePath, targetPath, outPath, opts)
	} else {
		hdr, err = bpatch.CreateFilePatch(basePath, targetPath, outPath, opts)
	}
	if err != nil {
		return err
	}

	_, patchHex, err := bpatch.HashFile(outPath)
	if err != nil {
		return err
	}
	fi, err := os.Stat(outPath)
	if err != nil {
		return err
	}

	result := diffResult{
		Format:      hdr.FormatName(),
		Codec:       hdr.Codec,
		Kind:        hdr.Kind,
		FromSHA256:  hdr.FromHex(),
		ToSHA256:    hdr.ToHex(),
		PatchSHA256: patchHex,
		Size:        fi.Size(),
	}
	if codec == bpatch.CodecChunks && basePath != "-" && !opts.SkipVerify {
		result.TransferBytes, err = verifyChunkTransfer(outPath, basePath, result, hdr, opts.InstallerSHA)
		if err != nil {
			return fmt.Errorf("verify indexed transfer: %w", err)
		}
	}
	return printJSON(result)
}

// Replay a range download with the original client's request budget. Checking
// that the entire archive applies cannot detect an unusable index or a patch
// whose missing spans cost more than the installer.
func verifyChunkTransfer(path, base string, result diffResult, hdr bpatch.Header, installer [32]byte) (int64, error) {
	patch, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer patch.Close()
	dst, err := os.CreateTemp("", "bpatch-transfer-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(dst.Name())
	defer dst.Close()
	tail := make([]byte, min(result.Size/2, 256<<10))
	if _, err := patch.ReadAt(tail, result.Size-int64(len(tail))); err != nil {
		return 0, err
	}
	n, err := bpatch.IndexSize(tail, result.Size)
	if err != nil {
		return 0, err
	}
	if n > int64(len(tail)) {
		tail = make([]byte, n)
		if _, err := patch.ReadAt(tail, result.Size-n); err != nil {
			return 0, err
		}
	}
	gaps, err := bpatch.ReuseChunks(context.Background(), dst, base, hdr, installer, result.Size, tail, 0)
	if err != nil {
		return 0, err
	}
	total := int64(len(tail))
	for _, gap := range gaps {
		if _, err := dst.Seek(gap.Start, io.SeekStart); err != nil {
			return 0, err
		}
		n, err := io.CopyN(dst, io.NewSectionReader(patch, gap.Start, gap.End-gap.Start), gap.End-gap.Start)
		if err != nil {
			return 0, err
		}
		total += n
	}
	_, digest, err := bpatch.HashFile(dst.Name())
	if err != nil {
		return 0, err
	}
	if digest != result.PatchSHA256 {
		return 0, fmt.Errorf("reconstructed patch checksum mismatch")
	}
	return total, nil
}

func runApply(args []string, isBundle bool) error {
	if len(args) != 3 {
		return fmt.Errorf("expected 3 arguments: <patch> <base> <out>")
	}
	var toHex string
	var err error
	if isBundle {
		toHex, err = bpatch.ApplyMacBundle(args[0], args[1], args[2], nil)
	} else {
		toHex, err = bpatch.ApplyFile(args[0], args[1], args[2], nil)
	}
	if err != nil {
		return err
	}
	return printJSON(applyResult{ToSHA256: toHex})
}

func runInspect(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("expected 1 argument: <patch>")
	}
	hdr, err := bpatch.ReadHeaderFile(args[0])
	if err != nil {
		return err
	}
	fi, err := os.Stat(args[0])
	if err != nil {
		return err
	}
	return printJSON(inspectResult{
		Format:     hdr.FormatName(),
		Codec:      hdr.Codec,
		Kind:       hdr.Kind,
		FromSHA256: hdr.FromHex(),
		ToSHA256:   hdr.ToHex(),
		Size:       fi.Size(),
	})
}

func runHashFile(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("expected 1 argument: <file>")
	}
	_, hexStr, err := bpatch.HashFile(args[0])
	if err != nil {
		return err
	}
	fmt.Println(hexStr)
	return nil
}

func runHashBundle(args []string, baseOnly bool) error {
	if len(args) != 1 {
		return fmt.Errorf("expected 1 argument: <app>")
	}
	var hexStr string
	var err error
	if baseOnly {
		_, hexStr, err = bpatch.HashMacBundleBase(args[0])
	} else {
		_, hexStr, err = bpatch.HashMacBundle(args[0])
	}
	if err != nil {
		return err
	}
	fmt.Println(hexStr)
	return nil
}

func printJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
