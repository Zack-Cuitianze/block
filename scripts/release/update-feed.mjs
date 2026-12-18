import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { CHUNK_BASELINE, CHUNK_FORMAT, isDeltaAsset, parseDeltaAssetName, RELEASE_ASSETS } from "./allowed-assets.mjs";
import {
  compareVersions,
  fetchReleasePage,
  gh,
  REPO,
  ROOT,
  versionFromTag,
} from "./select-release.mjs";

export const FEED_PATH = resolve(ROOT, "updates/feed.json");
export const NIGHTLY_FEED_PATH = resolve(ROOT, "updates/nightly-feed.json");
export const MAX_FEED_RELEASES = 50;
export const BPATCH_HEADER_SIZE = 80;

const ASSET_ORDER = new Map(RELEASE_ASSETS.map((name, index) => [name, index]));
const SHA256_DIGEST_RE = /^sha256:([0-9a-f]{64})$/i;
const SHA256_HEX_RE = /^[0-9a-f]{64}$/i;
const VALID_DELTA_FORMATS = new Set(["bpatch-br-v1", "bpatch-xz-v1", CHUNK_FORMAT]);
const BPATCH_MAGIC = Buffer.from("BPATCH01", "ascii");
const CODEC_TO_FORMAT = {
  1: "bpatch-br-v1",
  2: "bpatch-xz-v1",
  3: CHUNK_FORMAT,
};
const KIND_NAMES = {
  1: "file",
  2: "mac-bundle",
};

function emptyLangNotes() {
  return {
    highlights: "",
    new: [],
    improvements: [],
    fixes: [],
    other: [],
  };
}

