import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import {
  EN_SECTIONS,
  ZH_SECTIONS,
  lineMixesLanguages,
  validateReleaseNotes,
} from "./release-notes-check.mjs";

export { lineMixesLanguages, validateReleaseNotes };

// 唯一的模型通道：Cloudflare CI 网关 → VPS Magpie。不走 Tailscale，不调用户 Mac，仓库里不存密钥。
// 网关只放行 GitHub Actions OIDC（eachann1024）或它的静态密钥，且只认 group/low；
// 换哪个模型、失败换下一个都由 VPS 上的路由组决定，这里不维护模型列表。
const CI_AI_CHAT_URL = "https://ci-ai.cooool.top/v1/chat/completions";
const CI_AI_AUDIENCE = "cooool-ci-ai";
const OIDC_TIMEOUT_MS = 15_000;
export const CHANGELOG_PROVIDERS = [{ model: "group/low" }];

const DIR = fileURLToPath(new URL(".", import.meta.url));
const ROOT = resolve(DIR, "../..");
const PROMPT_PATH = resolve(DIR, "changelog-prompt.md");
// 只剩一条模型通道：网关偶发 5xx、429、断线时等一会儿重试，不让一次抖动就丢掉更新说明。
const MAX_ATTEMPTS = 3;
const RETRY_DELAY_MS = 5_000;
// 已观察到上游 502 约 30 秒才返回。超时短于这个时间会被记成连接失败，掩盖真实状态码。
// group/low 常落到推理模型：默认推理强度要想 1 万多 token、单次 90–200 秒，必超时；
// 压到 low 后实测 30–70 秒，超时留到 150 秒，三次重试仍在 8 分钟总预算内。
const TIMEOUT_MS = 150_000;
const REASONING_EFFORT = "low";
const BATCH_THRESHOLD = 15;
const BATCH_SIZE = 12;
const MAX_POLISH_MS = 8 * 60 * 1000;
const BOT_AUTHORS = new Set(["github-actions[bot]", "github-actions"]);
const VERSION_BUMP = /^chore\(release\):\s*v\d+\.\d+\.\d+\s*$/i;
const INTERNAL_COMMIT = /^(?:chore|ci|docs|test)(?:\([^)]*\))?!?:\s|^Update README\.md$|^(?:feat|fix)\((?:src|assets|scripts|deps|designs)\):\s*(?:add|update|remove)\b/i;
const NON_SHIPPABLE_EXACT = new Set([
  "updates/feed.json",
  "updates/nightly-feed.json",
  ".ai-map.md",
  "README.md",
  "README.en.md",
  "AGENTS.md",
  "DESIGN.md",
  ".github/pull_request_template.md",
  ".github/workflows/ci.yml",
  ".github/workflows/prune-release-assets.yml",
  ".github/workflows/promote-stable.yml",
  ".github/workflows/release-deltas.yml",
  "scripts/lint_design.py",
  "scripts/gen_ai_map.py",
  "scripts/dump_ai_state.py",
  "scripts/fast-check.sh",
  "scripts/build_readme_svgs.py",
]);

