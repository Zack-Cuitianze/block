import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  createReadStream,
  createWriteStream,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { Readable } from "node:stream";
import { pipeline } from "node:stream/promises";
import { fileURLToPath } from "node:url";
import { WINDOWS_INSTALLER_GUARD_PATHS, windowsInstallerFingerprint } from "../app-bundle.mjs";
import {
  CHUNK_BASELINE,
  CHUNK_FORMAT,
  DELTA_TARGET_ASSETS,
  deltaAssetName,
  isDeltaAsset,
  parseDeltaAssetName,
} from "./allowed-assets.mjs";
import { compareVersions, gh, REPO, ROOT, versionFromTag } from "./select-release.mjs";

const VALID_FORMATS = new Set(["bpatch-br-v1", "bpatch-xz-v1", CHUNK_FORMAT]);
const SHA256_HEX_RE = /^[0-9a-f]{64}$/;
const SHA256_DIGEST_RE = /^sha256:([0-9a-f]{64})$/i;
// These stable clients predate indexed patches. A rolling list of stable
// releases would silently drop them as soon as newer builds are promoted.
const EXACT_ONLY_STABLES = ["1.0.1153", "1.0.1088", "1.0.1085", "1.0.1072"];
// Long steps keep cumulative downloads small. Count published builds, since
// cancelled builds leave gaps in version numbers. With two recent nightlies,
// one current stable and the chunk archive this fits 10 slots per platform.
const NIGHTLY_BRIDGES = [5, 16];

function warn(msg) {
  const safe = String(msg || "").replace(/[\r\n]+/g, " ");
  console.warn(`::warning title=generate-deltas::${safe}`);
}

function getGithubToken() {
  return (process.env.GH_TOKEN || process.env.GITHUB_TOKEN || "").trim();
}

function githubApiHeaders({ accept = "application/vnd.github+json" } = {}) {
  const headers = {
    Accept: accept,
    "User-Agent": "block-release-deltas",
    "X-GitHub-Api-Version": "2022-11-28",
  };
  const token = getGithubToken();
  if (token) {
    headers.Authorization = `Bearer ${token}`;
  }
  return headers;
}

async function fetchJsonWithRetry(url, { attempts = 3 } = {}) {
  let lastError;
  for (let i = 1; i <= attempts; i += 1) {
    try {
      const res = await fetch(url, { headers: githubApiHeaders() });
      if (res.status === 404) {
        const err = new Error(`HTTP 404 for ${url}`);
        err.status = 404;
        throw err;
      }
      if (!res.ok) {
        const text = await res.text().catch(() => "");
        const err = new Error(`HTTP ${res.status} for ${url}: ${text.slice(0, 200)}`);
        err.status = res.status;
        throw err;
      }
      return await res.json();
    } catch (err) {
      lastError = err;
      if (err?.status === 404 || i === attempts) break;
      await new Promise((r) => setTimeout(r, 1000 * i));
    }
  }
  throw lastError;
}

async function fetchReleaseListPage(repo, page) {
  const url = `https://api.github.com/repos/${repo}/releases?per_page=100&page=${page}`;
  try {
    const data = await fetchJsonWithRetry(url);
    if (Array.isArray(data)) return data;
  } catch (err) {
    if (!getGithubToken()) {
      try {
        const data = JSON.parse(gh(["api", `repos/${repo}/releases?per_page=100&page=${page}`]));
        if (Array.isArray(data)) return data;
      } catch {}
    }
    throw err;
  }
  throw new Error(`Unexpected releases page ${page} payload`);
}

async function fetchReleaseByTag(repo, tag) {
  const url = `https://api.github.com/repos/${repo}/releases/tags/${encodeURIComponent(tag)}`;
  try {
    return await fetchJsonWithRetry(url);
  } catch (err) {
    if (err?.status === 404) return null;
    if (!getGithubToken()) {
      try {
        return JSON.parse(gh(["api", `repos/${repo}/releases/tags/${encodeURIComponent(tag)}`]));
      } catch {}
    }
    throw err;
  }
}

function findAssetOnRelease(release, assetName) {
  const assets = Array.isArray(release?.assets) ? release.assets : [];
  return assets.find(
    (a) =>
      a?.name === assetName
      && (!a.state || a.state === "uploaded")
      && Number(a.size) > 0
      && Boolean(a.browser_download_url || a.id),
  ) || null;
}

