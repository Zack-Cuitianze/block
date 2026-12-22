# Web Block fork — custom builds and updates

This repository is a fork of [eachann1024/block](https://github.com/eachann1024/block) that carries the
custom **Web Block** feature (live web pages rendered inside a note) on top of upstream `v1.0.1490`.

Upstream releases replace the whole `/Applications/Block.app` bundle, so a locally patched build cannot
survive official updates. This fork solves that by becoming its own update channel: the app's updater is
pointed at this fork, and every push to `main` publishes a new build + `updates/feed.json` here.

## What is different from upstream

- **Web Block** (rebased onto `v1.0.1490`): `internal/editor/webblock*.go`, `internal/app/webblock*.go`,
  `internal/modals/webblock.go`, `assets/icons/globe.line.svg`, plus small hooks in `ops.go`, `state.go`,
  `view.go`, `workspace.go`, `settings.go`, `dialogs.go`, `ui/modal.go`, `icons/icons.go`.
- **Update source** → `Zack-Cuitianze/block`:
  - `internal/updater/sources.go`: `PublicRepo`, `PublicReleasesWebURL`.
  - `internal/modals/settings.go`, `internal/modals/dialogs.go`: GitHub links.
  - `internal/ai/web_search.go`: wiki user-agent URL.
  - `scripts/release/select-release.mjs`: default `REPO`.
  - `updates/feed.json`, `updates/nightly-feed.json`: replaced with an empty fork feed; the release
    workflow fills `feed.json` from fork Releases.
- **Release pipeline**: upstream workflows are removed (they would try to release upstream versions and
  assets from this fork). `.github/workflows/webblock-release.yml` builds a macOS arm64 DMG, creates a
  GitHub release `vX.Y.Z`, regenerates `updates/feed.json` and commits it back to `main`.
- `go.mod`: three already-used modules moved from `// indirect` to direct (`-mod=readonly` build fix).
- `internal/editor/webblock_helper_test.go`, `internal/modals/webblock_helper_test.go`: local test
  helpers replacing upstream test utilities that were deleted before `v1.0.1490`.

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
