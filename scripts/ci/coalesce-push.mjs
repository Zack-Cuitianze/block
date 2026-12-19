import { execFileSync } from "node:child_process";
import { appendFileSync } from "node:fs";
import { setTimeout as delay } from "node:timers/promises";

const SHA = /^[0-9a-f]{40}$/;
const LIVE = new Set(["requested", "queued", "pending", "waiting", "in_progress"]);
const RECENT_MS = 30 * 60 * 1000;

const [kind] = process.argv.slice(2);
const { GH_REPO: repo, GITHUB_EVENT_NAME: event, GITHUB_RUN_ID: ownRun, GITHUB_SHA: sha } = process.env;
if (!["ci", "release"].includes(kind) || !repo || !SHA.test(sha || "")) throw new Error("Invalid push preflight context");
if (event !== "push") process.exit(0);

function api(path) {
  return JSON.parse(execFileSync("gh", ["api", `repos/${repo}/${path}`], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
    timeout: 8_000,
  }));
}

function summary(message) {
  console.log(message);
  if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${message}\n`);
}

function recentSuccess() {
  const now = Date.now();
  const recent = (value) => {
    const stamp = Date.parse(value);
    return stamp <= now && now - stamp < RECENT_MS;
  };
  if (kind === "release") {
    return api("releases?per_page=20").some((release) =>
      !release.draft && release.prerelease && recent(release.published_at));
  }

  // A previous quick handoff has conclusion=success too, but cannot keep
  // resetting the starvation clock as it never ran the validation step.
  const runs = api("actions/workflows/ci.yml/runs?branch=main&event=push&status=success&per_page=4").workflow_runs;
  return runs.some((run) => String(run.id) !== ownRun && recent(run.updated_at)
    && api(`actions/runs/${run.id}/jobs?per_page=10`).jobs.some((job) =>
      job.steps?.some((step) => step.name === "Lint, cross-platform vet & build" && step.conclusion === "success")));
}

try {
  let main = api("git/ref/heads/main").object.sha;
  if (main === sha) {
    // Give rapid pushes one short quiet window, not a cancellation of work
    // after the build has already started.
    await delay(15_000);
    main = api("git/ref/heads/main").object.sha;
  }
  if (!SHA.test(main || "") || main === sha) process.exit(0);

  const matches = (run) => run.head_sha === main && run.head_branch === "main" &&
    run.event === "push" && !run.conclusion && LIVE.has(run.status) &&
    Number.isSafeInteger(run.id) && run.id > 0 && String(run.id) !== ownRun;
  const runs = api(`actions/workflows/${kind}.yml/runs?branch=main&event=push&head_sha=${main}&per_page=20`).workflow_runs;
  const next = runs.find(matches);
  if (!next || !recentSuccess()) process.exit(0);

  // A newer SHA is not enough: it must contain this commit, and must
  // actually have an eligible push workflow. API errors keep this run.
  if (api(`compare/${sha}...${main}?per_page=1`).merge_base_commit?.sha !== sha ||
      !matches(api(`actions/runs/${next.id}`))) process.exit(0);
  const server = process.env.GITHUB_SERVER_URL || "https://github.com";
  summary(`旧提交 ${sha.slice(0, 8)} 由已确认的后续任务 [${main.slice(0, 8)}](${server}/${repo}/actions/runs/${next.id}) 承接；本次未执行构建。`);
  appendFileSync(process.env.GITHUB_OUTPUT, "skip=yes\n");
} catch {
  // Never claim a handoff when the API is unavailable or inconclusive.
  summary("无法确认后续任务，本次继续执行。");
}
