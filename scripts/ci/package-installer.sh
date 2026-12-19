#!/usr/bin/env bash
# Run only the packaging tools needed by this worker. Keep apt's signed indexes
# and archive verification. No cached deb files are installed as root.
set -euo pipefail

target=$1
install_tool() {
  local command_name=$1 package=$2
  command -v "$command_name" >/dev/null && return 0
  local opts=(-o Dir::Etc::sourcelist=sources.list.d/ubuntu.sources -o Dir::Etc::sourceparts=- -o Acquire::Retries=2)
  if ! sudo apt-get "${opts[@]}" install -y -qq --no-install-recommends "$package"; then
    sudo apt-get "${opts[@]}" update -qq -o APT::Get::List-Cleanup=0
    sudo apt-get "${opts[@]}" install -y -qq --no-install-recommends "$package"
  fi
}

fetch_appimagetool() {
  local tool="$RUNNER_TEMP/appimagetool"
  local sha=ed4ce84f0d9caff66f50bcca6ff6f35aae54ce8135408b3fa33abfc3cb384eb0
  curl -fsSL --retry 3 -o "$tool" https://github.com/AppImage/appimagetool/releases/download/1.9.1/appimagetool-x86_64.AppImage
  echo "$sha  $tool" | sha256sum -c -
  chmod +x "$tool"
}

case "$target" in
  linux)
    install_tool patchelf patchelf & apt_pid=$!
    fetch_appimagetool & app_pid=$!
    ;;
  windows)
    install_tool makensis nsis & apt_pid=$!
    ;;
  *) exit 2 ;;
esac

# Release CI has verified the shared pair. Standalone packaging still builds
# it in parallel with the native editor, before collab embeds the files.
GOOS="$target" GOARCH=amd64 go build -trimpath ./internal/editor & editor_pid=$!
if [[ ${GITHUB_ACTIONS:-} != true || ${BLOCK_RELEASE_WEB_READY:-} != 1 ]]; then
  go run ./scripts/build-web.go
fi
wait "$editor_pid"
node scripts/release/go-release.mjs "$target" amd64
wait "$apt_pid"
export BLOCK_REUSE_BINARY=1
if [[ "$target" == linux ]]; then
  wait "$app_pid"
  export APPIMAGETOOL="$RUNNER_TEMP/appimagetool" APPIMAGE_ARCH=x86_64
  node scripts/release/package-linux.mjs & image_pid=$!
  node scripts/release/package-native.mjs & deb_pid=$!
  wait "$image_pid"
  wait "$deb_pid"
else
  node scripts/release/package-windows.mjs & installer_pid=$!
  if [[ ${VERIFY_WINDOWS:-no} == yes ]]; then
    GOOS=windows GOARCH=amd64 go build -trimpath -o "$RUNNER_TEMP/setup-verify/mygo-automation.exe" github.com/egoist/mygo/plugins/automation/cmd/mygo-automation
  fi
  wait "$installer_pid"
fi
