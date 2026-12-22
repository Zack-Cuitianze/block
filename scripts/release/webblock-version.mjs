#!/usr/bin/env node
// Picks the next Web Block release version for the fork and writes GitHub Actions outputs.
//
// The fork never publishes under upstream's version numbers. The next version is always
// max(upstream stable feed, our committed feed, our git tags, our GitHub releases) + patch.
// Nothing is written to the repository: the chosen version is passed to the build through
// BLOCK_RELEASE_VERSION, which makes applyReleasePlanVersion() sync package.json/mygo.json
// in the runner only.

import { execFileSync } from "node:child_process";
import { appendFileSync, readFileSync } from "node:fs";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const UPSTREAM = "eachann1024/block";
const FALLBACK_REPO = "Zack-Cuitianze/block";
const REPO = process.env.GH_REPO || process.env.GITHUB_REPOSITORY || FALLBACK_REPO;

function parseVersion(value) {
  const match = /^v?(\d+)\.(\d+)\.(\d+)$/.exec(String(value || "").trim());
  return match ? match.slice(1).map(Number) : null;
}

function compare(a, b) {
  for (let i = 0; i < 3; i += 1) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

function bumpPatch(parts) {
  return [parts[0], parts[1], parts[2] + 1];
}

async function fetchJson(url) {
  try {
    const res = await fetch(url, { headers: { "User-Agent": "webblock-release" } });
    if (!res.ok) {
      console.warn(`warning: ${url} -> HTTP ${res.status}`);
      return null;
    }
    return await res.json();
  } catch (err) {
    console.warn(`warning: ${url} -> ${err.message}`);
    return null;
  }
}

function forkReleaseTags() {
  if (!process.env.GH_TOKEN && !process.env.GITHUB_TOKEN) return [];
  try {
    const out = execFileSync("gh", ["api", `repos/${REPO}/releases?per_page=100`, "--jq", ".[].tag_name"], {
      encoding: "utf8",
      env: process.env,
    });
    return out
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean);
  } catch (err) {
    console.warn(`warning: cannot list fork releases: ${err.message}`);
    return [];
  }
}

async function main() {
  const known = [];

  const upstreamFeed = await fetchJson(`https://raw.githubusercontent.com/${UPSTREAM}/main/updates/feed.json`);
  if (upstreamFeed?.latest_version) known.push(upstreamFeed.latest_version);
  if (upstreamFeed?.latest_tag) known.push(upstreamFeed.latest_tag);

  try {
    const local = JSON.parse(readFileSync(resolve(ROOT, "updates/feed.json"), "utf8"));
    if (local?.repo === REPO) {
      if (local.latest_version) known.push(local.latest_version);
      if (local.latest_tag) known.push(local.latest_tag);
      for (const entry of local.releases || []) known.push(entry.version, entry.tag);
    }
  } catch (err) {
    console.warn(`warning: cannot read local feed: ${err.message}`);
  }

  try {
    for (const tag of execFileSync("git", ["tag", "--list", "v*"], { cwd: ROOT, encoding: "utf8" }).split("\n")) {
      known.push(tag.trim());
    }
  } catch (err) {
    console.warn(`warning: cannot list git tags: ${err.message}`);
  }

  known.push(...forkReleaseTags());

  const parsedKnown = known.map(parseVersion).filter(Boolean).sort(compare);
  const highest = parsedKnown[parsedKnown.length - 1] || [0, 0, 0];

  let version;
  const explicit = (process.env.INPUT_VERSION || process.env.WEBLOCK_VERSION || "").trim();
  if (explicit) {
    const parsed = parseVersion(explicit);
    if (!parsed) throw new Error(`invalid explicit version: ${explicit}`);
    if (parsedKnown.some((p) => compare(p, parsed) === 0)) {
      throw new Error(`version ${parsed.join(".")} is already released or tagged`);
    }
    version = parsed;
  } else {
    version = bumpPatch(highest);
    while (parsedKnown.some((p) => compare(p, version) === 0)) version = bumpPatch(version);
  }

  const versionText = version.join(".");
  const tag = `v${versionText}`;
  const publishInput = process.env.INPUT_PUBLISH;
  const publish = publishInput === undefined || publishInput === "" ? true : String(publishInput).trim() !== "false";
  const upstream = upstreamFeed?.latest_version || "";

  const outputs = `version=${versionText}\ntag=${tag}\npublish=${publish}\nupstream=${upstream}\n`;
  if (process.env.GITHUB_OUTPUT) appendFileSync(process.env.GITHUB_OUTPUT, outputs);
  process.stdout.write(outputs);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