export async function selectBaselineReleases({
  repo = REPO,
  target,
  toVersion,
  fromTags = [],
  maxNightly = 2,
  maxStable = 1,
  withBridges = false,
} = {}) {
  const assetName = DELTA_TARGET_ASSETS[target];
  if (!assetName) throw new Error(`Unsupported delta target: ${target}`);

  if (fromTags.length > 0) {
    const seen = new Set();
    const selected = [];
    for (const raw of fromTags) {
      const ver = versionFromTag(raw);
      if (!ver) {
        warn(`Skipping invalid --from-tags entry: ${raw}`);
        continue;
      }
      if (compareVersions(ver, toVersion) >= 0) {
        warn(`Skipping baseline ${raw}: version ${ver} is not older than ${toVersion}`);
        continue;
      }
      const tag = raw.startsWith("v") ? raw : `v${ver}`;
      if (seen.has(tag)) continue;
      seen.add(tag);
      const release = await fetchReleaseByTag(repo, tag);
      if (!release || release.draft) {
        warn(`Skipping baseline ${tag}: published release not found`);
        continue;
      }
      const asset = findAssetOnRelease(release, assetName);
      if (!asset) {
        warn(`Skipping baseline ${tag}: missing ${assetName}`);
        continue;
      }
      selected.push({ tag: release.tag_name, version: ver, prerelease: Boolean(release.prerelease), asset });
    }
    return selected.sort((a, b) => compareVersions(b.version, a.version));
  }

  const nightlies = [];
  const stables = [];
  const seenVersions = new Set();
  const maxPages = 5;

  for (let page = 1; page <= maxPages; page += 1) {
    const batch = await fetchReleaseListPage(repo, page);
    if (batch.length === 0) break;
    for (const release of batch) {
      if (!release || release.draft) continue;
      const ver = versionFromTag(release.tag_name);
      if (!ver || !/^\d+\.\d+\.\d+$/.test(ver)) continue;
      if (compareVersions(ver, toVersion) >= 0) continue;
      if (seenVersions.has(ver)) continue;
      const asset = findAssetOnRelease(release, assetName);
      if (!asset) continue;
      seenVersions.add(ver);
      const item = {
        tag: release.tag_name,
        version: ver,
        prerelease: Boolean(release.prerelease),
        asset,
      };
      if (item.prerelease) {
        nightlies.push(item);
      } else {
        stables.push(item);
      }
    }
    const enoughNightly = nightlies.length >= (withBridges ? Math.max(maxNightly, ...NIGHTLY_BRIDGES) : maxNightly);
    const enoughStable = stables.length >= maxStable;
    if ((enoughNightly && enoughStable) || batch.length < 100) break;
  }

  nightlies.sort((a, b) => compareVersions(b.version, a.version));
  stables.sort((a, b) => compareVersions(b.version, a.version));

  const dedup = new Map();
  for (const item of [...nightlies.slice(0, maxNightly), ...stables.slice(0, maxStable)]) {
    if (!dedup.has(item.tag)) dedup.set(item.tag, item);
  }
  if (withBridges) {
    for (const distance of NIGHTLY_BRIDGES) {
      const item = nightlies[distance - 1];
      if (item) dedup.set(item.tag, item);
    }
    for (const version of EXACT_ONLY_STABLES) {
      if (compareVersions(version, toVersion) >= 0) continue;
      const tag = "v" + version;
      if (dedup.has(tag)) continue;
      const known = stables.find((item) => item.tag === tag);
      if (known) {
        dedup.set(tag, known);
        continue;
      }
      const release = await fetchReleaseByTag(repo, tag);
      const asset = findAssetOnRelease(release, assetName);
      if (asset && !release.draft && !release.prerelease && release.tag_name === tag) {
        dedup.set(tag, { tag, version, prerelease: false, asset });
      }
    }
  }
  return Array.from(dedup.values()).sort((a, b) => compareVersions(b.version, a.version));
}

