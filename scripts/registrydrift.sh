#!/bin/sh
# Registry format drift (ADR 0016, docs/research/registry-strategy.md section 1): clones the Registry's HEAD (or uses
# the checkout in REGISTRY), loads it with cookbook.Load, regenerates the render golden with lab.py (testdata/render/
# gen.sh, ALL=1) and fails on a load error, a render mismatch or a top-level key of a launch, recipe or card that Vesta
# neither reads nor lists in internal/cookbook/testdata/registry-ignored-keys.json. Runs daily in
# .github/workflows/registry-drift.yml.
#
#   scripts/registrydrift.sh                          # clone sybil-solutions/local-ai-registry
#   REGISTRY=~/.local/share/vesta/registry scripts/registrydrift.sh
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
reg=${REGISTRY:-}
if [ -z "$reg" ]; then
	git clone --quiet --depth 1 https://github.com/sybil-solutions/local-ai-registry "$tmp/registry"
	reg=$tmp/registry
fi
echo "registry at $(git -C "$reg" rev-parse --short HEAD)"
ALL=1 OUT="$tmp/render" "$root/internal/cookbook/testdata/render/gen.sh" "$reg"
cd "$root"
VESTA_DRIFT_REGISTRY="$reg/registry" VESTA_DRIFT_RENDER="$tmp/render" \
	go test ./internal/cookbook -run 'TestRegistryDrift|TestUnknownKeys' -count=1 -v
