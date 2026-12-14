import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { isExcludedCommit, listCommits } from "./release-notes.mjs";
import { isAncestor } from "./release-range.mjs";
import { gh, REPO, ROOT } from "./select-release.mjs";

// 只发最新版：已有更新的发布在跑或排队时，撤掉还没编译完的旧发布；编译完的照常发出。
// 被撤版本的提交不会漏：更新说明的区间从上一个已发布版本算起，由接手的新版本一并写入。

// 与 release.yml 里四个打包任务的显示名对应，改名时两边一起改。
const PACKAGE_JOBS = ["Package macos-arm64", "Package macos-x64", "Package linux", "Package Windows"];
const PUBLISH_JOBS = ["Publish GitHub Release", "Recover post-publish"];
// 手动派发可能是稳定版或仅验证，不参与撤换。
const AUTO_EVENTS = new Set(["push", "schedule"]);
const DRY_RUN = process.argv.includes("--dry-run");

function log(line) {
  console.log(line);
  if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${line}\n\n`);
}

function liveRuns() {
  const { workflow_runs: runs } = JSON.parse(
    gh(["api", `repos/${REPO}/actions/workflows/release.yml/runs?branch=main&per_page=100`]),
  );
  return runs.filter((run) => run.status !== "completed" && AUTO_EVENTS.has(run.event));
}

function workflowsDiffer(older, newer) {
  try {
    execFileSync("git", ["diff", "--quiet", older, newer, "--", ".github/workflows"], { cwd: ROOT, stdio: "ignore" });
    return false;
  } catch {
    return true;
  }
}

// 后面只多了内部改动时不打断旧发布；工作流文件变了则旧提交本来就发不出去，交给新的。
function replaces(newer, older) {
  if (newer.head_sha === older.head_sha || !isAncestor(older.head_sha, newer.head_sha)) return false;
  return workflowsDiffer(older.head_sha, newer.head_sha)
    || listCommits(ROOT, `${older.head_sha}..${newer.head_sha}`).some((commit) => !isExcludedCommit(commit));
}

function isCompiled(run) {
  if (run.status === "pending") return false; // 还在发布队列里，没有开始
  const { jobs } = JSON.parse(gh(["api", `repos/${REPO}/actions/runs/${run.id}/jobs?per_page=100`]));
  const publishing = jobs.some((job) => PUBLISH_JOBS.some((name) => job.name.startsWith(name)) && job.conclusion !== "skipped");
  return publishing || PACKAGE_JOBS.every((name) => jobs.some((job) => job.name.startsWith(name) && job.conclusion === "success"));
}

const runs = liveRuns();
const outdated = runs
  .map((run) => ({ run, by: runs.find((other) => replaces(other, run)) }))
  .filter(({ by }) => by)
  // 先撤排队的，再撤正在跑的，否则队列一空出来就会把下一个旧版本放进来。
  .sort((a, b) => Number(b.run.status === "pending") - Number(a.run.status === "pending"));

if (outdated.length === 0) log("没有需要撤掉的旧发布。");
let failed = 0;
for (const { run, by } of outdated) {
  const label = `${run.head_sha.slice(0, 8)}（${run.html_url}）`;
  try {
    if (isCompiled(run)) {
      log(`保留 ${label}：已经编译完，照常发布。`);
      continue;
    }
    if (!DRY_RUN) gh(["api", "--method", "POST", `repos/${REPO}/actions/runs/${run.id}/cancel`]);
    log(`${DRY_RUN ? "[dry-run] " : ""}撤掉 ${label}：还没编译完，由更新的 ${by.head_sha.slice(0, 8)} 接手。`);
  } catch (err) {
    const detail = String(err?.stderr || err?.message || err).trim();
    // 409：检查和撤销之间它已经自己结束了。
    if (/\b409\b/.test(detail)) continue;
    failed += 1;
    console.error(`撤销 ${label} 失败：${detail}`);
  }
}
if (failed) process.exitCode = 1;
