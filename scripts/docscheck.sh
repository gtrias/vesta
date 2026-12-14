#!/usr/bin/env bash
# The docs gate: the generator's tests, the guard that cmd/vesta's commands are all in the CLI reference, and a full
# build of the docs site (which checks every internal link and that no page names a real Host or the private repo).
# Needs node 22 or later and, the first time, network for npm. Does not publish anything.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

step() {
	printf '\n==> %s\n' "$*"
	"$@"
}

cd docs-site
[ -d node_modules ] || step npm ci
step npm test
step npm run build
cd ..
step go test ./cmd/vesta -run 'CLIReference|AgentSkill|Readme'

printf '\ndocscheck: all green\n'
