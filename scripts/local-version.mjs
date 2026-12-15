import { execFileSync } from "node:child_process";

export function committedVersion(root, ref = "HEAD") {
  const version = execFileSync("git", [
    "log", "-1", "--first-parent", "--grep=^Block-Version: ",
    "--format=%(trailers:key=Block-Version,valueonly)", ref,
  ], { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
  return /^\d+\.\d+\.\d+$/.test(version) ? version : null;
}

export function resolveLocalBuildVersion(root, baseVersion) {
  // A ship archive has no .git. CI receives the selected release via its manifests.
  if (process.env.BLOCK_SHIP_VERSION) return process.env.BLOCK_SHIP_VERSION;
  if (process.env.CI || process.env.GITHUB_ACTIONS) return baseVersion;
  try {
    const version = committedVersion(root);
    if (version && version.localeCompare(baseVersion, "en", { numeric: true }) > 0) return version;
  } catch {
    // Source archives can also be built outside a checkout.
  }
  return baseVersion;
}
