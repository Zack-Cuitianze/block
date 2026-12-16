#!/usr/bin/env bun
/**
 * Parallel-safe atomic release script for Block main repo.
 *
 * Usage:
 *   bun run ship -- -m "<commit msg>" --files <f1> <f2> ... [--note <new|improvement|fix|other> <中文说明> <English>] [--dry-run] [--no-build] [--ci-build]
 *
 * Runs on "main" or on a short-lived worktree branch "wt/<task>": either way the
 * commit is rebased onto origin/main and pushed as HEAD:main.
 */
import { reviewNoteImpact } from "./note-impact.mjs";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, readdirSync, rmSync } from "node:fs";
import { resolve, relative, extname } from "node:path";
import { resolveFeedbackBuildConfig } from "./app-bundle.mjs";
import { buildFingerprint, buildOptions, rememberInstall, reuseInstall } from "./build-cache.mjs";
import { acquireFileLock } from "./install-app.mjs";
import { formatCommitNote, isExcludedCommit, listCommits } from "./release/release-notes.mjs";
import { committedVersion } from "./local-version.mjs";
import { magpieChat } from "./magpie.mjs";
import { assertValidWindowsPEVersion, bumpPatch, compareVersions, listGitTagVersions, readPackageVersion } from "./release/select-release.mjs";

const ROOT = resolve(import.meta.dir, "..");
const DESIGN_EXTS = new Set([".pen", ".fig", ".sketch", ".xd", ".psd"]);

function fail(msg, code = 1) {
  console.error(`[ship] ERROR: ${msg}`);
  process.exit(code);
}

// Autostash pops that conflict exit 0 and leave other sessions' unshipped
// work in a broken, unbuildable state, so every pull is checked for them.
const autostashConflicts = new Set();
function checkAutostashConflicts() {
  const unmerged = run("git", ["diff", "--name-only", "--diff-filter=U"], { capture: true, allowFail: true }).stdout.trim();
  const markers = run("git", ["grep", "-l", "-E", "^(<<<<<<< |>>>>>>> )", "--", "*.go", "*.mjs", "*.ts"], { capture: true, allowFail: true }).stdout.trim();
  for (const f of `${unmerged}\n${markers}`.split("\n").filter(Boolean)) autostashConflicts.add(f);
}

function run(cmd, args, opts = {}) {
  const res = spawnSync(cmd, args, {
    cwd: ROOT,
    encoding: "utf8",
    stdio: opts.capture ? ["ignore", "pipe", "pipe"] : "inherit",
    ...opts,
  });
  if (res.error) fail(`${cmd} failed: ${res.error.message}`);
  if (!opts.allowFail && res.status !== 0) {
    if (opts.capture && res.stderr) console.error(res.stderr.trim());
    fail(`Command exited with ${res.status}: ${cmd} ${args.join(" ")}`, res.status || 1);
  }
  return res;
}

function parseArgs(argv) {
  let message = "";
  let note = "";
  const files = [];
  let dryRun = false;
  let noBuild = false;
  let ciBuild = false;

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "-m" || arg === "--message") {
      message = argv[++i] ?? "";
    } else if (arg.startsWith("--message=")) {
      message = arg.slice("--message=".length);
    } else if (arg === "--note") {
      if (note) fail("每次提交只接受一组 --note。");
      const releaseType = argv[++i];
      const releaseNote = argv[++i]?.trim();
      const releaseNoteEn = argv[++i]?.trim();
      formatCommitNote({ releaseType, releaseNote, releaseNoteEn });
      note = `Release-Type: ${releaseType}\nRelease-Note: ${releaseNote}\nRelease-Note-En: ${releaseNoteEn}\n`;
    } else if (arg === "--files" || arg === "-f") {
      while (i + 1 < argv.length && !argv[i + 1].startsWith("-")) {
        files.push(argv[++i]);
      }
    } else if (arg.startsWith("--files=")) {
      const val = arg.slice("--files=".length);
      if (val) files.push(...val.split(",").map((s) => s.trim()).filter(Boolean));
    } else if (arg === "--dry-run") {
      dryRun = true;
    } else if (arg === "--no-build") {
      noBuild = true;
    } else if (arg === "--ci-build") {
      ciBuild = true;
    } else if (arg === "-h" || arg === "--help") {
      console.log(
        "Usage: bun run ship -- -m \"<commit msg>\" --files <f1> <f2> ... [--note <new|improvement|fix|other> <中文说明> <English>] [--dry-run] [--no-build] [--ci-build]"
      );
      process.exit(0);
    } else {
      fail(`Unknown argument: ${arg}`);
    }
  }

  if (note && /^Release-(?:Type|Note(?:-En)?):/im.test(message)) fail("请勿重复填写更新说明。");
  return { message: message.trim(), note, files, dryRun, noBuild, ciBuild };
}

