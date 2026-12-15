#!/usr/bin/env bash
set -euo pipefail
CGO_ENABLED=0 go vet ./... "$@"
python3 scripts/lint_design.py
python3 scripts/lint_plugin_ids.py
if command -v bun >/dev/null 2>&1; then
  bun scripts/sync_plugin_docs.mjs --check
  bun scripts/check-file-associations.mjs
else
  node scripts/sync_plugin_docs.mjs --check
  node scripts/check-file-associations.mjs
fi

echo "==> 快速核对 CI 性能场景中的行为约定"
CGO_ENABLED=0 go run -tags blockperf ./scripts/ci/perf.go -quick
