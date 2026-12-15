// Only bounded, allow-listed classifications leave the repository. Never send
// diff text, user paths, commit messages, credentials or note contents.
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

const reviews = new Map();
const areas = [
  ["note API", /^(internal\/plugins\/(mcp_notes|note_bridge|note_transfer|mcp_server)|cmd\/block\/to_block)\.go$/],
  ["Markdown", /^internal\/markdown\/(parse|write|inline|table|paste|raw)/],
  ["mind map", /^internal\/mindmap\/(model|formats|markers)\.go$/],
  ["AI edits", /^internal\/ai\/(plan|plan_files|notebook_scope|builtin)\.go$/],
  ["storage", /^internal\/files\/(conditional_write|ops|notebooks)\.go$/],
  ["editing", /^internal\/(editor|model|codepreview|export)\//],
];
const signals = [
  ["tool schema", /"(?:inputSchema|expected_revision|expected_sha256|block_capabilities|patch_note|read_note|write_note|search_notes|list_notes|open_note)"|--to-block/],
  ["syntax", /@(?:map|sheet|pos)\b|Block(?:Code|Table|Image|Heading|Callout)|ParseMarkdown|SerializeMarkdown|ValidateSourceSyntax|CanonicalLanguage/],
  ["limits", /max\w*(?:Note|FileBytes|PageBytes|RequestBytes)|LimitReader|\.Buffer\(|[Tt]runcat|next_offset/],
  ["integrity", /WriteNoteConditional|ValidateMarkdownPreflight|[Rr]evision|[Cc]onflict|[Ss]ha256/],
];
const root = fileURLToPath(new URL("../", import.meta.url));
const git = (...args) => execFileSync("git", args, {cwd:root, encoding:"utf8", maxBuffer:64*1024*1024});

async function classify(summary) {
  const model = process.env.BLOCK_REVIEW_MODEL || "r/group/low";
  const headers = {"Content-Type":"application/json"};
  if (process.env.MAGPIE_API_KEY) headers.Authorization = "Bearer " + process.env.MAGPIE_API_KEY;
  const response = await fetch("http://127.0.0.1:3425/v1/responses", {
    method:"POST", redirect:"error", signal:AbortSignal.timeout(12000), headers,
    body:JSON.stringify({model, stream:false, input:
      'Classify Block editor changes. Return only JSON {"skill":boolean,"docs":boolean}. Does the changed behavior require to-block skill or developer documentation coverage? Public syntax, tools, limits or data preservation rules need both. Implementation-only changes need neither. Evidence is limited to areas and changed signals. ' + JSON.stringify(summary)})
  });
  if (!response.ok) throw Error(String(response.status));
  const data = await response.json();
  const raw = data.output_text ?? data.output?.flatMap(i=>i.content ?? []).find(i=>i.type==="output_text")?.text;
  const result = JSON.parse(raw);
  if (typeof result.skill !== "boolean" || typeof result.docs !== "boolean") throw Error("invalid decision");
  return result;
}

export async function reviewNoteImpact(files, committed=false) {
  const range = committed ? ["HEAD^","HEAD"] : ["HEAD"];
  const diff = (...args)=>git("diff","--no-ext-diff","--no-textconv","--no-renames",...args,...range,"--",...files);
  const changed = diff("--name-only","-z").split("\0").filter(Boolean);
  const relevant = changed.filter(f=>areas.some(([,re])=>re.test(f)) || /^(internal|cmd)\/.*\.go$/.test(f));
  if (!relevant.length) return;
  const evidence = [];
  const hash = createHash("sha256");
  for (const file of relevant) {
    const patch = git("diff","--no-ext-diff","--no-textconv","--no-renames","-U0",...range,"--",file);
    hash.update(patch);
    const lines = patch.split("\n").filter(l=>/^[+-](?![+-])/.test(l) && !/^[+-]\s*\/\//.test(l)).join("\n");
    const area = areas.find(([,re])=>re.test(file))?.[0];
    const flags = signals.filter(([,re])=>re.test(lines)).map(([name])=>name);
    if (lines && (area || flags.includes("tool schema"))) evidence.push({area:area || "other",flags});
  }
  if (!evidence.length) return;
  const key = hash.digest("hex");
  let decision = reviews.get(key);
  if (!decision) {
    try {
      decision = await classify(evidence);
      console.log("[ship] to-block model review",decision);
    } catch {
      console.warn("[ship] to-block reviewer unavailable; applying local rules.");
      decision = {skill:false, docs:false};
    }
    reviews.set(key,decision);
  }
  const critical = evidence.some(({area,flags})=>flags.includes("tool schema") ||
    (area!=="editing" && flags.some(f=>f==="syntax" || f==="limits")) ||
    (area==="storage" && flags.includes("integrity")));
  const missing = [];
  const updated = re => changed.some(f=>re.test(f) && git("diff","--no-ext-diff","--no-textconv","--no-renames","-U0",...range,"--",f).split("\n").some(l=>/^\+(?!\+\+)\s*\S/.test(l)));
  if ((critical || decision.skill) && !updated(/^assets\/skills\/to-block\/.*$/)) missing.push("assets/skills/to-block");
  if ((critical || decision.docs) && !updated(/^docs\/(?:zh\/)?[^\n]+\.md$/)) missing.push("developer docs under docs/");
  if (missing.length) throw Error("Check Block behavior and include the missing updates in --files: "+missing.join(", "));
}