function isNonShippablePath(filePath) {
  const p = String(filePath || "").replaceAll("\\", "/").replace(/^\.\//, "");
  if (!p) return true;
  if (NON_SHIPPABLE_EXACT.has(p)) return true;
  if (p.startsWith("docs/")) return true;
  if (p.endsWith("_test.go")) return true;
  return false;
}

export function isExcludedCommit({ author = "", subject = "", releaseNote = "", releaseNoteEn = "", paths = [] }) {
  if (BOT_AUTHORS.has(author)) return true;
  if (/^none$/i.test(releaseNote.trim()) || /^none$/i.test(releaseNoteEn.trim())) return true;
  if (VERSION_BUMP.test(subject)) return true;
  const hasExplicitNote = Boolean(releaseNote.trim() || releaseNoteEn.trim());
  if (!hasExplicitNote && INTERNAL_COMMIT.test(subject.trim())) return true;
  if (!hasExplicitNote && Array.isArray(paths) && (paths.length === 0 || paths.every(isNonShippablePath))) return true;
  return false;
}

function splitNote(raw = "") {
  const text = raw.trim();
  if (!text || !text.includes("|||")) return { zh: text, en: "" };
  const [zh, ...rest] = text.split("|||");
  return { zh: zh.trim(), en: rest.join("|||").trim() };
}

export function listCommits(root = ROOT, rangeSpec = "-n 20") {
  const COMMIT_MARKER = "<<<BLOCK_COMMIT>>>";
  const args = [
    "-c",
    "core.quotepath=false",
    "log",
    "--no-merges",
    "--topo-order",
    "--reverse",
    "--date=format-local:%Y-%m-%d",
    "--name-only",
    "-z",
    `--format=${COMMIT_MARKER}%x00%H%x00%an%x00%cd%x00%s%x00%(trailers:key=Release-Note,valueonly,separator=%x20)%x00%(trailers:key=Release-Note-En,valueonly,separator=%x20)%x00%(trailers:key=Release-Type,valueonly,separator=%x20)%x00%b%x00`,
  ];
  if (rangeSpec.startsWith("-n")) args.push(...rangeSpec.split(/\s+/));
  else args.push(rangeSpec);
  const out = execFileSync("git", args, {
    cwd: root,
    encoding: "utf8",
    maxBuffer: 64 * 1024 * 1024,
    env: { ...process.env, TZ: "Asia/Shanghai" },
  });
  if (!out) return [];
  const tokens = out.split("\x00");
  const commits = [];
  let idx = 0;
  while (idx < tokens.length) {
    const token = tokens[idx].replace(/^\n+/, "");
    if (token !== COMMIT_MARKER) {
      idx += 1;
      continue;
    }
    const sha = (tokens[idx + 1] || "").trim();
    const author = tokens[idx + 2] || "";
    const date = tokens[idx + 3] || "";
    const subject = tokens[idx + 4] || "";
    const releaseNoteRaw = tokens[idx + 5] || "";
    const releaseNoteEnRaw = tokens[idx + 6] || "";
    const releaseType = (tokens[idx + 7] || "").trim().toLowerCase();
    const body = cleanBody(tokens[idx + 8] || "");
    idx += 9;
    const paths = [];
    while (idx < tokens.length) {
      const next = tokens[idx].replace(/^\n+/, "");
      if (next === COMMIT_MARKER) break;
      const trimmed = next.trim();
      if (trimmed) paths.push(trimmed);
      idx += 1;
    }
    if (!/^[0-9a-f]{40}$/i.test(sha)) continue;
    const split = splitNote(releaseNoteRaw);
    commits.push({
      sha,
      author,
      date,
      subject,
      releaseType,
      releaseNote: split.zh,
      releaseNoteEn: (releaseNoteEnRaw || "").trim() || split.en,
      body,
      paths,
    });
  }
  return commits;
}

const TRAILER_LINE = /^(?:Block-Version|Release-Type|Release-Note(?:-En)?|Co-authored-by|Signed-off-by|Change-Id):/i;
const MAX_BODY = 600;
const MAX_PATHS = 8;

// 提交正文去掉 trailer 和空行，压成一行，给模型判断用户能感受到什么。
function cleanBody(raw) {
  const text = String(raw)
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line && !TRAILER_LINE.test(line))
    .join(" ");
  return text.length > MAX_BODY ? `${text.slice(0, MAX_BODY)}…` : text;
}

function shortToken(value) {
  if (typeof value !== "string") return "";
  const token = value.trim();
  return /^[A-Za-z0-9_.:-]{1,40}$/.test(token) ? token : "";
}

function errorToken(body) {
  const data = Array.isArray(body) ? body[0] : body;
  if (!data || typeof data !== "object") return "";
  const error = data.error;
  if (typeof error === "string") return shortToken(error);
  if (error && typeof error === "object") {
    return shortToken(error.status) || shortToken(error.type) || shortToken(error.code) || shortToken(error.kind);
  }
  return shortToken(data.type) || shortToken(data.code);
}

export function publicFailure(err, model = "模型") {
  if (typeof err?.publicReason === "string" && err.publicReason) return `${model}：${err.publicReason}`;
  const name = err?.name || "";
  const msg = String(err?.message || "");
  if (name === "TimeoutError" || /The operation was aborted|timeout/i.test(msg)) return `${model}：请求超时`;
  if (name === "AbortError") return `${model}：请求已中止`;
  const http = /^HTTP (\d{3})(?: ([A-Za-z0-9_.:-]{1,40}))?$/.exec(msg);
  if (http) return `${model}：HTTP ${http[1]}${http[2] ? `（${http[2]}）` : ""}`;
  if (/redirect/i.test(msg)) return `${model}：拒绝跳转到其他地址`;
  if (/fetch failed|ECONN|ENOTFOUND|EHOSTUNREACH|network/i.test(msg)) return `${model}：无法连接`;
  return `${model}：没有生成更新说明`;
}

