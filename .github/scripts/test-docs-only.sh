#!/usr/bin/env bash
# Tests docs-only.sh. Run it from the root of a checkout, as docs-only.sh searches the Go tests.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
failed=0

# expect <want> <file>...: feeds the files to docs-only.sh, one per line, and checks its answer.
expect() {
  local want=$1
  shift
  local got
  got=$(if [ $# -gt 0 ]; then printf '%s\n' "$@"; fi | "$here/docs-only.sh")
  if [ "$got" != "$want" ]; then
    echo "FAIL: want $want, got $got, for: $*" >&2
    failed=1
  fi
}

expect true docs/faq.md
expect true docs/faq.md CONTRIBUTING.md
# pkg/commands/setup/docs_test.go reads README.md, so a README change runs the Go tests.
expect false README.md
expect true zensical.toml .github/requirements/docs.txt .github/scripts/docs-index.py
expect true .github/workflows/docs.yml .github/ISSUE_TEMPLATE/bug_report.yml
expect false docs/installation.md
# pkg/backup/photos_test.go reads docs/backup.md for the statement that copies photos again.
expect false docs/backup.md
expect false docs/zz/zz.go
expect false docs/zz/zz.c
expect false docs/go.mod
expect false docs/faq.md docs/zz/zz.h
expect false pkg/commands/setup/notes.md
expect false cmd/whatsapp-mcp-backup/README.md
expect false internal/testdata/golden.md
expect false launchd/notes.md
expect false pkg/draft/ax/notes.md
expect true pkg/README.md
expect false .github/ISSUE_TEMPLATE/script.sh
expect false docs/faq.md go.mod
expect false main.go
expect false .goreleaser.yml
expect false .github/workflows/ci.yml
expect false .github/workflows/changes.yml
expect false .github/scripts/docs-only.sh
expect false

if [ "$failed" -ne 0 ]; then
  exit 1
fi
echo "docs-only.sh: all cases pass"
