//go:build ignore

// Build the same Go editor for browsers before compiling the desktop or relay.
// Run from the repository root. Only the Go toolchain is needed.
package main

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"block/internal/collab/webasset"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func pack(path, name string) {
	input, err := os.Open(path)
	must(err)
	defer input.Close()
	var buf bytes.Buffer
	writer := gzip.NewWriter
	if name == "editor.wasm" {
		writer = webasset.EditorWriter
	}
	w := writer(&buf)
	_, err = io.Copy(w, input)
	must(err)
	must(w.Close())
	out := filepath.Join("internal", "collab", "web", name+".gz")
	if old, err := os.ReadFile(out); err == nil && bytes.Equal(old, buf.Bytes()) {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), ".wasm-*")
	must(err)
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(buf.Bytes())
	must(err)
	must(tmp.Close())
	must(os.Rename(tmp.Name(), out))
	fmt.Printf("%s (%d KiB)\n", out, buf.Len()/1024)
}

func main() {
	dir, err := os.MkdirTemp("", "block-web-")
	must(err)
	defer os.RemoveAll(dir)
	wasm := filepath.Join(dir, "editor.wasm")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", wasm, "./cmd/block-web")
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	cmd.Stderr = os.Stderr
	must(cmd.Run())
	pack(wasm, "editor.wasm")
	// MyGo 0.9 uses new Function("") as a no-op Promise rejection handler
	// for web fonts, clipboard and fullscreen. Use a static no-op for exactly
	// that call in our bundled Go bridge so the page never needs unsafe-eval.
	bridge, err := os.ReadFile(filepath.Join(runtime.GOROOT(), "lib", "wasm", "wasm_exec.js"))
	must(err)
	construct := []byte(`Reflect.construct(v, args)`)
	if bytes.Count(bridge, construct) != 1 {
		panic("unexpected wasm_exec.js constructor bridge, check Go version")
	}
	bridge = bytes.Replace(bridge, construct, []byte(`v === Function && args.length === 1 && args[0] === "" ? (() => {}) : Reflect.construct(v, args)`), 1)
	js := filepath.Join(dir, "wasm_exec.js")
	must(os.WriteFile(js, bridge, 0600))
	pack(js, "wasm_exec.js")
}