function httpFailure(status, body) {
  const token = errorToken(body);
  const err = new Error(token ? `HTTP ${status} ${token}` : `HTTP ${status}`);
  err.transient = status >= 500 || status === 429;
  return err;
}

function publicError(reason) {
  const err = new Error(reason);
  err.publicReason = reason;
  return err;
}

// CI 网关的凭据：本地验证用 CI_AI_KEY（网关静态密钥），GitHub Actions 里用 OIDC。
function ciAiCredential(env) {
  const key = String(env.CI_AI_KEY || "").trim();
  if (key) return { key };
  const url = String(env.ACTIONS_ID_TOKEN_REQUEST_URL || "").trim();
  const token = String(env.ACTIONS_ID_TOKEN_REQUEST_TOKEN || "").trim();
  if (url && token) return { url, token };
  return null;
}

// 每次请求前现取：OIDC 令牌几分钟就过期，多批或多轮调用会跨过它的有效期。
async function ciAiHeaders(credential) {
  let bearer = credential.key;
  if (!bearer) {
    let url;
    try {
      url = new URL(credential.url);
    } catch {
      throw publicError("OIDC 地址不合法");
    }
    url.searchParams.set("audience", CI_AI_AUDIENCE);
    const res = await fetch(url, {
      headers: { authorization: `Bearer ${credential.token}` },
      redirect: "error",
      signal: AbortSignal.timeout(OIDC_TIMEOUT_MS),
    });
    const data = await readJsonBody(res);
    if (!res.ok) throw publicError(`获取 OIDC 令牌失败（HTTP ${res.status}）`);
    bearer = typeof data?.value === "string" ? data.value.trim() : "";
    if (!bearer) throw publicError("OIDC 令牌为空");
  }
  return { "content-type": "application/json", authorization: `Bearer ${bearer}` };
}

// 把能调用的模型排出来；缺凭据时写明原因，不调用。
export function resolveProviders(env) {
  const credential = ciAiCredential(env);
  if (!credential) {
    return { ready: [], skipped: CHANGELOG_PROVIDERS.map(({ model }) => `${model}：没有 OIDC 权限（job 需要 id-token: write）`) };
  }
  const ready = CHANGELOG_PROVIDERS.map(({ model }) => ({ model, url: CI_AI_CHAT_URL, headers: () => ciAiHeaders(credential) }));
  return { ready, skipped: [] };
}

function messageText(content) {
  if (typeof content === "string") return content;
  if (!Array.isArray(content)) return "";
  return content.map((part) => {
    if (typeof part === "string") return part;
    if (part && typeof part.text === "string") return part.text;
    return "";
  }).join("");
}

function baseModel(name) {
  return String(name || "").trim().toLowerCase().split("@")[0].split("/").pop();
}

// 路由组由 VPS 挑模型，返回的是实际模型名，不和请求名比。
export function readCompletion(requested, data) {
  const used = typeof data?.model === "string" && data.model.trim() ? data.model.trim() : requested;
  if (!requested.startsWith("group/") && baseModel(used) !== baseModel(requested)) {
    const err = new Error("响应模型不符");
    err.publicReason = `响应模型是 ${shortToken(used) || "未知"}，未采用`;
    throw err;
  }
  const raw = messageText(data?.choices?.[0]?.message?.content);
  if (!raw.trim()) {
    const err = new Error("模型返回为空");
    err.publicReason = "返回内容为空";
    err.retry = true;
    throw err;
  }
  return { model: baseModel(used), raw };
}

