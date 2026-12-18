import { execFileSync, spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

// MyGo 0.9 has no public mount hook. Keep its module cache read-only and
// apply the UI hooks to a private build copy. Fail visibly on upstream drift.
export function withArrival(root, run) {
  const dep = JSON.parse(execFileSync("go", ["mod", "download", "-json", "github.com/egoist/mygo"], { cwd: root }));
  if (dep.Version !== "v0.9.2" || !dep.Dir) throw new Error("Review the MyGo content arrival hooks for " + dep.Version);
  const dir = mkdtempSync(join(tmpdir(), "block-arrival-"));
  try {
    const mod = join(dir, "block.mod"), src = join(dir, "mygo"), ui = join(src, "ui");
    // The Go cache has read-only directories. Create writable directories
    // rather than inheriting those permissions in the disposable copy.
    function copyModule(from, to) {
      mkdirSync(to);
      for (const entry of readdirSync(from, { withFileTypes: true })) {
        const input = join(from, entry.name), output = join(to, entry.name);
        if (entry.isDirectory()) copyModule(input, output);
        else if (entry.isFile()) copyFileSync(input, output);
      }
    }
    copyModule(dep.Dir, src);
    function patch(file, anchor, replacement) {
      const path = join(ui, file);
      const source = readFileSync(path, "utf8");
      if (source.split(anchor).length !== 2) throw new Error("MyGo arrival hook mismatch in " + file);
      chmodSync(path, 0o644);
      writeFileSync(path, source.replace(anchor, replacement));
    }
    // Core Text's inline-object metrics in 0.9.2 are process-global.
    // A preview must not unpin another window's objects while it typesets.
    // Only the immutable callback addresses are shared between engines.
    const coreText = join("..", "internal", "text", "coretext_darwin.go");
    patch(coreText, "type coreText struct {", "type coreText struct {\n\tblockRuns delegates");
    patch(coreText, "runDelegates.reset(objects)", `if objects > 0 {
        e.blockRuns.create = runDelegates.create
        e.blockRuns.attribute = runDelegates.attribute
        e.blockRuns.callbacks = runDelegates.callbacks
        e.blockRuns.reset(objects)
    }
    runDelegates := &e.blockRuns`);
    // Span-bearing typesetters are never cached. Register the unpin first
    // so it runs after the native typesetter's deferred release.
    patch(coreText, "typesetter = e.newTypesetter(", `if len(spans) > 0 {
            defer e.blockRuns.pinner.Unpin()
        }
        typesetter = e.newTypesetter(`);
    patch("context.go", "type state struct {", "type state struct {\n\tblockArrival int64\n\tblockRows int32\n\tblockSkip, blockEmpty, blockGrew bool");
    patch("runtime.go", "s.laidX, s.laidY = s.scrollX, s.scrollY", "rt.blockCommitArrival(e)\n\ts.laidX, s.laidY = s.scrollX, s.scrollY");
    patch("paint.go", "styled := e.styleFn != nil || r != nil", "styled := e.styleFn != nil || r != nil || e.st.blockArrival != 0");
    patch("paint.go", "if e.flags&flagInvisible != 0 || e.backface", "if e.st.blockArrival != 0 && !e.effecting { p.blockPaintArrival(e) }\n\tif e.flags&flagInvisible != 0 || e.backface");
    // MyGo normally starts a window drag only on an empty DragWindow region.
    // Keep button clicks until the same movement threshold used for data drags.
    patch("runtime.go", "type engine struct {", "type engine struct {\n\tblockWindowPress bool");
    patch("input.go", "rt.downing++", "rt.blockWindowPress = false\n\trt.downing++");
    patch("input.go", "rt.pressDragger = pressDragger(rt, chain, target)",
      "$&\n\trt.blockWindowPress = button == 0 && rt.pressDragger == 0 && rt.blockWindowButton(chain, target)");
    patch("input.go", "rt.pressed.drag.move(rt.now(), dx, dy, x-rt.pointerX, y-rt.pointerY)",
      "$&\n\t\tif rt.blockWindowPress && rt.pressed.drag.far {\n\t\t\trt.blockWindowPress = false\n\t\t\trt.pointerX, rt.pointerY = x, y\n\t\t\trt.pointerCancel(0)\n\t\t\trt.host.startDrag()\n\t\t\treturn\n\t\t}");
    const hooks = readFileSync(join(root, "scripts/mygo-arrival.go"), "utf8");
    writeFileSync(join(ui, "block_arrival.go"), hooks.slice(hooks.indexOf("package ui")));
    copyFileSync(join(root, "internal/ui/arrival.go"), join(ui, "block_arrival_curve.go"));
    writeFileSync(mod, readFileSync(join(root, "go.mod"), "utf8") +
      "\nreplace github.com/egoist/mygo => " + JSON.stringify(src.replaceAll("\\", "/")) + "\n");
    copyFileSync(join(root, "go.sum"), join(dir, "block.sum"));
    return run("-modfile=" + mod);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

if (import.meta.main) {
  const proc = withArrival(process.cwd(), flag => spawnSync("go", ["run", flag, "./cmd/block", ...process.argv.slice(2)], { stdio: "inherit" }));
  if (proc.error) throw proc.error;
  process.exitCode = proc.status ?? 1;
}