function isDesignFile(relPath) {
  const norm = relPath.replaceAll("\\", "/").toLowerCase();
  if (norm === "designs" || norm.startsWith("designs/") || norm.includes("/designs/")) {
    return true;
  }
  if (norm.endsWith(".dc.html")) return true;
  return DESIGN_EXTS.has(extname(norm));
}

function validateFiles(rawFiles) {
  if (rawFiles.length === 0) {
    fail("Explicit --files <f1> <f2> ... is required to protect parallel sessions' uncommitted changes.");
  }

  const normalized = [];
  for (const raw of rawFiles) {
    if (raw === "." || raw === "./" || raw === "-A" || raw === "--all" || raw === "*") {
      fail(`Wildcard or whole-repo path rejected: "${raw}". Pass explicit file paths.`);
    }
    const abs = resolve(ROOT, raw);
    const rel = relative(ROOT, abs).replaceAll("\\", "/");
    if (!rel || rel === "." || rel.startsWith("..")) {
      fail(`Path must be inside repo root: "${raw}"`);
    }
    if (isDesignFile(rel)) {
      fail(`Design file blocked from commit/push: "${rel}"`);
    }
    const ign = run("git", ["check-ignore", "-q", "--", rel], { capture: true, allowFail: true });
    if (ign.status === 0) {
      const detail = run("git", ["check-ignore", "-v", "--", rel], { capture: true, allowFail: true });
      fail(`Path is ignored by .gitignore (${detail.stdout.trim()}): "${rel}"`);
    }
    const tracked = run("git", ["ls-files", "--error-unmatch", "--", rel], {
      capture: true,
      allowFail: true,
    });
    if (!existsSync(abs) && tracked.status !== 0) {
      fail(`File does not exist and is not tracked in git: "${rel}"`);
    }
    normalized.push(rel);
  }
  return [...new Set(normalized)];
}