function detectHalfLang(part) {
  if (/^##\s*中文\s*$/m.test(part)) return "zh";
  if (/^##\s*English\b/im.test(part)) return "en";

  const hasZhMarker = /(?:^|\n)\s*(?:🌈\s*)?本次更新重点\s*[：:]|^(?:#{1,6}\s*)?(?:✨\s*(?:新功能|新增)|🪐\s*(?:优化|改进)|🐛\s*修复|新功能|新增|改进|优化|修复|其他|下载)\s*$/m.test(part);
  const hasEnMarker = /(?:^|\n)\s*(?:🌈\s*)?Highlights\s*[：:]|^(?:#{1,6}\s*)?(?:✨\s*New|🪐\s*(?:Improved|Improvements)|🐛\s*(?:Fixed|Fixes)|New|Improvements|Improved|Fixes|Fixed|Other|Download)\s*$/im.test(part);

  if (hasZhMarker && !hasEnMarker) return "zh";
  if (hasEnMarker && !hasZhMarker) return "en";

  const cjkCount = (part.match(/[\u3400-\u9fff]/g) || []).length;
  const latinCount = (part.match(/[A-Za-z]+/g) || []).length;
  return cjkCount > 0 && cjkCount >= latinCount ? "zh" : "en";
}

function matchSectionKey(line) {
  if (/^(?:#{1,6}\s*)?(?:✨\s*)?(?:New|新功能|新增)\s*$/i.test(line)) return "new";
  if (/^(?:#{1,6}\s*)?(?:🪐\s*)?(?:Improvements|Improved|改进|优化)\s*$/i.test(line)) return "improvements";
  if (/^(?:#{1,6}\s*)?(?:🐛\s*)?(?:Fixes|Fixed|修复)\s*$/i.test(line)) return "fixes";
  if (/^(?:#{1,6}\s*)?(?:[📦🔧📝🛠️]\s*)?(?:Other|其他)\s*$/i.test(line)) return "other";
  return null;
}

function isFooterLine(line) {
  return /^(?:Website|官网)\s*[：:]/i.test(line)
    || /^Download the macOS, Windows, or Linux installer/i.test(line)
    || /^macOS、Windows\s*和\s*Linux\s*的安装包/i.test(line);
}

function parseHalf(part, target) {
  const lines = part.split("\n");
  let currentKey = null;
  let inHighlights = false;
  let inFooter = false;

  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) {
      inHighlights = false;
      continue;
    }
    if (/^##\s*(?:English|中文)\s*$/i.test(line)) {
      inHighlights = false;
      continue;
    }
    if (/^#{1,6}\s*(?:Download|下载)\s*$/i.test(line)) {
      inFooter = true;
      currentKey = null;
      inHighlights = false;
      continue;
    }
    if (inFooter || isFooterLine(line)) {
      inHighlights = false;
      continue;
    }

    const highlightsMatch = /^(?:🌈\s*)?(?:Highlights|本次更新重点)\s*[：:]\s*(.*)$/i.exec(line);
    if (highlightsMatch) {
      const text = highlightsMatch[1].trim();
      target.highlights = target.highlights ? `${target.highlights} ${text}`.trim() : text;
      currentKey = null;
      inHighlights = true;
      continue;
    }

    const sectionKey = matchSectionKey(line);
    if (sectionKey) {
      currentKey = sectionKey;
      inHighlights = false;
      continue;
    }

    const bulletMatch = /^[-*•]\s+(.+)$/.exec(line);
    if (bulletMatch) {
      inHighlights = false;
      target[currentKey || "other"].push(bulletMatch[1].trim());
      continue;
    }

    if (inHighlights) {
      target.highlights = target.highlights ? `${target.highlights} ${line}`.trim() : line;
    }
  }
}

export function parseReleaseBody(body) {
  const result = {
    zh: emptyLangNotes(),
    en: emptyLangNotes(),
  };
  const normalized = String(body ?? "").replace(/\r\n?/g, "\n").trim();
  if (!normalized) return result;

  const parts = normalized.split(/\n\s*---\s*\n/).map((part) => part.trim()).filter(Boolean);
  for (const part of parts) {
    const lang = detectHalfLang(part);
    parseHalf(part, result[lang]);
  }
  return result;
}

function extractSha256(asset, fallbackHashes = {}) {
  const digest = String(asset?.digest || "").trim();
  const match = SHA256_DIGEST_RE.exec(digest);
  if (match) return match[1].toLowerCase();
  const fallback = fallbackHashes[asset?.name];
  if (typeof fallback === "string" && SHA256_HEX_RE.test(fallback.trim())) {
    return fallback.trim().toLowerCase();
  }
  return "";
}

function getGithubToken() {
  return (process.env.GH_TOKEN || process.env.GITHUB_TOKEN || "").trim();
}

export function parseBpatchHeader(input) {
  const buf = Buffer.isBuffer(input) ? input : Buffer.from(input);
  if (buf.length < BPATCH_HEADER_SIZE) {
    throw new Error(`BPATCH01 header too short: got ${buf.length} bytes, need ${BPATCH_HEADER_SIZE}`);
  }
  if (!buf.subarray(0, 8).equals(BPATCH_MAGIC)) {
    throw new Error(`Invalid BPATCH01 magic: ${buf.subarray(0, 8).toString("hex")}`);
  }
  const codec = buf.readUInt8(8);
  const kind = buf.readUInt8(9);
  const flags = buf.readUInt16BE(10);
  const reserved = buf.readUInt32BE(12);
  const format = CODEC_TO_FORMAT[codec];
  if (!format) {
    throw new Error(`Unsupported BPATCH01 codec: ${codec}`);
  }
  const kindName = KIND_NAMES[kind];
  if (!kindName) {
    throw new Error(`Unsupported BPATCH01 kind: ${kind}`);
  }
  const from_sha256 = buf.subarray(16, 48).toString("hex").toLowerCase();
  const to_sha256 = buf.subarray(48, 80).toString("hex").toLowerCase();
  return {
    format,
    codec,
    kind,
    kind_name: kindName,
    flags,
    reserved,
    from_sha256,
    to_sha256,
  };
}

async function readFirstBytes(res, count) {
  if (!res.body) {
    const ab = await res.arrayBuffer();
    return Buffer.from(ab).subarray(0, count);
  }
  const reader = res.body.getReader();
  const chunks = [];
  let total = 0;
  try {
    while (total < count) {
      const { value, done } = await reader.read();
      if (done) break;
      if (value && value.byteLength > 0) {
        chunks.push(Buffer.from(value));
        total += value.byteLength;
      }
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
  return Buffer.concat(chunks, total).subarray(0, count);
}

export async function fetchRemoteBpatchHeader(asset, { repo = REPO, attempts = 3 } = {}) {
  const token = getGithubToken();
  let lastError;
  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    try {
      let targetUrl = String(asset?.browser_download_url || "").trim();
      let useAuth = false;

      if (token && asset?.id) {
        const apiUrl = `https://api.github.com/repos/${repo}/releases/assets/${asset.id}`;
        const redirectRes = await fetch(apiUrl, {
          headers: {
            Accept: "application/octet-stream",
            Authorization: `Bearer ${token}`,
            "User-Agent": "block-release-feed",
            "X-GitHub-Api-Version": "2022-11-28",
          },
          redirect: "manual",
        });
        if (redirectRes.status >= 300 && redirectRes.status < 400 && redirectRes.headers.get("location")) {
          targetUrl = redirectRes.headers.get("location");
          await redirectRes.body?.cancel?.().catch(() => {});
          useAuth = false;
        } else if (redirectRes.ok) {
          const headBuf = await readFirstBytes(redirectRes, BPATCH_HEADER_SIZE);
          return parseBpatchHeader(headBuf);
        } else {
          await redirectRes.body?.cancel?.().catch(() => {});
        }
      }

      if (!targetUrl) {
        throw new Error(`Delta asset ${asset?.name || "(unknown)"} has no downloadable URL`);
      }

      // 手动跟随重定向，确保跨主机跳转时不转发 GitHub Authorization 头。
      let currentUrl = targetUrl;
      let currentAuth = useAuth;
      let response = null;
      for (let hops = 0; hops < 6; hops += 1) {
        const headers = {
          Range: `bytes=0-${BPATCH_HEADER_SIZE - 1}`,
          "User-Agent": "block-release-feed",
        };
        if (currentAuth && token) {
          headers.Authorization = `Bearer ${token}`;
        }
        const res = await fetch(currentUrl, { headers, redirect: "manual" });
        if (res.status >= 300 && res.status < 400 && res.headers.get("location")) {
          const nextUrl = new URL(res.headers.get("location"), currentUrl).toString();
          await res.body?.cancel?.().catch(() => {});
          const sameOrigin = new URL(nextUrl).origin === new URL(currentUrl).origin;
          currentAuth = currentAuth && sameOrigin;
          currentUrl = nextUrl;
          continue;
        }
        response = res;
        break;
      }

      if (!response) {
        throw new Error(`Too many redirects fetching header for ${asset?.name}`);
      }
      if (response.status !== 206 && response.status !== 200) {
        await response.body?.cancel?.().catch(() => {});
        throw new Error(`HTTP ${response.status} fetching range header for ${asset?.name}`);
      }
      const headBuf = await readFirstBytes(response, BPATCH_HEADER_SIZE);
      return parseBpatchHeader(headBuf);
    } catch (err) {
      lastError = err;
      if (attempt < attempts) {
        await new Promise((r) => setTimeout(r, 800 * attempt));
      }
    }
  }
  throw lastError;
}

function normalizeDeltaMeta(entry) {
  if (!entry || typeof entry !== "object") return null;
  const format = String(entry.format || "").trim();
  const fromSha = String(entry.from_sha256 || "").trim().toLowerCase();
  const toSha = String(entry.to_sha256 || "").trim().toLowerCase();
  const sha256 = String(entry.sha256 || "").trim().toLowerCase();
  if (!VALID_DELTA_FORMATS.has(format)) return null;
  if (!SHA256_HEX_RE.test(fromSha) || !SHA256_HEX_RE.test(toSha)) return null;
  return {
    format,
    from_sha256: fromSha,
    to_sha256: toSha,
    ...(SHA256_HEX_RE.test(sha256) ? { sha256 } : {}),
    ...(typeof entry.kind === "number" ? { kind: entry.kind } : {}),
  };
}

export function loadDeltaManifests(manifestsPath) {
  const byName = new Map();
  if (!manifestsPath) return byName;
  const resolved = resolve(manifestsPath);
  if (!existsSync(resolved)) return byName;

  const files = [];
  const st = statSync(resolved);
  if (st.isFile()) {
    files.push(resolved);
  } else if (st.isDirectory()) {
    for (const entry of readdirSync(resolved)) {
      if (/^deltas-.*\.json$/i.test(entry)) {
        files.push(join(resolved, entry));
      }
    }
  }

  for (const filePath of files.sort()) {
    try {
      const parsed = JSON.parse(readFileSync(filePath, "utf8"));
      const items = Array.isArray(parsed) ? parsed : Array.isArray(parsed?.deltas) ? parsed.deltas : [];
      for (const item of items) {
        const name = String(item?.name || "").trim();
        if (!isDeltaAsset(name)) continue;
        const meta = normalizeDeltaMeta(item);
        if (meta) byName.set(name, meta);
      }
    } catch (err) {
      console.warn(`::warning title=update-feed::Failed to parse delta manifest ${filePath}: ${err?.message || err}`);
    }
  }
  return byName;
}

export function loadCachedFeedDeltas(feedPaths = [NIGHTLY_FEED_PATH, FEED_PATH]) {
  const byTag = new Map();
  for (const feedPath of feedPaths) {
    if (!feedPath || !existsSync(feedPath)) continue;
    try {
      const parsed = JSON.parse(readFileSync(feedPath, "utf8"));
      const releases = Array.isArray(parsed?.releases) ? parsed.releases : [];
      for (const rel of releases) {
        const tag = String(rel?.tag || "").trim();
        const deltas = Array.isArray(rel?.deltas) ? rel.deltas : [];
        if (!tag || deltas.length === 0) continue;
        let tagMap = byTag.get(tag);
        if (!tagMap) {
          tagMap = new Map();
          byTag.set(tag, tagMap);
        }
        for (const delta of deltas) {
          const name = String(delta?.name || "").trim();
          const sha256 = String(delta?.sha256 || "").trim().toLowerCase();
          if (!isDeltaAsset(name) || !SHA256_HEX_RE.test(sha256)) continue;
          const meta = normalizeDeltaMeta(delta);
          if (meta && !tagMap.has(name)) {
            tagMap.set(name, { ...meta, sha256 });
          }
        }
      }
    } catch {}
  }
  return byTag;
}

function headerKindMatchesTarget(kind, target) {
  if (typeof kind !== "number") return true;
  if (target.startsWith("macos-")) return kind === 2;
  return kind === 1;
}

export async function resolveDeltaMetadataForRelease(
  release,
  {
    repo = REPO,
    fallbackHashes = {},
    deltaManifestsDir = "",
    existingFeedPaths = [NIGHTLY_FEED_PATH, FEED_PATH],
    fetchHeader = fetchRemoteBpatchHeader,
  } = {},
) {
  const tag = String(release?.tag_name || "").trim();
  const version = versionFromTag(tag);
  const rawAssets = Array.isArray(release?.assets) ? release.assets : [];
  const deltaAssets = rawAssets.filter((a) => {
    if (!a?.name || !isDeltaAsset(a.name)) return false;
    const parsed = parseDeltaAssetName(a.name);
    if (!parsed) return false;
    if (version && (parsed.toVersion !== version || compareVersions(parsed.fromVersion, version) >= 0)) {
      return false;
    }
    return Number(a.size) > 0;
  });

  const resolved = new Map();
  if (deltaAssets.length === 0) return resolved;

  const localManifests = loadDeltaManifests(deltaManifestsDir);
  const cachedByTag = loadCachedFeedDeltas(existingFeedPaths);
  const cachedForTag = cachedByTag.get(tag) || new Map();

  const pendingRemote = [];
  for (const asset of deltaAssets) {
    const assetSha = extractSha256(asset, fallbackHashes);
    if (!assetSha) continue;

    // 1. 本地 --delta-manifests（发版时直接命中，0 额外请求）
    const localMeta = localManifests.get(asset.name);
    if (localMeta && (!localMeta.sha256 || localMeta.sha256 === assetSha)) {
      resolved.set(asset.name, localMeta);
      continue;
    }

    // 2. 现有 feed.json / nightly-feed.json 同 tag 同 name 同 sha256 缓存
    const cachedMeta = cachedForTag.get(asset.name);
    if (cachedMeta && cachedMeta.sha256 === assetSha) {
      resolved.set(asset.name, cachedMeta);
      continue;
    }

    // 3. 远端 HTTP Range: bytes=0-79 读取 BPATCH01 80 字节头
    pendingRemote.push(asset);
  }

  const concurrency = 4;
  let cursor = 0;
  const workers = Array.from({ length: Math.min(concurrency, pendingRemote.length) }, async () => {
    while (cursor < pendingRemote.length) {
      const asset = pendingRemote[cursor++];
      const parsedName = parseDeltaAssetName(asset.name);
      try {
        const header = await fetchHeader(asset, { repo });
        if (!headerKindMatchesTarget(header.kind, parsedName.target)) {
          console.warn(
            `::warning title=update-feed::Skipping ${asset.name}: BPATCH01 kind=${header.kind} mismatches target ${parsedName.target}`,
          );
          continue;
        }
        const meta = normalizeDeltaMeta(header);
        if (meta) {
          resolved.set(asset.name, meta);
        }
      } catch (err) {
        console.warn(
          `::warning title=update-feed::Failed to read BPATCH01 header for ${asset.name}: ${err?.message || err}`,
        );
      }
    }
  });
  await Promise.all(workers);

  return resolved;
}

function formatLatestAssets(rawAssets, fallbackHashes) {
  if (!Array.isArray(rawAssets)) return [];
  return rawAssets
    .filter((asset) => asset && ASSET_ORDER.has(asset.name))
    .map((asset) => ({
      name: asset.name,
      browser_download_url: String(asset.browser_download_url || ""),
      size: Number(asset.size) || 0,
      sha256: extractSha256(asset, fallbackHashes),
    }))
    .sort((a, b) => ASSET_ORDER.get(a.name) - ASSET_ORDER.get(b.name));
}

function formatLatestDeltas(release, { repo, version, tag, formattedAssets, fallbackHashes, deltaMeta }) {
  const rawAssets = Array.isArray(release?.assets) ? release.assets : [];
  if (rawAssets.length === 0 || !deltaMeta || deltaMeta.size === 0) return [];

  const fullSizeByAsset = new Map(
    (formattedAssets || []).map((a) => [a.name, Number(a.size) || 0]),
  );
  const out = [];
  for (const asset of rawAssets) {
    if (!asset?.name || !isDeltaAsset(asset.name)) continue;
    const parsed = parseDeltaAssetName(asset.name);
    if (!parsed) continue;
    if (parsed.toVersion !== version || compareVersions(parsed.fromVersion, version) >= 0) continue;

    const sha256 = extractSha256(asset, fallbackHashes);
    const size = Number(asset.size) || 0;
    if (!sha256 || size <= 0) continue;

    const fullSize = fullSizeByAsset.get(parsed.asset) || 0;
    const chunks = parsed.fromVersion === CHUNK_BASELINE;
    if (!chunks && fullSize > 0 && size >= fullSize) continue;

    const expectedUrl = `https://github.com/${repo}/releases/download/${tag}/${asset.name}`;
    const downloadUrl = String(asset.browser_download_url || "").trim() || expectedUrl;
    if (downloadUrl !== expectedUrl) continue;

    const meta = deltaMeta.get(asset.name);
    if (!meta || !VALID_DELTA_FORMATS.has(meta.format)) continue;
    if (chunks !== (meta.format === CHUNK_FORMAT)) continue;
    if (!SHA256_HEX_RE.test(meta.from_sha256) || !SHA256_HEX_RE.test(meta.to_sha256)) continue;
    if (!headerKindMatchesTarget(meta.kind, parsed.target)) continue;

    out.push({
      asset: parsed.asset,
      from_version: parsed.fromVersion,
      from_sha256: meta.from_sha256,
      to_sha256: meta.to_sha256,
      format: meta.format,
      name: asset.name,
      browser_download_url: downloadUrl,
      size,
      sha256,
    });
  }

  out.sort(
    (a, b) =>
      a.asset.localeCompare(b.asset)
      || compareVersions(b.from_version, a.from_version)
      || a.name.localeCompare(b.name),
  );
  return out;
}

function countTrustedAssets(release, fallbackHashes = {}, fallbackHashesTag = "") {
  const tag = String(release?.tag_name || "").trim();
  const hashes = !fallbackHashesTag || tag === fallbackHashesTag ? fallbackHashes : {};
  return formatLatestAssets(release?.assets, hashes).filter((a) => Boolean(a.sha256)).length;
}

function releasePreferenceScore(release, version, fallbackHashes = {}, fallbackHashesTag = "") {
  const trustedCount = countTrustedAssets(release, fallbackHashes, fallbackHashesTag);
  let score = trustedCount > 0 ? 100 + trustedCount * 10 : 0;
  if (release?.tag_name === `v${version}`) score += 1;
  return score;
}

function selectSortedReleases(
  rawReleases,
  { fallbackHashes = {}, fallbackHashesTag = "", includePrerelease = false } = {},
) {
  const byVersion = new Map();
  for (const release of rawReleases || []) {
    if (!release || release.draft || (!includePrerelease && release.prerelease)) continue;
    const version = versionFromTag(release.tag_name);
    if (!version || !/^\d+\.\d+\.\d+$/.test(version)) continue;
    const existing = byVersion.get(version);
    if (
      !existing
      || releasePreferenceScore(release, version, fallbackHashes, fallbackHashesTag)
        > releasePreferenceScore(existing, version, fallbackHashes, fallbackHashesTag)
    ) {
      byVersion.set(version, release);
    }
  }

  return Array.from(byVersion.entries())
    .sort(([a], [b]) => compareVersions(b, a));
}

// Work backwards from the verified patches of the head release. Every edge
// points to a newer version, so a single pass finds the cheapest complete
// route for every earlier build. Keep one edge per source, never an entire
// path per source. The changelog window is unrelated to patch availability.
function deltaHistory(sorted, latest, repo) {
  const limits = new Map(latest.assets.map((a) => [a.name, a.size]));
  const routes = new Map();
  for (const d of latest.deltas) {
    if (d.from_version === CHUNK_BASELINE) continue;
    routes.set(d.asset + "/" + d.from_version, { bytes: d.size });
  }
  for (const [version, release] of sorted.slice(1)) {
    if (release.tag_name !== "v" + version) continue;
    for (const a of release.assets || []) {
      const patch = parseDeltaAssetName(a.name);
      if (!patch || patch.toVersion !== version || patch.fromVersion === CHUNK_BASELINE ||
          compareVersions(patch.fromVersion, version) >= 0) continue;
      const next = routes.get(patch.asset + "/" + version);
      if (!next) continue;
      const size = Number(a.size);
      const sha256 = extractSha256(a);
      if (!sha256 || !Number.isSafeInteger(size) || size < BPATCH_HEADER_SIZE ||
          a.browser_download_url !== `https://github.com/${repo}/releases/download/v${version}/${a.name}`) continue;
      const key = patch.asset + "/" + patch.fromVersion;
      const bytes = next.bytes + size;
      const old = routes.get(key);
      // Always prefer a direct verified patch when one is available.
      if (bytes >= (limits.get(patch.asset) || 0) || (old && (!old.link || old.bytes <= bytes))) continue;
      routes.set(key, { bytes, link: { name: a.name, size, sha256 } });
    }
  }
  return Array.from(routes.values(), (r) => r.link).filter(Boolean);
}

export function buildFeedFromReleases(
  rawReleases,
  {
    repo = REPO,
    updatedAt = new Date().toISOString(),
    fallbackHashes = {},
    fallbackHashesTag = "",
    includePrerelease = false,
    deltaMetadataByTag = new Map(),
  } = {},
) {
  const sorted = selectSortedReleases(rawReleases, {
    fallbackHashes,
    fallbackHashesTag,
    includePrerelease,
  });

  const coveredPlatforms = new Set();
  const releases = sorted.slice(0, MAX_FEED_RELEASES).map(([version, release], index) => {
    const tag = String(release.tag_name || "").trim() || `v${version}`;
    const parsed = parseReleaseBody(release.body);
    const matchingFallbackHashes = !fallbackHashesTag || tag === fallbackHashesTag ? fallbackHashes : {};
    const formattedAssets = formatLatestAssets(release.assets, matchingFallbackHashes);
    let keptAssets = [];
    if (index === 0) {
      keptAssets = formattedAssets;
      for (const a of keptAssets) {
        if (a.sha256) coveredPlatforms.add(a.name);
      }
    } else if (coveredPlatforms.size < RELEASE_ASSETS.length) {
      keptAssets = formattedAssets.filter((a) => a.sha256 && !coveredPlatforms.has(a.name));
      for (const a of keptAssets) coveredPlatforms.add(a.name);
    }

    const deltas = index === 0
      ? formatLatestDeltas(release, {
          repo,
          version,
          tag,
          formattedAssets: keptAssets,
          fallbackHashes: matchingFallbackHashes,
          deltaMeta: deltaMetadataByTag.get(tag) || null,
        })
      : [];
    if (index === 0 && deltaMetadataByTag.has(tag)) {
      for (const asset of release.assets || []) {
        const patch = parseDeltaAssetName(asset?.name);
        if (patch?.fromVersion === CHUNK_BASELINE && patch.toVersion === version &&
            !deltas.some((delta) => delta.name === asset.name)) {
          throw new Error(`Refusing to drop indexed patch ${asset.name} from the update feed`);
        }
      }
    }

    const entry = {
      version,
      tag,
      published_at: String(release.published_at || release.created_at || ""),
      html_url: String(release.html_url || `https://github.com/${repo}/releases/tag/${encodeURIComponent(tag)}`),
      ...(includePrerelease
        ? {
            prerelease: Boolean(release.prerelease),
            channel: release.prerelease ? "nightly" : "stable",
          }
        : {}),
      zh: parsed.zh,
      en: parsed.en,
      assets: keptAssets,
      ...(deltas.length > 0 ? { deltas } : {}),
    };
    return entry;
  });

  const latest = releases[0] || null;
  if (latest?.deltas?.length) {
    const history = deltaHistory(sorted, latest, repo);
    if (history.length) latest.delta_history = history;
  }
  return {
    schema_version: 1,
    repo,
    updated_at: updatedAt,
    latest_version: latest?.version || "",
    latest_tag: latest?.tag || "",
    releases,
  };
}

export function formatFeedJson(feed) {
  return `${JSON.stringify(feed, null, 2)}\n`;
}

export function fetchGithubReleases(repo = REPO, { includePrerelease = false, preserveStableTop = false } = {}) {
  const byVersion = new Map();
  const history = [];
  const trimToTop = () => {
    if (byVersion.size <= MAX_FEED_RELEASES * 2) return;
    const allVersions = Array.from(byVersion.keys()).sort((a, b) => compareVersions(b, a));
    const keepSet = new Set(allVersions.slice(0, MAX_FEED_RELEASES));
    if (preserveStableTop) {
      let stableKept = 0;
      for (const ver of allVersions) {
        const rel = byVersion.get(ver);
        if (rel && !rel.prerelease) {
          keepSet.add(ver);
          stableKept += 1;
          if (stableKept >= MAX_FEED_RELEASES) break;
        }
      }
    }
    for (const [key, release] of byVersion) {
      if (keepSet.has(key)) continue;
      const assets = (release.assets || []).filter((a) => isDeltaAsset(a.name))
        .map(({ name, size, digest, browser_download_url }) => ({ name, size, digest, browser_download_url }));
      if (assets.length) history.push({ tag_name: release.tag_name, prerelease: release.prerelease, assets });
      byVersion.delete(key);
    }
  };
  for (let page = 1; ; page += 1) {
    const batch = fetchReleasePage(repo, page);
    if (batch.length === 0) break;
    for (const release of batch) {
      if (!release || release.draft || (!includePrerelease && release.prerelease)) continue;
      const version = versionFromTag(release.tag_name);
      if (!version || !/^\d+\.\d+\.\d+$/.test(version)) continue;
      const existing = byVersion.get(version);
      if (!existing || releasePreferenceScore(release, version) > releasePreferenceScore(existing, version)) {
        byVersion.set(version, release);
      }
    }
    trimToTop();
    if (batch.length < 100) break;
  }
  return [...byVersion.values(), ...history];
}

export function fetchGithubReleaseByTag(tag, repo = REPO) {
  const raw = gh(["api", `repos/${repo}/releases/tags/${encodeURIComponent(tag)}`]);
  return JSON.parse(raw);
}

export async function syncFeedFromGithub({
  repo = REPO,
  outPath = FEED_PATH,
  write = true,
  tagRelease = null,
  fallbackHashes = {},
  deltaManifestsDir = "",
  existingFeedPaths = [NIGHTLY_FEED_PATH, FEED_PATH],
  updatedAt = new Date().toISOString(),
  includePrerelease = false,
} = {}) {
  const targetPath = outPath === FEED_PATH && includePrerelease ? NIGHTLY_FEED_PATH : outPath;
  const releases = fetchGithubReleases(repo, { includePrerelease });
  if (tagRelease?.tag_name) {
    const merged = releases.filter((item) => item?.tag_name !== tagRelease.tag_name);
    merged.unshift(tagRelease);
    releases.splice(0, releases.length, ...merged);
  }
  const fallbackHashesTag = tagRelease?.tag_name || "";
  const sorted = selectSortedReleases(releases, { fallbackHashes, fallbackHashesTag, includePrerelease });
  const deltaMetadataByTag = new Map();
  if (sorted.length > 0) {
    const [, latestRelease] = sorted[0];
    const latestTag = String(latestRelease.tag_name || "").trim();
    const hashes = !fallbackHashesTag || latestTag === fallbackHashesTag ? fallbackHashes : {};
    const meta = await resolveDeltaMetadataForRelease(latestRelease, {
      repo,
      fallbackHashes: hashes,
      deltaManifestsDir,
      existingFeedPaths,
    });
    deltaMetadataByTag.set(latestTag, meta);
  }
  const feed = buildFeedFromReleases(releases, {
    repo,
    updatedAt,
    fallbackHashes,
    fallbackHashesTag,
    includePrerelease,
    deltaMetadataByTag,
  });
  const json = formatFeedJson(feed);
  if (write) {
    mkdirSync(dirname(targetPath), { recursive: true });
    writeFileSync(targetPath, json, "utf8");
  }
  return { feed, json };
}

export async function syncBothFeedsFromGithub({
  repo = REPO,
  stableOutPath = FEED_PATH,
  nightlyOutPath = NIGHTLY_FEED_PATH,
  write = true,
  tagRelease = null,
  fallbackHashes = {},
  deltaManifestsDir = "",
  existingFeedPaths = [NIGHTLY_FEED_PATH, FEED_PATH],
  updatedAt = new Date().toISOString(),
} = {}) {
  const releases = fetchGithubReleases(repo, { includePrerelease: true, preserveStableTop: true });
  if (tagRelease?.tag_name) {
    const merged = releases.filter((item) => item?.tag_name !== tagRelease.tag_name);
    merged.unshift(tagRelease);
    releases.splice(0, releases.length, ...merged);
  }
  const fallbackHashesTag = tagRelease?.tag_name || "";
  const deltaMetadataByTag = new Map();
  for (const includePrerelease of [false, true]) {
    const sorted = selectSortedReleases(releases, { fallbackHashes, fallbackHashesTag, includePrerelease });
    if (sorted.length === 0) continue;
    const [, latestRelease] = sorted[0];
    const latestTag = String(latestRelease.tag_name || "").trim();
    if (deltaMetadataByTag.has(latestTag)) continue;
    const hashes = !fallbackHashesTag || latestTag === fallbackHashesTag ? fallbackHashes : {};
    const meta = await resolveDeltaMetadataForRelease(latestRelease, {
      repo,
      fallbackHashes: hashes,
      deltaManifestsDir,
      existingFeedPaths,
    });
    deltaMetadataByTag.set(latestTag, meta);
  }

  const stableFeed = buildFeedFromReleases(releases, {
    repo,
    updatedAt,
    fallbackHashes,
    fallbackHashesTag,
    includePrerelease: false,
    deltaMetadataByTag,
  });
  const stableJson = formatFeedJson(stableFeed);
  const nightlyFeed = buildFeedFromReleases(releases, {
    repo,
    updatedAt,
    fallbackHashes,
    fallbackHashesTag,
    includePrerelease: true,
    deltaMetadataByTag,
  });
  const nightlyJson = formatFeedJson(nightlyFeed);
  if (write) {
    mkdirSync(dirname(stableOutPath), { recursive: true });
    writeFileSync(stableOutPath, stableJson, "utf8");
    mkdirSync(dirname(nightlyOutPath), { recursive: true });
    writeFileSync(nightlyOutPath, nightlyJson, "utf8");
  }
  return {
    stable: { feed: stableFeed, json: stableJson },
    nightly: { feed: nightlyFeed, json: nightlyJson },
  };
}

function readArgValue(args, flag) {
  const eq = args.find((a) => a.startsWith(`${flag}=`));
  if (eq) return eq.slice(flag.length + 1).trim();
  const idx = args.indexOf(flag);
  if (idx >= 0 && args[idx + 1]) return args[idx + 1].trim();
  return "";
}

const isMain =
  import.meta.main ??
  (Boolean(process.argv[1]) && resolve(process.argv[1]) === fileURLToPath(import.meta.url));

if (isMain) {
  const args = process.argv.slice(2);
  if (!args.includes("--sync-from-github")) {
    console.error(
      "Usage: node scripts/release/update-feed.mjs --sync-from-github [--channel stable|nightly|all] [--out <path>] [--delta-manifests <dir>]",
    );
    process.exit(1);
  }
  const outArg = readArgValue(args, "--out");
  const channel = (readArgValue(args, "--channel") || "all").toLowerCase();
  const deltaManifestsArg = readArgValue(args, "--delta-manifests");
  const deltaManifestsDir = deltaManifestsArg ? resolve(ROOT, deltaManifestsArg) : "";

  if (outArg) {
    const outPath = resolve(ROOT, outArg);
    const includePrerelease = channel === "nightly";
    const { feed } = await syncFeedFromGithub({ outPath, write: true, includePrerelease, deltaManifestsDir });
    if (!existsSync(outPath)) {
      throw new Error(`Failed to write feed file: ${outPath}`);
    }
    console.log(`Synced ${feed.releases.length} releases to ${outPath} (latest: ${feed.latest_tag || "none"})`);
  } else if (channel === "stable" || channel === "nightly") {
    const includePrerelease = channel === "nightly";
    const outPath = includePrerelease ? NIGHTLY_FEED_PATH : FEED_PATH;
    const { feed } = await syncFeedFromGithub({ outPath, write: true, includePrerelease, deltaManifestsDir });
    console.log(`Synced ${feed.releases.length} ${channel} releases to ${outPath} (latest: ${feed.latest_tag || "none"})`);
  } else {
    const { stable, nightly } = await syncBothFeedsFromGithub({ write: true, deltaManifestsDir });
    console.log(
      `Synced ${stable.feed.releases.length} stable (${stable.feed.latest_tag || "none"}) and ${nightly.feed.releases.length} nightly (${nightly.feed.latest_tag || "none"}) releases.`,
    );
  }
}