export async function windowsInstallerChangedSince(fromTag, { headRef = "HEAD", repo = REPO } = {}) {
  try {
    const verify = spawnSync("git", ["rev-parse", "--verify", "--quiet", `${fromTag}^{commit}`], {
      cwd: ROOT,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    });
    if (verify.status === 0) {
      const diff = execFileSync(
        "git",
        ["diff", "--name-only", `${fromTag}..${headRef}`, "--", ...WINDOWS_INSTALLER_GUARD_PATHS],
        { cwd: ROOT, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] },
      );
      const changed = diff.split("\n").map((s) => s.trim()).filter(Boolean);
      return { changed: changed.length > 0, files: changed, source: "git" };
    }
  } catch {}

  try {
    // Packaging runs on a shallow checkout. Compare the actual installer
    // inputs: GitHub's compare endpoint truncates long lists of changed files.
    const content = async (ref, path) => {
      if (ref === "HEAD") return readFileSync(join(ROOT, path));
      const url = `https://api.github.com/repos/${repo}/contents/${path}?ref=${encodeURIComponent(ref)}`;
      const file = await fetchJsonWithRetry(url, { attempts: 2 });
      if (file?.encoding !== "base64" || !file.content) throw new Error(`Missing ${path} at ${ref}`);
      return Buffer.from(file.content, "base64");
    };
    const files = [];
    for (const path of WINDOWS_INSTALLER_GUARD_PATHS) {
      const [before, after] = await Promise.all([content(fromTag, path), content(headRef, path)]);
      if (!before.equals(after)) files.push(path);
    }
    return { changed: files.length > 0, files, source: "github-contents" };
  } catch (err) {
    warn(`Unable to verify Windows installer diff since ${fromTag}: ${err?.message || err}`);
  }
  return { changed: false, files: [], source: "unavailable" };
}

function sha256File(filePath) {
  return new Promise((resolveHash, rejectHash) => {
    const hash = createHash("sha256");
    const stream = createReadStream(filePath);
    stream.on("data", (chunk) => hash.update(chunk));
    stream.on("error", rejectHash);
    stream.on("end", () => resolveHash(hash.digest("hex")));
  });
}

async function downloadAsset(asset, destPath, { repo = REPO } = {}) {
  const token = getGithubToken();
  let lastError;
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    try {
      let downloadUrl = asset.browser_download_url;
      let useAuth = false;

      if (token && asset.id) {
        const apiUrl = `https://api.github.com/repos/${repo}/releases/assets/${asset.id}`;
        const redirectRes = await fetch(apiUrl, {
          headers: githubApiHeaders({ accept: "application/octet-stream" }),
          redirect: "manual",
        });
        if (redirectRes.status >= 300 && redirectRes.status < 400 && redirectRes.headers.get("location")) {
          downloadUrl = redirectRes.headers.get("location");
          await redirectRes.body?.cancel?.().catch(() => {});
          useAuth = false;
        } else if (redirectRes.ok && redirectRes.body) {
          await pipeline(Readable.fromWeb(redirectRes.body), createWriteStream(destPath));
          downloadUrl = "";
        } else {
          await redirectRes.body?.cancel?.().catch(() => {});
        }
      }

      if (downloadUrl) {
        const headers = { "User-Agent": "block-release-deltas" };
        if (useAuth && token) headers.Authorization = `Bearer ${token}`;
        const res = await fetch(downloadUrl, { headers, redirect: "follow" });
        if (!res.ok || !res.body) {
          throw new Error(`HTTP ${res.status} downloading ${asset.name}`);
        }
        await pipeline(Readable.fromWeb(res.body), createWriteStream(destPath));
      }

      const actualSize = statSync(destPath).size;
      if (Number(asset.size) > 0 && actualSize !== Number(asset.size)) {
        throw new Error(`Size mismatch for ${asset.name}: got ${actualSize}, expected ${asset.size}`);
      }
      const digestMatch = SHA256_DIGEST_RE.exec(String(asset.digest || "").trim());
      if (digestMatch) {
        const expected = digestMatch[1].toLowerCase();
        const actual = (await sha256File(destPath)).toLowerCase();
        if (actual !== expected) {
          throw new Error(`SHA-256 mismatch for ${asset.name}: got ${actual}, expected ${expected}`);
        }
      }
      return destPath;
    } catch (err) {
      lastError = err;
      rmSync(destPath, { force: true });
      if (attempt < 3) await new Promise((r) => setTimeout(r, 1500 * attempt));
    }
  }
  throw lastError;
}

function resolve7zCommand() {
  for (const candidate of ["7z", "7zz", "7za"]) {
    const check = spawnSync(candidate, ["--help"], { stdio: "ignore" });
    if (!check.error) return candidate;
  }
  throw new Error("7z / 7zz / 7za is required to extract block.exe from Windows setup.exe");
}