function sleep(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

function getStagedFiles() {
  const res = run("git", ["diff", "--cached", "--name-only", "-z"], { capture: true });
  return (res.stdout || "")
    .split("\0")
    .filter(Boolean)
    .map((p) => p.replaceAll("\\", "/"));
}

function getExternalInterference(targetFiles) {
  const targetSet = new Set(targetFiles);
  const res = run("git", ["status", "--porcelain", "-z"], { capture: true });
  const raw = res.stdout || "";
  if (!raw) return [];
  const tokens = raw.split("\0");
  const interfering = [];
  for (let i = 0; i < tokens.length; i++) {
    const entry = tokens[i];
    if (!entry) continue;
    const status = entry.slice(0, 2);
    const path = entry.slice(3).replaceAll("\\", "/");
    let origPath = "";
    if (status[0] === "R" || status[0] === "C" || status[1] === "R" || status[1] === "C") {
      origPath = (tokens[++i] || "").replaceAll("\\", "/");
    }
    if (status === "??") {
      if (!targetSet.has(path)) {
        interfering.push(path);
      }
      continue;
    }
    if (!targetSet.has(path) || (origPath && !targetSet.has(origPath))) {
      interfering.push(path);
    }
  }
  return interfering;
}

async function runCheckAndBuildInArchive(noBuild, buildScript, build) {
  const tmpDir = `/tmp/block-ship-${process.pid}`;
  mkdirSync(tmpDir, { recursive: true });
  try {
    const arch = spawnSync("sh", ["-c", `git archive HEAD | tar -x -C "${tmpDir}"`], {
      cwd: ROOT,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    });
    if (arch.error) fail(`git archive failed: ${arch.error.message}`);
    if (arch.status !== 0) {
      if (arch.stderr) console.error(arch.stderr.trim());
      fail(`git archive HEAD | tar -x exited with ${arch.status}`, arch.status || 1);
    }

    console.log(`[ship] Running bun run check in clean archive (${tmpDir})...`);
    run("bun", ["run", "check"], { cwd: tmpDir });

    if (!noBuild) {
      const feedbackCfg = resolveFeedbackBuildConfig(ROOT);
      const buildEnv = { ...process.env };
      if (feedbackCfg.endpoint && !buildEnv.BLOCK_FEEDBACK_URL) {
        buildEnv.BLOCK_FEEDBACK_URL = feedbackCfg.endpoint;
      }
      if (feedbackCfg.clientToken && !buildEnv.BLOCK_FEEDBACK_CLIENT_TOKEN) {
        buildEnv.BLOCK_FEEDBACK_CLIENT_TOKEN = feedbackCfg.clientToken;
      }
      console.log(`[ship] Running bun run ${buildScript} in clean archive (${tmpDir})...`);
      return await build(() => run("bun", ["run", buildScript], { cwd: tmpDir, env: buildEnv }), tmpDir);
    } else {
      console.log("[ship] Skipped build (--no-build).");
    }
  } finally {
    rmSync(tmpDir, { recursive: true, force: true });
  }
}

function listReleaseRuns(args) {
  const runs = run("gh", [
    "run", "list", "--workflow", "release.yml", "--branch", "main", ...args,
    "--json", "headSha,displayTitle,status,conclusion,url",
  ], { capture: true });
  const parsed = JSON.parse(runs.stdout || "[]");
  if (!Array.isArray(parsed)) throw new Error("GitHub did not return a workflow run list.");
  return parsed;
}

export async function waitForReleaseRun(headSha, pause = sleep) {
  const dispatchTitle = `Release ${headSha} (publish)`;
  const findPush = () => listReleaseRuns(["--commit", headSha, "--event", "push", "--limit", "5"])
    .find((r) => r.headSha === headSha);
  const findDispatch = () => listReleaseRuns(["--event", "workflow_dispatch", "--limit", "30"])
    .find((r) => r.displayTitle === dispatchTitle);

  // Most pushes fire Release themselves. Give Actions time to register the
  // exact run (including pending), not a run for a different main commit.
  for (let attempt = 0; attempt < 8; attempt++) {
    const match = findPush();
    if (match) return match;
    if (attempt !== 7) await pause(4000);
  }
  const existing = findDispatch() || findPush();
  if (existing) return existing;

  console.log(`[ship] No push event registered; requesting Release for ${headSha}...`);
  const dispatch = run("gh", [
    "workflow", "run", "release.yml", "--ref", "main", "--raw-field", `source_sha=${headSha}`,
  ], { capture: true, allowFail: true });
  if (dispatch.stderr) console.error(dispatch.stderr.trim());
  if (dispatch.stdout) console.log(dispatch.stdout.trim());
  for (let attempt = 0; attempt < 7; attempt++) {
    const match = findPush() || findDispatch();
    if (match) return match;
    if (attempt !== 6) await pause(4000);
  }
  return null;
}

function gitText(...args) {
  return run("git", args, { capture: true }).stdout.trim();
}

function versionFloor(ref) {
  const manifest = JSON.parse(gitText("show", `${ref}:package.json`)).version;
  // An older ship script may already have queued an unnumbered release.
  const subject = gitText("log", "-1", "--format=%s", ref);
  const numbered = gitText("log", "-1", "--format=%(trailers:key=Block-Version,valueonly)", ref);
  const pending = !numbered && !subject.startsWith("chore(release):") ? bumpPatch(manifest) : manifest;
  return [pending, committedVersion(ROOT, ref), ...listGitTagVersions(ROOT)]
    .filter(Boolean).sort(compareVersions).at(-1);
}

// mkdir is atomic across worktrees. Keep failed builds reserved too.
function reserveVersion(floor, dir) {
  const previous = readdirSync(dir).filter(v => /^\d+\.\d+\.\d+$/.test(v));
  let version = [floor, readPackageVersion(ROOT), ...previous].sort(compareVersions).at(-1);
  for (;;) {
    version = assertValidWindowsPEVersion(bumpPatch(version));
    try {
      mkdirSync(resolve(dir, version));
      return version;
    } catch (error) {
      if (error.code !== "EEXIST") throw error;
    }
  }
}

async function commitAndRebase(files, message, version, note) {
  const fileSet = new Set(files);
  const stagedBefore = getStagedFiles().filter((f) => !fileSet.has(f));

  for (const f of files) {
    const tracked = run("git", ["ls-files", "--error-unmatch", "--", f], { capture: true, allowFail: true });
    if (tracked.status !== 0) {
      run("git", ["add", "-N", "--", f]);
    }
  }
  const body = `${message}\n\n${note}Block-Version: ${version}`;
  if (files.length) {
    await reviewNoteImpact(files);
    run("git", ["commit", "--only", "-m", body, "--", ...files]);
  } else {
    // A standalone build records its number without taking anyone's staged files.
    const parent = gitText("rev-parse", "HEAD");
    const sha = gitText("commit-tree", `${parent}^{tree}`, "-p", parent, "-m", body);
    run("git", ["update-ref", "HEAD", sha, parent]);
  }

  console.log("[ship] Rebasing onto origin/main...");
  const pullRes = run("git", ["pull", "--rebase", "--autostash", "origin", "main"], { allowFail: true });
  if (pullRes.status !== 0) {
    run("git", ["rebase", "--abort"], { capture: true, allowFail: true });
    if (stagedBefore.length > 0) {
      run("git", ["add", "--", ...stagedBefore], { capture: true, allowFail: true });
    }
    fail(`git pull --rebase --autostash origin main failed (exit ${pullRes.status}); rebase aborted and workspace restored.`);
  }
  checkAutostashConflicts();

  if (stagedBefore.length > 0) {
    const toRestore = stagedBefore.filter((f) => {
      if (existsSync(resolve(ROOT, f))) return true;
      const tr = run("git", ["ls-files", "--error-unmatch", "--", f], { capture: true, allowFail: true });
      return tr.status === 0;
    });
    if (toRestore.length > 0) {
      run("git", ["add", "--", ...toRestore]);
    }
  }
}

const BUILD_PREFIX = "chore(build): ";

// Name a standalone build after what it actually installs: the commits on
// origin/main since the version currently installed (or the previous build).
export async function standaloneBuildMessage(cacheFile) {
  let installed = "";
  try {
    installed = JSON.parse(readFileSync(cacheFile, "utf8")).version || "";
  } catch {}
  const entries = gitText("log", "-n", "300", "--format=%x1e%H%x00%s%x00%(trailers:key=Block-Version,valueonly,separator=)", "origin/main")
    .split("\x1e").filter(Boolean).map((e) => e.split("\0").map((s) => s.trim()));
  let end = entries.findIndex(([, , v]) => installed && v === installed);
  if (end < 0) end = entries.findIndex(([, s]) => s.startsWith("chore(build):"));
  if (end < 0) end = Math.min(entries.length, 10);
  const subjects = entries.slice(0, end).map(([, s]) => s)
    .filter((s) => !/^chore\((?:build|release)\):/.test(s)).slice(0, 40);
  if (!subjects.length) return `${BUILD_PREFIX}rebuild local install`;
  const fallback = `${BUILD_PREFIX}install ${subjects.length} new commit${subjects.length > 1 ? "s" : ""}`;
  try {
    const reply = await magpieChat(
      "Write one git commit subject for a local build of the Block desktop note app that installs the commits below. " +
      "Output only the subject, in English, formatted exactly as `chore(build): <summary>`. " +
      "Summarize the main user-facing areas in at most 72 characters, lowercase start, no trailing period, no quotes.\n\n" +
      subjects.map((s) => `- ${s}`).join("\n"),
    );
    let line = reply.split("\n").find((l) => l.trim())?.trim().replace(/^[`"']+|[`"'.]+$/g, "") || "";
    if (line && !line.startsWith(BUILD_PREFIX)) line = BUILD_PREFIX + line.replace(/^[a-z]+(?:\([^)]*\))?:\s*/i, "");
    if (/^[\x20-\x7E]+$/.test(line) && line.length > BUILD_PREFIX.length + 3 && line.length <= 100) {
      console.log(`[ship] Build title: ${line}`);
      return line;
    }
    console.warn("[ship] Magpie returned an unusable build title; using a generic one.");
  } catch (error) {
    console.warn(`[ship] Magpie unavailable for the build title (${error.message}); using a generic one.`);
  }
  return fallback;
}

export async function ship(standaloneBuild, options = buildOptions()) {
  const dir = resolve(ROOT, gitText("rev-parse", "--git-common-dir"), "block-versions");
  // Recheck after the preceding worktree finishes. Lock before reserving a
  // number, not just during the compiler invocation.
  const release = acquireFileLock(resolve(dir, "ship.lock"), 300_000);
  try {
    return await shipLocked(standaloneBuild, options, dir);
  } finally {
    release();
  }
}

async function shipLocked(standaloneBuild, options, dir) {
  let { message, note = "", files: rawFiles, dryRun, noBuild, ciBuild } = standaloneBuild
    ? { message: BUILD_PREFIX.trim() }
    : parseArgs(process.argv.slice(2));
  if (!message) fail("Commit message is required (-m \"<commit msg>\").");

  const files = standaloneBuild ? [] : validateFiles(rawFiles);
  const branch = run("git", ["rev-parse", "--abbrev-ref", "HEAD"], { capture: true }).stdout.trim();
  if (branch !== "main" && !branch.startsWith("wt/")) {
    fail(`Current branch is "${branch}". Ship from "main" or a worktree branch "wt/<task>".`);
  }

  const cacheFile = resolve(dir, "installed.json");
  if (standaloneBuild) {
    // Another local worktree may have just shipped to main. Use the already
    // fetched ref so a repeat does not need the network.
    const [head, upstream] = gitText("rev-parse", "HEAD", "origin/main").split("\n");
    if (head !== upstream && run("git", ["merge-base", "--is-ancestor", head, upstream], { allowFail: true }).status === 0) {
      run("git", ["merge", "--ff-only", upstream]);
    }
    if (head === upstream || gitText("rev-parse", "HEAD") === upstream) {
      const hit = reuseInstall(cacheFile, options);
      if (hit) return hit;
    }
  } else if (!dryRun && !gitText("status", "--porcelain", "-z", "--", ...files)) {
    if (gitText("rev-list", "--count", "origin/main..HEAD") !== "0") {
      fail("No changed files, but HEAD has unpushed commits.");
    }
    console.log("[ship] 指定文件没有改动，跳过编号、构建和推送。");
    return;
  }

  const buildScript = ciBuild ? "build:ci" : "build";
  const interference = standaloneBuild ? [] : getExternalInterference(files);
  const useArchive = interference.length > 0;

  if (dryRun) {
    const pkg = JSON.parse(readFileSync(resolve(ROOT, "package.json"), "utf8"));
    console.log(`[dry-run] Branch: ${branch} (v${pkg.version})`);
    console.log(`[dry-run] Commit message: ${message}`);
    console.log(`[dry-run] Isolated files (${files.length}): ${files.join(", ")}`);
    if (useArchive) {
      console.log(`[dry-run] Detected ${interference.length} external workspace change(s); will verify in /tmp/block-ship-${process.pid} via git archive HEAD`);
      console.log(`[dry-run] Step 1: git commit --only -m ${JSON.stringify(message)} -- ${files.join(" ")}`);
      console.log(`[dry-run] Step 2: git pull --rebase --autostash origin main (preserving other staged files)`);
      console.log(`[dry-run] Step 3: git archive HEAD -> /tmp/block-ship-${process.pid} && bun run check${noBuild ? "" : ` && bun run ${buildScript}`}`);
    } else {
      console.log(`[dry-run] Step 1: git commit --only -m ${JSON.stringify(message)} -- ${files.join(" ")}`);
      console.log(`[dry-run] Step 2: git pull --rebase --autostash origin main (preserving other staged files)`);
      console.log(`[dry-run] Step 3: bun run check`);
      if (!noBuild) console.log(`[dry-run] Step 4: bun run ${buildScript}`);
    }
    console.log(`[dry-run] Step 5: git push only the verified SHA to origin/main`);
    console.log(`[dry-run] Step 6: Confirm the exact push Release; dispatch that SHA only if the push event is missing`);
    return;
  }

  run("git", ["fetch", "--quiet", "--tags", "origin", "main"]);
  if (standaloneBuild && gitText("diff", "--name-only", "origin/main...HEAD")) {
    fail("Unpushed commits must go through ship checks before a standalone build can push.");
  }
  if (standaloneBuild) message = await standaloneBuildMessage(cacheFile);
  let version = reserveVersion(versionFloor("origin/main"), dir);
  await commitAndRebase(files, message, version, note);

  let headSha, result, saveInstall;
  const build = async (compile, sourceDir) => {
    if (ciBuild || !options.install) return compile();
    const before = buildFingerprint(options, sourceDir);
    const output = await compile();
    // A user may keep editing during compilation. Only memoize a stable snapshot.
    saveInstall = null;
    if (before && before === buildFingerprint(options, sourceDir)) {
      try {
        saveInstall = rememberInstall(cacheFile, before, version);
      } catch (error) {
        console.warn(`[ship] 无法确认已安装的应用。 ${error.message}`);
      }
    }
    return output;
  };
  for (let attempt = 1; ; attempt++) {
    if (gitText("log", "-1", "--format=%(trailers:key=Block-Version,valueonly)") !== version) {
      fail("HEAD changed during ship. Refusing to amend or push a different commit.");
    }
    const floor = versionFloor("HEAD^");
    const renumber = compareVersions(version, floor) <= 0;
    if (renumber) {
      version = reserveVersion(floor, dir);
      run("git", ["commit", "--amend", "--only", "--allow-empty", "-m", `${message}\n\n${note}Block-Version: ${version}`]);
    }
    headSha = gitText("rev-parse", "HEAD");
    if (!standaloneBuild) await reviewNoteImpact(files, true);
    process.env.BLOCK_SHIP_VERSION = version;
    console.log(`[ship] v${version} (${headSha.slice(0, 7)})`);
    if (standaloneBuild) {
      result = await build(standaloneBuild);
    } else if (useArchive) {
      await runCheckAndBuildInArchive(noBuild, buildScript, build);
    } else {
      run("bun", ["run", "check"]);
      if (!noBuild) await build(() => run("bun", ["run", buildScript], { env: { ...process.env, BLOCK_SHIP_VERSION: version } }));
    }
    if (gitText("rev-parse", "HEAD") !== headSha) fail("HEAD changed while building.");
    console.log(`[ship] Pushing ${branch} (${headSha.slice(0, 7)}) to origin/main (attempt ${attempt})...`);
    const push = run("git", ["push", "origin", `${headSha}:refs/heads/main`], { allowFail: true });
    if (push.status === 0) break;
    if (attempt >= 4) fail("Pushing to origin/main kept failing after rebasing.");
    const pull = run("git", ["pull", "--rebase", "--autostash", "origin", "main"], { allowFail: true });
    if (pull.status !== 0) {
      run("git", ["rebase", "--abort"], { capture: true, allowFail: true });
      fail("Rebase onto the newer origin/main conflicted; rebase aborted, commit kept locally.");
    }
    checkAutostashConflicts();
  }

  if (saveInstall && !autostashConflicts.size) {
    try {
      saveInstall();
    } catch (error) {
      console.warn(`[ship] 无法记录本次安装，下一次将重新构建。 ${error.message}`);
    }
  }
  console.log(`[ship] Pushed ${headSha}. Checking GitHub Release queue...`);
  const [shippedCommit] = listCommits(ROOT, `${headSha}^..${headSha}`);
  const skipFallback = shippedCommit && isExcludedCommit(shippedCommit);
  if (skipFallback) {
    // main push still runs preflight; no manual dispatch for internal-only changes.
    console.log("[ship] Release: automatic preflight (no manual dispatch for internal-only changes)");
  } else {
    const releaseRun = await waitForReleaseRun(headSha);
    if (!releaseRun) {
      fail(`Pushed ${headSha}, but GitHub did not confirm a Release run for this SHA. Check Actions before redispatching.`);
    }
    // cancelled: a newer push already took over and carries this commit and its notes.
    const superseded = releaseRun.conclusion === "cancelled";
    if (releaseRun.status === "completed" && releaseRun.conclusion !== "success" && !superseded) {
      fail(`Pushed ${headSha}; Release concluded ${releaseRun.conclusion}: ${releaseRun.url}`);
    }
    const status = superseded ? "superseded by a newer release"
      : releaseRun.status === "completed" ? "workflow completed" : releaseRun.status;
    console.log(`[ship] Release: ${releaseRun.url} (${status}; v${version})`);
  }
  if (autostashConflicts.size > 0) {
    console.error(`[ship] ERROR: shipped, but putting back other uncommitted work hit merge conflicts in: ${[...autostashConflicts].join(", ")}. That work cannot build or ship until the conflict markers are resolved (originals stay in git stash). Tell the user.`);
    process.exitCode = 1;
  }
  return result;
}

if (import.meta.main) ship().catch((err) => fail(err?.message || String(err)));
