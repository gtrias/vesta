#!/usr/bin/env bash
# The gate: everything that must be green before a branch merges into main. Runs from any directory, stops at the first
# red step. Needs go and node, and network the first time staticcheck is fetched into the module cache. Does not run the browser check (scripts/uicheck.sh; see AGENTS.md).
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

step() {
	printf '\n==> %s\n' "$*"
	"$@"
}

gofmt_clean() {
	local files
	files=$(gofmt -l cmd internal)
	[ -z "$files" ] || { printf 'gofmt needed:\n%s\n' "$files"; return 1; }
}

# Pinned: staticcheck 2024.1 (v0.7.0) cannot read the export data of newer Go toolchains, so bump it with Go.
staticcheck() { go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 "$@"; }

# No tracked file over 1 MiB outside site/: a built binary or a database must never reach history. A tracked file that
# is deleted in the work tree has no size: stat fails on it, which xargs would turn into exit 123 and pipefail into a
# silent stop, so the stat step tolerates missing paths (and grep -v its empty selection).
no_large_files() {
	local big
	big=$(git ls-files -z | { grep -zv '^site/' || true; } | { xargs -0 -r stat -c '%s %n' -- 2>/dev/null || true; } | awk '$1 > 1048576 {print $2}')
	[ -z "$big" ] || { printf 'tracked files over 1 MiB:\n%s\n' "$big"; return 1; }
}

# No merge conflict markers in tracked source: JS assets are not compiled, so a leftover marker would only show in a
# browser.
no_conflict_markers() {
	local hits
	hits=$(git grep -nE '^(<<<<<<<|>>>>>>>) ' -- cmd internal scripts ':!*.md' || true)
	[ -z "$hits" ] || { printf 'conflict markers:\n%s\n' "$hits"; return 1; }
}

# The logo's copies match brand/, their source (DESIGN.md, section 7).
brand_copies() {
	local f bad=0
	for f in brand/*.svg; do cmp -s "$f" "site/assets/brand/$(basename "$f")" || { echo "site/assets/brand/$(basename "$f") differs from $f"; bad=1; }; done
	cmp -s brand/favicon.svg docs-site/public/favicon.svg || { echo "docs-site/public/favicon.svg differs from brand/favicon.svg"; bad=1; }
	cmp -s brand/favicon.svg internal/ui/assets/favicon.svg || { echo "internal/ui/assets/favicon.svg differs from brand/favicon.svg"; bad=1; }
	node scripts/logocheck.mjs || bad=1
	return $bad
}

step no_large_files
step no_conflict_markers
step brand_copies
step gofmt_clean
step go vet ./...
step staticcheck ./...
step go test ./...
# Only internal/ui/devserver carries the uidev tag.
step go vet -tags uidev ./internal/ui/devserver/...
step staticcheck -tags uidev ./internal/ui/devserver/...
step go test -tags uidev ./internal/ui/devserver/...
# The packages where goroutines meet: the race detector on every gate.
step go test -race ./internal/deploy/... ./internal/endpoint/... ./internal/telemetry/... ./internal/peerapi/... ./internal/control/...
step node --test internal/ui/jstest/*.test.mjs
step node --test internal/clients/jstest/*.test.mts

printf '\ncheck: all green\n'