function extractWindowsExe(setupExePath, extractDir) {
  const sevenZip = resolve7zCommand();
  mkdirSync(extractDir, { recursive: true });
  const res = spawnSync(
    sevenZip,
    ["e", "-y", "-r", setupExePath, `-o${extractDir}`, "block.exe.new", "block.exe"],
    {
      encoding: "utf8",
      maxBuffer: 16 * 1024 * 1024,
    },
  );
  if (res.error) throw res.error;
  if (res.status !== 0) {
    throw new Error(`${sevenZip} failed (${res.status}): ${(res.stderr || res.stdout || "").trim()}`);
  }
  for (const name of ["block.exe.new", "block.exe"]) {
    const exePath = join(extractDir, name);
    if (existsSync(exePath) && statSync(exePath).size > 0) {
      return exePath;
    }
  }
  throw new Error(`Extracted block.exe(.new) missing or empty in ${extractDir}`);
}

function mountDmg(dmgPath, mountPoint) {
  mkdirSync(mountPoint, { recursive: true });
  const attach = spawnSync(
    "hdiutil",
    ["attach", "-nobrowse", "-noautoopen", "-readonly", "-mountpoint", mountPoint, dmgPath],
    { encoding: "utf8", maxBuffer: 16 * 1024 * 1024 },
  );
  if (attach.error) throw attach.error;
  if (attach.status !== 0) {
    throw new Error(`hdiutil attach failed (${attach.status}): ${(attach.stderr || attach.stdout || "").trim()}`);
  }
  const preferred = join(mountPoint, "Block.app");
  if (existsSync(preferred)) return preferred;
  const fallback = readdirSync(mountPoint).find((entry) => entry.endsWith(".app"));
  if (fallback) return join(mountPoint, fallback);
  throw new Error(`No .app bundle found inside mounted DMG ${dmgPath}`);
}

function detachDmg(mountPoint) {
  const quiet = spawnSync("hdiutil", ["detach", mountPoint, "-quiet"], { stdio: "ignore" });
  if (quiet.status !== 0) {
    spawnSync("hdiutil", ["detach", mountPoint, "-force", "-quiet"], { stdio: "ignore" });
  }
}

function prepareBpatchRunner(explicitBin, workDir) {
  if (explicitBin) {
    const resolved = resolve(explicitBin);
    if (!existsSync(resolved)) {
      throw new Error(`--bpatch-bin does not exist: ${resolved}`);
    }
    return { cmd: resolved, prefixArgs: [] };
  }
  const ext = process.platform === "win32" ? ".exe" : "";
  const builtBin = join(workDir, `bpatch${ext}`);
  const build = spawnSync("go", ["build", "-o", builtBin, "./cmd/bpatch"], {
    cwd: ROOT,
    env: { ...process.env, CGO_ENABLED: "0" },
    encoding: "utf8",
    maxBuffer: 32 * 1024 * 1024,
  });
  if (!build.error && build.status === 0 && existsSync(builtBin)) {
    return { cmd: builtBin, prefixArgs: [] };
  }
  warn(`Prebuilding ./cmd/bpatch failed, falling back to 'go run ./cmd/bpatch': ${(build.stderr || build.error?.message || "").trim()}`);
  return { cmd: "go", prefixArgs: ["run", "./cmd/bpatch"] };
}

