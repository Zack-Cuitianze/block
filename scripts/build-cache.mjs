import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { lstatSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import {
  feedbackBuildHash, installPath, normalizeArch, normalizePlatform, readAppVersion, resolveBuildChannel,
} from "./app-bundle.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));

function argValue(flag, argv) {
  const eq = argv.find((a) => a.startsWith(`${flag}=`));
  if (eq) return eq.slice(flag.length + 1);
  const idx = argv.indexOf(flag);
  if (idx >= 0 && idx + 1 < argv.length) return argv[idx + 1];
  return null;
}

export function buildOptions(argv = []) {
  const rawPlatform = argValue("--platform", argv) || process.env.BLOCK_PLATFORM || process.platform;
  const rawArch = argValue("--arch", argv) || process.env.BLOCK_ARCH || process.arch;
  const platform = normalizePlatform(rawPlatform);
  const arch = normalizeArch(rawArch);
  const hostPlatform = normalizePlatform(process.platform);
  const hostArch = normalizeArch(process.arch);
  const noInstall = argv.includes("--no-install") || process.env.BLOCK_NO_INSTALL === "1";
  const install = !noInstall && platform === hostPlatform && arch === hostArch;
  const profile = argValue("--profile", argv) || process.env.BLOCK_PROFILE || (install ? "fast" : "release");
  const useMygo = argv.includes("--mygo") || process.env.BLOCK_USE_MYGO === "1";
  return { install, profile, platform, arch, useMygo };
}

// Hash the actual inputs, including unstaged and newly created source files.
// A clean ship archive only contains the committed tree. No paths or timestamps
// from the checkout go into the key, so another worktree can reuse the install.
export function buildFingerprint(options, dir = root) {
  try {
    return hashInputs(options, dir);
  } catch (error) {
    // A cache failure must never prevent a real build.
    console.warn(`[build] 无法确认输入是否相同，继续构建。 ${error.message}`);
    return null;
  }
}

function hashInputs(options, dir) {
  const args = dir === root
    ? ["ls-files", "-z", "--cached", "--others", "--exclude-standard"]
    : ["ls-tree", "-rz", "--name-only", "HEAD"];
  const names = execFileSync("git", args, { cwd: root, encoding: "utf8", maxBuffer: 16 << 20 }).split("\0");
  const skipWeb = process.env.BLOCK_SKIP_WEB_BUILD === "1";
  if (skipWeb) names.push("internal/collab/web/editor.wasm.gz", "internal/collab/web/wasm_exec.js.gz");
  if (options.platform === "windows") names.push(`cmd/block/rsrc_windows_${options.arch}.syso`);
  const go = execFileSync("go", ["env", "GOVERSION", "GOFLAGS", "GOEXPERIMENT", "GOAMD64", "GOARM64", "GOWORK"], {
    cwd: dir, encoding: "utf8",
  });
  const hash = createHash("sha256");
  hash.update(JSON.stringify([options, go, skipWeb, resolveBuildChannel(dir), feedbackBuildHash(root)]));
  for (const name of names.sort()) {
    if (!name || name.endsWith("_test.go") || name.startsWith("assets/remote/")) continue;
    if (!/^(?:assets|cmd|editorkit|internal|resources|store|scripts|updates)\//.test(name)
      && !/^(?:go\.(?:mod|sum|work|work\.sum)|package\.json|mygo\.json|THIRD_PARTY_NOTICES\.md)$/.test(name)) continue;
    if (name === "updates/nightly-feed.json") continue;
    let data;
    try {
      data = readFileSync(join(dir, name));
    } catch (error) {
      if (error.code === "ENOENT") continue; // locally deleted
      throw error;
    }
    // Release automation writes back the public version independently of the build.
    if (name === "package.json" || name === "mygo.json") {
      const manifest = JSON.parse(data);
      delete manifest.version;
      data = Buffer.from(JSON.stringify(manifest));
    }
    hash.update(`\0${name}\0${data.length}\0`).update(data);
  }
  return hash.digest("hex");
}

function installedTarget() {
  if (process.platform === "darwin") return installPath;
  if (process.platform === "win32") {
    return join(process.env.LOCALAPPDATA || join(homedir(), "AppData", "Local"), "Programs", "Block", "block.exe");
  }
  return join(process.env.HOME || homedir(), ".local", "bin", "block");
}

function installedState() {
  const target = installedTarget();
  const paths = process.platform === "darwin"
    ? ["MacOS/block", "Info.plist", "_CodeSignature/CodeResources", "Resources/AppIcon.icns",
       "Resources/DocumentIcon.icns", "Resources/THIRD_PARTY_NOTICES.md"].map(p => join(target, "Contents", p))
    : [target];
  return JSON.stringify(paths.map(path => {
    const st = lstatSync(path, { bigint: true });
    if (!st.isFile()) throw new Error(`Unexpected installed file: ${path}`);
    return [path, st.dev, st.ino, st.size, st.ctimeNs, st.mtimeNs].join(":");
  }));
}

export function reuseInstall(file, options) {
  try {
    const last = JSON.parse(readFileSync(file, "utf8"));
    if (!last.key || last.state !== installedState() || last.key !== buildFingerprint(options)) return null;
    if (readAppVersion(root).localeCompare(last.version, "en", { numeric: true }) > 0) return null;
    console.log(`[build] 内容未变，沿用 v${last.version}，跳过编译和推送。`);
    return { artifact: installedTarget(), installedPath: installedTarget() };
  } catch {
    return null;
  }
}

// Capture the installed files immediately. A different install during push
// must not be remembered as the output of this compilation.
export function rememberInstall(file, key, version) {
  const record = JSON.stringify({ key, version, state: installedState() });
  return () => {
    const tmp = `${file}.${process.pid}`;
    writeFileSync(tmp, record);
    renameSync(tmp, file);
  };
}
