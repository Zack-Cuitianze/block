# Web Block fork — custom builds and updates

This repository is a fork of [eachann1024/block](https://github.com/eachann1024/block) that carries the
custom **Web Block** feature (live web pages rendered inside a note) on top of upstream stable `v1.0.1644`.

Upstream releases replace the whole `/Applications/Block.app` bundle, so a locally patched build cannot
survive official updates. This fork solves that by becoming its own update channel: the app's updater is
pointed at this fork, and every push to `main` publishes a new build + `updates/feed.json` here.

## What is different from upstream

- **Web Block** (rebased onto `v1.0.1644`): `internal/editor/webblock*.go`, `internal/app/webblock*.go`,
  `internal/modals/webblock.go`, `assets/icons/globe.line.svg`, plus small hooks in `ops.go`, `state.go`,
  `view.go`, `workspace.go`, `settings.go`, `dialogs.go`, `ui/modal.go`, `icons/icons.go`.
- **Update source** → `Zack-Cuitianze/block`:
  - `internal/updater/sources.go`: `PublicRepo`, `PublicReleasesWebURL`.
  - `internal/modals/settings.go`, `internal/modals/dialogs.go`: GitHub links.
  - `internal/ai/web_search.go`: wiki user-agent URL.
  - `scripts/release/select-release.mjs`: default `REPO`.
  - `updates/feed.json`, `updates/nightly-feed.json`: fork feeds; the release workflow fills `feed.json`
    from fork Releases.
- **Release pipeline**: upstream workflows are removed (they would try to release upstream versions and
  assets from this fork). `.github/workflows/webblock-release.yml` builds a macOS arm64 DMG, creates a
  GitHub release `vX.Y.Z`, regenerates `updates/feed.json` and commits it back to `main`.
- `internal/editor/webblock_helper_test.go`, `internal/modals/webblock_helper_test.go`: local test
  helpers replacing upstream test utilities that were deleted before `v1.0.1490`.
- Web Block remains a core integration rather than a plugin: upstream's plugin API has no way to render a
  live web page inline in a note. See [the plugin API assessment](WEBLOCK-PLUGIN.md) for the current boundary.

## How updates work

1. Installed app asks `https://raw.githubusercontent.com/Zack-Cuitianze/block/main/updates/feed.json`
   (then the GitHub API `repos/Zack-Cuitianze/block/releases`).
2. Trust checks (`IsTrustedReleaseAsset`, redirect checks, asset allowlist) all derive from
   `PublicRepo = "Zack-Cuitianze/block"`. Upstream feeds/assets are therefore rejected, and the upstream
   edge mirror fails signature validation (`doc.Repo != PublicRepo`) so auto mode falls back to GitHub.
3. The release workflow runs on every push to `main` (or manually via **Actions → Web Block Release →
   Run workflow**):
   - `scripts/release/webblock-version.mjs` picks `max(upstream feed, our feed, git tags, our releases)`
     + patch (first release: `1.0.1491`).
   - `BLOCK_RELEASE_VERSION=<version> node scripts/release/package-release.mjs` builds
     `dist/release/block-macos-arm64.dmg` (ad-hoc signed, same as upstream local builds).
   - `gh release create v<version> …` publishes the DMG.
   - `node scripts/release/update-feed.mjs --sync-from-github --channel stable` rewrites
   `updates/feed.json` from fork releases; the bot commits it (feed paths are in
     `paths-ignore`, so the feed commit does not start another release run).
4. Installed fork builds download the new DMG from the fork release, verify its SHA-256 and then use the
   normal updater flow (restart / quit auto-install).

### Notes from the first update test

- `raw.githubusercontent.com` caches the feed for a few minutes: right after pushing a feed commit a
  running app may still see the previous `latest_version`. Re-check after ~5 minutes or relaunch.
- The upstream edge mirror is probed and rejected (`doc.Repo != PublicRepo` → "expired or invalid mirror
  feed"); auto mode then uses the GitHub channel (raw feed / GitHub API). This is expected and harmless.
- A download over GitHub's API endpoint can occasionally fail mid-stream (`stream error … PROTOCOL_ERROR`).
  The updater retries on its next check; in the first run the second attempt succeeded in 7 s.
- When a release is prepared, the updater arms an exit watcher (`prepare.watcher_armed`). Quitting the app
  normally then silently swaps `/Applications/Block.app` and does **not** relaunch it
  (`updater-install.log`: `silent exit update to v1.0.1494 succeeded`); start Block again to use the new
  version. The stage directory `/Applications/.block-update-*` is removed after a successful swap.

## Releases published so far

| Tag | Notes |
| --- | --- |
| v1.0.1491 | First fork release: Web Block rebased onto upstream v1.0.1490. |
| v1.0.1492 | Same feature set (update-flow experiment). |
| v1.0.1493 | Fixes a startup panic (`assignment to entry in nil map` in `webViewFor`) when the app restores a full-screen window: `ForgetWebViews` nils the per-webblock maps and `webViewFor` now re-initialises `webAsked` before writing. Regression test: `internal/editor/webblock_state_regression_test.go`. |
| v1.0.1494 | Update-flow test build (installed on 2026-12-23; 1.0.1493 found it via the fork feed, downloaded, verified, armed the watcher, auto-installed on quit and restarted as 1.0.1494). |
| v1.0.1600 | Web Block ported onto upstream stable v1.0.1599 (including the rewritten editor, workspace, and settings code); full Go test suite passing. |
| v1.0.1645 | Web Block ported onto upstream stable v1.0.1644; adopts the upstream ICO decoder and new workspace/plugin hook signatures; full Go test suite passing. |

Verified on 2026-12-23: `running_version=1.0.1494`, `check.summary current=1.0.1494 latest=1.0.1494
has_newer=false aggregated_versions=1 channel=github`; app-updates cache pruned.

## Releasing when GitHub macOS runners are unavailable

The `Web Block Release` workflow is the normal path, but during the first run GitHub's hosted macOS
runners stayed queued ("The job was not acquired by Runner … capacity constraints"). The same steps can
be done locally:

```bash
export PATH="$PWD/../toolchain/go/bin:$PATH"
export GOROOT="$(go env GOROOT)"
export GOPATH="$PWD/../block/.gopath" GOCACHE="$PWD/../block/.gocache"
export GOPROXY="file://$GOPATH/pkg/mod/cache/download" GOSUMDB=off CGO_ENABLED=0
export BLOCK_RELEASE_VERSION=1.0.1495 BLOCK_RELEASE_CHANNEL=stable BLOCK_ARCHES=arm64
export BLOCK_DMGBUILD_VENV=/tmp/dmgtest2-venv   # venv with dmgbuild==1.6.5
node scripts/release/package-release.mjs          # → dist/release/block-macos-arm64.dmg

GH_TOKEN="$(gh auth token)" gh release create v1.0.1495 dist/release/block-macos-arm64.dmg \
  --repo Zack-Cuitianze/block --title "Block Web Block v1.0.1495" --notes-file notes.md
git checkout -- package.json mygo.json             # package-release synced versions for the build
GH_REPO=Zack-Cuitianze/block GH_TOKEN="$(gh auth token)" \
  node scripts/release/update-feed.mjs --sync-from-github --channel stable
git add updates/feed.json && git commit -m "chore(release): sync update feed for v1.0.1495"
git push fork rebuild-webblock:main
```

If `github.com` DNS is flaky, pin the endpoint in this repository:
`git config http.curloptResolve 'github.com:443:20.205.243.166'` (and use `curl -6` for `api.github.com`).

## Pulling upstream stable into this fork

```bash
git remote add upstream https://github.com/eachann1024/block.git   # once
git fetch upstream v<new-version> --depth 1
git switch -c sync/upstream-v<new-version> upstream/v<new-version>  # or rebase webblock commits
# rebase our webblock stack onto the new tag, resolve conflicts, run go build + go test
git push origin main
```

After syncing, keep the fork-only files listed above (update source, workflows, empty-feed handling is
not needed once `feed.json` is regenerated). Pushing to `main` triggers a new fork release with the next
version. The release workflow's `webblock-version.mjs` reads upstream's latest stable feed, so version
numbers always stay ahead of upstream.

## Local development

```bash
export PATH="$PWD/../toolchain/go/bin:$PATH"      # or any Go >= go.mod's version
export GOROOT="$(go env GOROOT)"                  # build-web.go needs $GOROOT/lib/wasm/wasm_exec.js
export GOPATH="$PWD/../block/.gopath" GOCACHE="$PWD/../block/.gocache"
export GOPROXY="file://$GOPATH/pkg/mod/cache/download" GOSUMDB=off GOFLAGS=-mod=readonly
go build ./... && go test ./internal/editor ./internal/app ./internal/modals

# build an app bundle (ad-hoc signed) without installing:
node scripts/build-app.mjs --no-install --profile fast
```

## Origin / backup

- Original workspace repo `../block` is untouched (branch `rebuild-webblock` at `60780172`, plus
  `backup/webblock-20261222` and `../backups/webblock-20261222/`).
- Rebased tree lives here (`block-rebased`), on `rebuild-webblock` (becomes `main` on the fork).