function runBpatchDiff(runner, { subcommand, basePath, targetPath, outPath, installerSHA }, codec = "auto") {
  const args = [...runner.prefixArgs, subcommand, "--engine", "fast"];
  if (codec !== "auto") args.push("--codec", codec);
  if (installerSHA) args.push("--installer-sha256", installerSHA);
  args.push(basePath, targetPath, outPath);
  return new Promise((resolveDiff, rejectDiff) => {
    const child = spawn(runner.cmd, args, {
      cwd: ROOT,
      env: { ...process.env, CGO_ENABLED: "0" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => { stdout += chunk.toString("utf8"); });
    child.stderr.on("data", (chunk) => { stderr += chunk.toString("utf8"); });
    child.on("error", rejectDiff);
    child.on("close", (code) => {
      if (code !== 0) {
        rejectDiff(new Error(`bpatch ${subcommand} exited ${code}: ${(stderr || stdout).trim()}`));
        return;
      }
      const lines = stdout
        .split(/\r?\n/)
        .map((line) => line.trim())
        .filter(Boolean);
      let parsed = null;
      for (let i = lines.length - 1; i >= 0; i -= 1) {
        if (lines[i].startsWith("{") && lines[i].endsWith("}")) {
          try {
            parsed = JSON.parse(lines[i]);
            break;
          } catch {}
        }
      }
      if (!parsed || typeof parsed !== "object") {
        rejectDiff(new Error(`bpatch ${subcommand} did not emit valid JSON: ${stdout.trim()}`));
        return;
      }
      const format = String(parsed.format || "").trim();
      const fromSha = String(parsed.from_sha256 || "").trim().toLowerCase();
      const toSha = String(parsed.to_sha256 || "").trim().toLowerCase();
      const patchSha = String(parsed.patch_sha256 || parsed.sha256 || "").trim().toLowerCase();
      if (!VALID_FORMATS.has(format)) {
        rejectDiff(new Error(`Unsupported bpatch format emitted: ${format}`));
        return;
      }
      if (!SHA256_HEX_RE.test(fromSha) || !SHA256_HEX_RE.test(toSha)) {
        rejectDiff(new Error(`Invalid from/to sha256 emitted by bpatch`));
        return;
      }
      if (!existsSync(outPath)) {
        rejectDiff(new Error(`bpatch output file missing: ${outPath}`));
        return;
      }
      resolveDiff({ format, fromSha, toSha, patchSha, transferBytes: Number(parsed.transfer_bytes) });
    });
  });
}

async function buildReleasePatch(runner, input) {
  // XZ consistently delivers the best size/speed trade-off on native binaries.
  // Only fall back to Brotli when XZ fails; do not burn minutes re-compressing
  // oversized baselines with a second codec.
  try {
    return await runBpatchDiff(runner, input, "xz");
  } catch (err) {
    warn(`XZ patch failed (${input.subcommand}), retrying with Brotli: ${err?.message || err}`);
  }
  rmSync(input.outPath, { force: true });
  return runBpatchDiff(runner, input, "brotli");
}

function uploadSingleDeltaAsset(uploadUrl, filePath, name) {
  return new Promise((resolveUpload, rejectUpload) => {
    const child = spawn(
      "gh",
      [
        "api",
        "--method",
        "POST",
        "-H",
        "Content-Type: application/octet-stream",
        "--input",
        filePath,
        uploadUrl,
      ],
      { cwd: ROOT, stdio: ["ignore", "pipe", "pipe"] },
    );
    let stderr = "";
    child.stderr.on("data", (chunk) => { stderr += chunk.toString("utf8"); });
    child.on("error", rejectUpload);
    child.on("close", (code) => {
      if (code !== 0) rejectUpload(new Error(`Upload ${name} exited ${code}: ${stderr.trim()}`));
      else resolveUpload();
    });
  });
}

async function uploadDeltasToReleaseTag(tag, deltaEntries, outDir, { repo = REPO } = {}) {
  const release = await fetchReleaseByTag(repo, tag);
  if (!release || !release.id) {
    throw new Error(`Cannot upload deltas: release ${tag} not found`);
  }
  const existingAssets = Array.isArray(release.assets) ? release.assets : [];
  const toUpload = [];
  for (const entry of deltaEntries) {
    if (!isDeltaAsset(entry.name)) {
      throw new Error(`Refusing to upload non-delta file: ${entry.name}`);
    }
    const filePath = join(outDir, entry.name);
    if (!existsSync(filePath)) continue;
    const matched = existingAssets.find((a) => a?.name === entry.name);
    if (matched) {
      const digestMatch = SHA256_DIGEST_RE.exec(String(matched.digest || "").trim());
      if (
        matched.state === "uploaded"
        && Number(matched.size) === Number(entry.size)
        && digestMatch
        && digestMatch[1].toLowerCase() === entry.sha256.toLowerCase()
      ) {
        console.log(`Delta ${entry.name} already uploaded on ${tag}, skipping upload.`);
        continue;
      }
      if (matched.id) {
        gh(["api", "--method", "DELETE", `repos/${repo}/releases/assets/${matched.id}`]);
      }
    }
    toUpload.push({ entry, filePath });
  }
  await Promise.all(
    toUpload.map(async ({ entry, filePath }) => {
      const uploadUrl = `https://uploads.github.com/repos/${repo}/releases/${release.id}/assets?name=${encodeURIComponent(entry.name)}`;
      await uploadSingleDeltaAsset(uploadUrl, filePath, entry.name);
      console.log(`Uploaded ${entry.name} (${entry.size} bytes) to release ${tag}`);
    }),
  );
}

export async function generateDeltas({
  target,
  toVersion,
  targetPath,
  fullInstaller,
  outDir,
  fromTags = [],
  bpatchBin = "",
  repo = REPO,
  withChunks = false,
  maxNightly = 2,
  maxStable = 1,
  uploadToTag = "",
} = {}) {
  const assetName = DELTA_TARGET_ASSETS[target];
  if (!assetName) throw new Error(`Invalid --target: ${target}`);
  const normalizedToVersion = versionFromTag(toVersion);
  if (!normalizedToVersion) throw new Error(`Invalid --to-version: ${toVersion}`);
  const resolvedTargetPath = resolve(targetPath);
  const resolvedFullInstaller = resolve(fullInstaller);
  const resolvedOutDir = resolve(outDir);

  if (!existsSync(resolvedTargetPath)) {
    throw new Error(`--target-path not found: ${resolvedTargetPath}`);
  }
  if (!existsSync(resolvedFullInstaller)) {
    throw new Error(`--full-installer not found: ${resolvedFullInstaller}`);
  }
  const fullSize = statSync(resolvedFullInstaller).size;
  if (!(fullSize > 0)) {
    throw new Error(`--full-installer is empty: ${resolvedFullInstaller}`);
  }

  mkdirSync(resolvedOutDir, { recursive: true });
  const manifestPath = join(resolvedOutDir, `deltas-${target}.json`);

  const workDir = mkdtempSync(join(tmpdir(), `block-deltas-${target}-`));
  const produced = [];
  try {
    const baselines = await selectBaselineReleases({
      repo,
      target,
      toVersion: normalizedToVersion,
      fromTags,
      maxNightly,
      maxStable,
      withBridges: withChunks,
    });

    // This is built from the exact target on the packaging runner. Backfills
    // for older tags must not attach today's Windows installer fingerprint.
    if (withChunks && uploadToTag) throw new Error("Chunk patches must be packaged with their original installers");
    const chunks = { tag: "chunks", version: CHUNK_BASELINE, chunks: true };
    // Reuse a binary already being extracted for a long step. It is only
    // a packing hint. After an installer change, try a compatible newer
    // reference instead of losing compact transfers for the next 16 builds.
    const installerGuards = new Map();
    const installerGuard = (tag) => {
      if (!installerGuards.has(tag)) {
        installerGuards.set(tag, windowsInstallerChangedSince(tag, { headRef: uploadToTag || "HEAD", repo }));
      }
      return installerGuards.get(tag);
    };
    let reference;
    if (withChunks) {
      for (const item of [...baselines].reverse()) {
        if (!item.prerelease) continue;
        if (target === "windows-x64") {
          const guard = await installerGuard(item.tag);
          if (guard.changed || guard.source === "unavailable") continue;
        }
        reference = item;
        break;
      }
    }
    if (withChunks && !reference) baselines.unshift(chunks);
    if (baselines.length === 0) {
      console.log(`[${target}] No eligible baseline releases found for v${normalizedToVersion}.`);
      writeFileSync(
        manifestPath,
        `${JSON.stringify({ target, to_version: normalizedToVersion, deltas: [] }, null, 2)}\n`,
        "utf8",
      );
      return { manifestPath, deltas: [] };
    }

    const runner = prepareBpatchRunner(bpatchBin, workDir);
    const subcommand = target.startsWith("macos-") ? "diff-bundle" : "diff-file";

    console.log(
      `[${target}] Generating deltas for v${normalizedToVersion}: ${baselines.map((b) => b.tag).join(", ")}`,
    );

    const latestStable = baselines.find((b) => !b.chunks && !b.prerelease);
    const processBaseline = async (baseline, chunkHint = "-") => {
      const patchName = deltaAssetName({
        target,
        fromVersion: baseline.version,
        toVersion: normalizedToVersion,
      });
      const patchPath = join(resolvedOutDir, patchName);
      const baseWorkDir = mkdtempSync(join(workDir, `base-${baseline.version}-`));
      let mountPoint = "";

      try {
        if (!baseline.chunks && target === "windows-x64") {
          const guard = await installerGuard(baseline.tag);
          if (guard.source === "unavailable") {
            throw new Error(`Cannot confirm Windows installer compatibility with ${baseline.tag}`);
          }
          if (guard.changed) {
            console.log(
              `[${target}] Skipping ${baseline.tag} -> v${normalizedToVersion}: Windows installer/file-association changed (${guard.files.join(", ")})`,
            );
            return;
          }
        }

        let baseInputPath = chunkHint;
        if (!baseline.chunks) {
          const downloadedPath = join(baseWorkDir, assetName);
          baseInputPath = await downloadAsset(baseline.asset, downloadedPath, { repo });
          if (target.startsWith("macos-")) {
            mountPoint = join(baseWorkDir, "mnt");
            baseInputPath = mountDmg(downloadedPath, mountPoint);
          } else if (target === "windows-x64") {
            baseInputPath = extractWindowsExe(downloadedPath, join(baseWorkDir, "extract"));
          }
          if (baseline === reference) {
            try {
              await processBaseline(chunks, baseInputPath);
            } catch (err) {
              warn(`[${target}] Compact chunk packing failed, retrying without a reference: ${err.message}`);
            }
          }
        }

        rmSync(patchPath, { force: true });
        const input = { subcommand, basePath: baseInputPath, targetPath: resolvedTargetPath, outPath: patchPath };
        if (baseline.chunks && target === "windows-x64") input.installerSHA = windowsInstallerFingerprint(ROOT);
        const diffResult = baseline.chunks
          ? await runBpatchDiff(runner, input, "chunks")
          : await buildReleasePatch(runner, input);

        const patchSize = statSync(patchPath).size;
        if (patchSize <= 0 || patchSize > 64 * 1024 * 1024 || Boolean(baseline.chunks) !== (diffResult.format === CHUNK_FORMAT)) {
          throw new Error(`Invalid format or mirror size for ${patchName} (${patchSize} bytes)`);
        }
        if (baseline.chunks && chunkHint !== "-") {
          const transfer = diffResult.transferBytes;
          if (!Number.isSafeInteger(transfer) || transfer <= 0 || transfer > patchSize) {
            throw new Error(`Missing or invalid range verification for ${patchName}`);
          }
          const cost = `[${target}] Indexed transfer from ${reference.tag}: ${transfer} bytes, installer: ${fullSize} bytes`;
          if (transfer >= fullSize || transfer === patchSize) warn(`${cost}. Older clients would fall back to a full installer.`);
          else console.log(cost);
        }
        // The indexed archive is read via ranges. Its physical size is not
        // the transfer size. Exact-base patches must save bytes on their own.
        if (!baseline.chunks && patchSize >= fullSize) {
          warn(`[${target}] Dropping ${patchName}: no smaller than the installer`);
          rmSync(patchPath, { force: true });
          return;
        }

        const patchSha = SHA256_HEX_RE.test(diffResult.patchSha)
          ? diffResult.patchSha
          : (await sha256File(patchPath)).toLowerCase();

        const entry = {
          asset: assetName,
          from_version: baseline.version,
          from_sha256: diffResult.fromSha,
          to_sha256: diffResult.toSha,
          format: diffResult.format,
          name: patchName,
          size: patchSize,
          sha256: patchSha,
        };
        const parsedName = parseDeltaAssetName(patchName);
        if (!parsedName || parsedName.asset !== entry.asset) {
          throw new Error(`Delta name mismatch: ${patchName}`);
        }
        produced.push(entry);
        const pct = ((patchSize / fullSize) * 100).toFixed(1);
        console.log(
          `[${target}] Built ${patchName}: ${patchSize} bytes (${pct}% of ${fullSize}, ${entry.format})`,
        );
      } catch (err) {
        rmSync(patchPath, { force: true });
        if (baseline.chunks || (withChunks && baseline === latestStable)) throw err;
        warn(`[${target}] Failed baseline ${baseline.tag} -> v${normalizedToVersion}: ${err?.message || err}`);
      } finally {
        if (mountPoint) {
          detachDmg(mountPoint);
        }
        rmSync(baseWorkDir, { recursive: true, force: true });
      }
    };

    const concurrency = Math.min(2, baselines.length);
    let cursor = 0;
    const workers = await Promise.allSettled(
      Array.from({ length: concurrency }, async () => {
        while (cursor < baselines.length) {
          const idx = cursor++;
          await processBaseline(baselines[idx]);
        }
      }),
    );
    // Let both workers unmount their DMGs before removing the shared directory.
    for (const result of workers) {
      if (result.status === "rejected") throw result.reason;
    }
    // A missing or incompatible reference must never suppress the universal
    // archive. The independent retry still goes through the strict self-check.
    if (withChunks && !produced.some((p) => p.from_version === CHUNK_BASELINE)) {
      await processBaseline(chunks);
    }

    produced.sort((a, b) => compareVersions(b.from_version, a.from_version));
    writeFileSync(
      manifestPath,
      `${JSON.stringify({ target, to_version: normalizedToVersion, deltas: produced }, null, 2)}\n`,
      "utf8",
    );

    if (uploadToTag && produced.length > 0) {
      await uploadDeltasToReleaseTag(uploadToTag, produced, resolvedOutDir, { repo });
    }

    return { manifestPath, deltas: produced };
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
}

function parseCliArgs(argv) {
  const opts = {
    target: "",
    toVersion: "",
    targetPath: "",
    fullInstaller: "",
    outDir: "",
    fromTags: [],
    bpatchBin: "",
    repo: REPO,
    uploadToTag: "",
    strict: false,
  };
  const take = (idx, flag) => {
    const val = argv[idx + 1];
    if (!val) throw new Error(`Missing value for ${flag}`);
    return val;
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--target") opts.target = take(i++, arg).trim();
    else if (arg.startsWith("--target=")) opts.target = arg.slice("--target=".length).trim();
    else if (arg === "--to-version") opts.toVersion = take(i++, arg).trim();
    else if (arg.startsWith("--to-version=")) opts.toVersion = arg.slice("--to-version=".length).trim();
    else if (arg === "--target-path") opts.targetPath = take(i++, arg).trim();
    else if (arg.startsWith("--target-path=")) opts.targetPath = arg.slice("--target-path=".length).trim();
    else if (arg === "--full-installer") opts.fullInstaller = take(i++, arg).trim();
    else if (arg.startsWith("--full-installer=")) opts.fullInstaller = arg.slice("--full-installer=".length).trim();
    else if (arg === "--out-dir") opts.outDir = take(i++, arg).trim();
    else if (arg.startsWith("--out-dir=")) opts.outDir = arg.slice("--out-dir=".length).trim();
    else if (arg === "--from-tags") {
      opts.fromTags.push(...take(i++, arg).split(",").map((s) => s.trim()).filter(Boolean));
    } else if (arg.startsWith("--from-tags=")) {
      opts.fromTags.push(...arg.slice("--from-tags=".length).split(",").map((s) => s.trim()).filter(Boolean));
    } else if (arg === "--bpatch-bin") opts.bpatchBin = take(i++, arg).trim();
    else if (arg.startsWith("--bpatch-bin=")) opts.bpatchBin = arg.slice("--bpatch-bin=".length).trim();
    else if (arg === "--repo") opts.repo = take(i++, arg).trim();
    else if (arg.startsWith("--repo=")) opts.repo = arg.slice("--repo=".length).trim();
    else if (arg === "--upload-to-tag") opts.uploadToTag = take(i++, arg).trim();
    else if (arg.startsWith("--upload-to-tag=")) opts.uploadToTag = arg.slice("--upload-to-tag=".length).trim();
    else if (arg === "--with-chunks") opts.withChunks = true;
    else if (arg === "--strict") opts.strict = true;
    else throw new Error(`Unknown argument: ${arg}`);
  }
  return opts;
}

const isMain =
  import.meta.main ??
  (Boolean(process.argv[1]) && resolve(process.argv[1]) === fileURLToPath(import.meta.url));

if (isMain) {
  let opts = null;
  try {
    opts = parseCliArgs(process.argv.slice(2));
    await generateDeltas(opts);
  } catch (err) {
    warn(`Delta generation failed: ${err?.message || err}`);
    if (opts?.outDir && opts?.target) {
      try {
        const outDir = resolve(opts.outDir);
        mkdirSync(outDir, { recursive: true });
        const fallbackManifest = join(outDir, `deltas-${opts.target}.json`);
        if (!existsSync(fallbackManifest)) {
          writeFileSync(
            fallbackManifest,
            `${JSON.stringify({ target: opts.target, to_version: versionFromTag(opts.toVersion) || "", deltas: [] }, null, 2)}\n`,
            "utf8",
          );
        }
      } catch {}
    }
    if (opts?.strict) {
      process.exitCode = 1;
    }
  }
}
