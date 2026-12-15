import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

// 唯一名单：GitHub Release 必须包含这 5 个全量安装包，且只允许额外附带符合精确命名规范的 .bpatch 增量补丁。
// Required GitHub Release assets are these 5 installers; only allowlisted .bpatch delta patches may accompany them.
export const INSTALLERS = [
  "block-macos-arm64.dmg",
  "block-macos-x64.dmg",
  "block-windows-x64-setup.exe",
  "block-linux-x64.deb",
  "block-linux-x64.AppImage",
];

export const RELEASE_ASSETS = [...INSTALLERS];

// Reserved source for an indexed .bpatch usable from any installation.
export const CHUNK_BASELINE = "0.0.0";
export const CHUNK_FORMAT = "bpatch-chunks-v1";

export const DELTA_TARGET_ASSETS = {
  "macos-arm64": "block-macos-arm64.dmg",
  "macos-x64": "block-macos-x64.dmg",
  "windows-x64": "block-windows-x64-setup.exe",
  "linux-x64": "block-linux-x64.AppImage",
};

export const DELTA_ASSET_RE =
  /^block-(macos-arm64|macos-x64|windows-x64|linux-x64)-delta-(\d+\.\d+\.\d+)-to-(\d+\.\d+\.\d+)\.bpatch$/;

export function parseDeltaAssetName(name) {
  if (typeof name !== "string") return null;
  const match = DELTA_ASSET_RE.exec(name);
  if (!match) return null;
  const [, target, fromVersion, toVersion] = match;
  const asset = DELTA_TARGET_ASSETS[target];
  if (!asset) return null;
  return { target, asset, fromVersion, toVersion };
}

export function isDeltaAsset(name) {
  return parseDeltaAssetName(name) !== null;
}

export function isAllowedReleaseAsset(name) {
  return RELEASE_ASSETS.includes(name) || isDeltaAsset(name);
}

export function deltaAssetName({ target, fromVersion, toVersion }) {
  const name = `block-${target}-delta-${fromVersion}-to-${toVersion}.bpatch`;
  if (!parseDeltaAssetName(name)) {
    throw new Error(`Invalid delta asset name: ${name}`);
  }
  return name;
}

export function assertReleaseAsset(name) {
  if (!isAllowedReleaseAsset(name)) {
    throw new Error(`Refusing to upload ${name}; it is not on the release allowlist`);
  }
}

function archLabel(arch) {
  if (arch === "arm64" || arch === "aarch64") return "arm64";
  if (arch === "x64" || arch === "x86_64" || arch === "amd64") return "x64";
  throw new Error(`unsupported arch ${arch}`);
}

const KIND = {
  dmg: (name) => name.endsWith(".dmg"),
  exe: (name) => name.endsWith("-setup.exe"),
  AppImage: (name) => name.endsWith(".AppImage"),
  deb: (name) => name.endsWith(".deb"),
};

export function installerFor({ platform, arch, kind }) {
  if (platform !== "macos" && platform !== "windows" && platform !== "linux") {
    throw new Error(`unsupported platform ${platform}`);
  }
  const pred = KIND[kind];
  if (!pred) throw new Error(`unsupported kind ${kind}`);
  const prefix = `block-${platform}-${archLabel(arch)}`;
  const found = INSTALLERS.filter((name) => (name.startsWith(`${prefix}.`) || name.startsWith(`${prefix}-`)) && pred(name));
  if (found.length !== 1) throw new Error(`allowlist does not name one ${platform} ${arch} ${kind} installer`);
  return found[0];
}

const isMain =
  import.meta.main ??
  (Boolean(process.argv[1]) && resolve(process.argv[1]) === fileURLToPath(import.meta.url));

if (isMain) {
  process.stdout.write(`${installerFor({ platform: process.argv[2], arch: process.argv[3], kind: process.argv[4] })}\n`);
}