async function readJsonBody(res) {
  const text = await res.text();
  if (!text.trim()) return null;
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

function commitLines(commits) {
  return commits.map(({ subject, releaseNote = "", releaseNoteEn = "", body = "", paths = [] }, i) => {
    const clean = subject.replace(/\s*\(#\d+\)$/, "").trim();
    let head = clean;
    if (releaseNote && releaseNoteEn) head = `${clean} | ${releaseNote} ||| ${releaseNoteEn}`;
    else if (releaseNote) head = `${clean} | ${releaseNote}`;
    else if (releaseNoteEn) head = `${clean} ||| ${releaseNoteEn}`;
    const lines = [`${i + 1}. ${head}`];
    if (body) lines.push(`   body: ${body}`);
    const shown = paths.filter((p) => !isNonShippablePath(p)).slice(0, MAX_PATHS);
    if (shown.length) lines.push(`   files: ${shown.join(", ")}${paths.length > shown.length ? ", …" : ""}`);
    return lines.join("\n");
  });
}

async function polishBatch({ version, commits, provider, system }) {
  const { model, url, headers, timeoutMs = TIMEOUT_MS } = provider;
  const inputLines = commitLines(commits);
  if (!inputLines.length) return { status: "empty", model };
  const asked = `These are the only commits for Block ${version} since the previous tag (${inputLines.length}):\n\n${inputLines.join("\n\n")}`;
  let lastRaw = "";
  let lastProblem = "";
  let failure = `${model}：没有生成更新说明`;
  for (let attempt = 1; attempt <= MAX_ATTEMPTS; attempt += 1) {
    const messages = [{ role: "system", content: system }, { role: "user", content: asked }];
    if (attempt > 1 && lastRaw) {
      messages.push({ role: "assistant", content: lastRaw });
      messages.push({
        role: "user",
        content: (lastProblem ? `Validation error: ${lastProblem}\n\n` : "") + "Proofread and rewrite. The previous draft failed release-note validation. Keep English above --- and Simplified Chinese below, match sections and bullet counts between both languages, start every bullet with its feature area (English \"Area: ...\", Chinese \"功能位置：...\"), and avoid technical identifiers. Output markdown only.",
      });
    }
    try {
      const res = await fetch(url, {
        method: "POST",
        headers: await headers(),
        redirect: "error",
        signal: AbortSignal.timeout(timeoutMs),
        body: JSON.stringify({ model, temperature: 0.2, reasoning_effort: REASONING_EFFORT, messages }),
      });
      const data = await readJsonBody(res);
      if (!res.ok) throw httpFailure(res.status, data);
      if (!data) {
        const err = new Error("响应不是 JSON");
        err.publicReason = "响应不是 JSON";
        throw err;
      }
      const completion = readCompletion(model, data);
      lastRaw = completion.raw;
      lastProblem = "";
      let markdown = "";
      try {
        markdown = validateReleaseNotes(completion.raw);
      } catch (err) {
        markdown = "";
        lastProblem = String(err?.message || "").split("\n")[0];
      }
      if (!markdown) {
        const err = new Error("生成结果未通过更新说明校验");
        // 把最后一次没过的具体规则写进日志，否则发版失败时无从排查。
        err.publicReason = `生成结果未通过更新说明校验（${clipReason(lastProblem)}）`;
        err.retry = true;
        throw err;
      }
      const listed = listedItems(markdown);
      const minimum = minRequiredBullets(commits.length);
      if (listed < minimum) {
        lastProblem = `The draft only has ${listed} bullets for ${commits.length} commits (need at least ${minimum}). Cover all distinct changes; related follow-up commits may be merged, but do not omit independent changes.`;
        const err = new Error(`notes list ${listed} items for ${commits.length} commits`);
        err.publicReason = `条目数过少 ${listed}/${commits.length}`;
        err.retry = true;
        throw err;
      }
      return { status: "polished", markdown, model: completion.model };
    } catch (err) {
      failure = publicFailure(err, model);
      const transient = Boolean(err?.transient) || err?.name === "TypeError" || err?.name === "TimeoutError";
      if (!err?.retry && !transient) break;
      if (transient && attempt < MAX_ATTEMPTS) await new Promise((done) => setTimeout(done, RETRY_DELAY_MS));
    }
  }
  return { status: "fallback", reason: failure };
}

function collectHalfBuckets(half, sections, buckets, lang) {
  let index = -1;
  for (const rawLine of half.split("\n")) {
    const line = rawLine.trim();
    if (!line) continue;
    const section = sections.indexOf(line);
    if (section >= 0) {
      index = section;
      continue;
    }
    if (line === "### Download" || line === "### 下载" || line.startsWith("Website:") || line.startsWith("官网：")) {
      break;
    }
    const bullet = /^[-*•]\s+(.+)$/.exec(line);
    if (bullet && index >= 0) {
      buckets[index][lang].push(bullet[1].trim());
    }
  }
}

function mergePolishedBatches(markdowns) {
  const buckets = [{ zh: [], en: [] }, { zh: [], en: [] }, { zh: [], en: [] }, { zh: [], en: [] }];
  for (const markdown of markdowns) {
    const [enHalf = "", zhHalf = ""] = markdown.split(/\n\s*---\s*\n/);
    collectHalfBuckets(enHalf, EN_SECTIONS, buckets, "en");
    collectHalfBuckets(zhHalf, ZH_SECTIONS, buckets, "zh");
  }
  const en = renderHalf("## English", EN_SECTIONS, buckets, "en");
  const zh = renderHalf("## 中文", ZH_SECTIONS, buckets, "zh");
  if (!en || !zh) return "";
  return validateReleaseNotes(`${en}\n\n---\n\n${zh}`);
}

// 提交多时分批写。每一批各自按顺序换模型：哪一批没过只重做那一批，前面写好的批次保留。
async function polishInBatches({ version, commits, ready, system, deadline, reasons }) {
  const batchMarkdowns = [];
  const models = [];
  let first = 0; // 上一批写成的模型排最前，整份说明尽量出自同一个模型
  for (let offset = 0; offset < commits.length; offset += BATCH_SIZE) {
    const no = offset / BATCH_SIZE + 1;
    const batch = commits.slice(offset, offset + BATCH_SIZE);
    let done = null;
    for (let i = 0; i < ready.length && !done; i += 1) {
      if (Date.now() >= deadline) {
        reasons.push(`第 ${no} 批：总时间预算已用完`);
        break;
      }
      const index = (first + i) % ready.length;
      const result = await polishBatch({ version, commits: batch, provider: ready[index], system });
      if (result.status === "polished" && result.markdown) {
        done = result;
        first = index;
      } else {
        reasons.push(`第 ${no} 批 ${result.reason || `${ready[index].model}：没有生成结果`}`);
      }
    }
    if (!done) return { status: "fallback" };
    batchMarkdowns.push(done.markdown);
    if (!models.includes(done.model)) models.push(done.model);
  }
  try {
    const markdown = mergePolishedBatches(batchMarkdowns);
    const listed = markdown ? listedItems(markdown) : 0;
    const minimum = minRequiredBullets(commits.length);
    if (!markdown || listed < minimum) {
      reasons.push(markdown ? `合并后条目数过少 ${listed}/${commits.length}` : "合并结果未通过更新说明校验");
      return { status: "fallback" };
    }
    return { status: "polished", markdown, model: models.join(" + ") };
  } catch {
    reasons.push("合并结果未通过更新说明校验");
    return { status: "fallback" };
  }
}

export async function polishReleaseNotes({ version, commits, env = process.env }) {
  if (!commits.length) return { status: "empty" };
  const { ready, skipped } = resolveProviders(env);
  const reasons = [...skipped];
  const system = readFileSync(PROMPT_PATH, "utf8");
  const deadline = Date.now() + MAX_POLISH_MS;
  if (commits.length > BATCH_THRESHOLD && ready.length) {
    const result = await polishInBatches({ version, commits, ready, system, deadline, reasons });
    if (result.status === "polished") return { ...result, attempts: reasons };
    return { status: "fallback", reason: reasons.join("；") || "没有可用的模型" };
  }
  for (const provider of ready) {
    if (Date.now() >= deadline) {
      reasons.push(`${provider.model}：总时间预算已用完，未调用`);
      continue;
    }
    const result = await polishBatch({ version, commits, provider, system });
    if (result.status === "polished" && result.markdown) return { ...result, attempts: reasons };
    reasons.push(result.reason || `${provider.model}：没有生成更新说明`);
  }
  return { status: "fallback", reason: reasons.join("；") || "没有可用的模型" };
}

function clipReason(text) {
  const one = String(text || "").replace(/\s+/g, " ").trim();
  if (!one) return "原因未知";
  return one.length > 160 ? `${one.slice(0, 160)}…` : one;
}

function minRequiredBullets(commitCount) {
  if (commitCount <= 1) return commitCount;
  return Math.max(1, Math.ceil(commitCount * 0.5));
}

function listedItems(markdown) {
  const english = markdown.split(/\n\s*---\s*\n/)[0] || "";
  return english.split("\n").filter((line) => /^[-*•]\s+\S/.test(line)).length;
}

function renderHalf(title, sections, buckets, lang) {
  const lines = [title, ""];
  let any = false;
  for (let i = 0; i < sections.length; i += 1) {
    const items = buckets[i][lang];
    if (!items.length) continue;
    if (any) lines.push("");
    lines.push(sections[i], ...items.map((item) => `- ${item}`));
    any = true;
  }
  return any ? lines.join("\n") : "";
}

// 校验和排版与 GitHub 正文共用一套规则。每个提交只写一对中英文条目。
export function formatCommitNote({ releaseType, releaseNote, releaseNoteEn }) {
  const index = ["new", "improvement", "fix", "other"].indexOf(releaseType);
  if (index < 0 || !releaseNote || !releaseNoteEn || /[\r\n]|\|\|\|/.test(releaseNote + releaseNoteEn)) {
    throw new Error("需要分类 new/improvement/fix/other 和单行中英文更新说明");
  }
  return validateReleaseNotes(
    `## English\n${EN_SECTIONS[index]}\n- ${releaseNoteEn}\n\n---\n\n## 中文\n${ZH_SECTIONS[index]}\n- ${releaseNote}`,
  );
}

export function splitCommitNotes(userCommits) {
  const drafts = [];
  const missing = [];
  for (const commit of userCommits) {
    try {
      drafts.push(formatCommitNote(commit));
    } catch {
      // 旧提交、手工提交仍可沿用原来的补写流程。
      missing.push(commit);
    }
  }
  return { drafts, missing };
}

// 模型可能把几次提交写成一条。只复用完整匹配的提交前缀，不拆分或猜测条目归属。
function cachedNotes(path, missing) {
  if (!path || !missing.length) return null;
  try {
    const { shas, markdown } = JSON.parse(readFileSync(path, "utf8"));
    if (!Array.isArray(shas) || !shas.length || shas.length > missing.length ||
        !shas.every((sha, i) => sha === missing[i].sha)) return null;
    const validated = validateReleaseNotes(markdown);
    if (!validated || listedItems(validated) < minRequiredBullets(shas.length)) return null;
    return { count: shas.length, markdown: validated };
  } catch {
    return null;
  }
}

export async function buildReleaseNotes({ version, commits, env = process.env }) {
  const userCommits = commits.filter((commit) => !isExcludedCommit(commit));
  if (userCommits.length === 0) {
    return { skip: true, reason: "没有面向用户的新提交", markdown: "" };
  }
  const { drafts, missing } = splitCommitNotes(userCommits);
  const cachePath = env.BLOCK_NOTES_CACHE;
  const cached = cachedNotes(cachePath, missing);
  const pending = missing.slice(cached?.count || 0);
  const generated = cached ? [cached.markdown] : [];
  let model = "";
  if (pending.length) {
    const polished = await polishReleaseNotes({ version, commits: pending, env });
    if (polished.status !== "polished" || !polished.markdown) {
      return { skip: false, source: "none", generationFailed: true, reason: polished.reason, markdown: "" };
    }
    model = polished.model;
    generated.push(polished.markdown);
    if (cachePath) {
      const snapshot = { shas: missing.map((c) => c.sha), markdown: mergePolishedBatches(generated) };
      try {
        writeFileSync(cachePath, JSON.stringify(snapshot));
      } catch {
        console.warn("未能保存补写的更新说明，不影响本次发布。");
      }
    }
  }
  return {
    skip: false, source: model ? "polished" : cached ? "cache" : "commits", model, generationFailed: false,
    counts: { supplied: drafts.length, cached: cached?.count || 0, pending: pending.length },
    markdown: mergePolishedBatches([...drafts, ...generated]),
  };
}

if (import.meta.main) {
  const sinceIdx = process.argv.indexOf("--since");
  const limitIdx = process.argv.indexOf("--limit");
  const range = sinceIdx >= 0 && process.argv[sinceIdx + 1]
    ? `${process.argv[sinceIdx + 1]}..HEAD`
    : `-n ${limitIdx >= 0 && process.argv[limitIdx + 1] ? process.argv[limitIdx + 1] : "12"}`;
  const commits = listCommits(ROOT, range);
  const { listGitTagVersions, nextReleaseVersion, readPackageVersion } = await import("./select-release.mjs");
  const version = nextReleaseVersion({
    currentVersion: readPackageVersion(ROOT),
    tagVersions: listGitTagVersions(ROOT),
  });
  const result = await buildReleaseNotes({ version, commits });
  if (result.model) console.error(`更新说明由 ${result.model} 生成。`);
  console.log(result.markdown || `没有生成：${result.reason}`);
}
