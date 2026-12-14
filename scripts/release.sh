#!/usr/bin/env bash
# Builds the release archives and their checksums: scripts/release.sh TAG [OUTDIR]
#
# For each of linux/amd64, linux/arm64 and darwin/arm64 it writes OUTDIR/vesta_<version>_<os>_<arch>.tar.gz (the
# binary `vesta` and LICENSE; <version> is TAG without its v) and OUTDIR/checksums.txt (sha256sum format, which
# site/install.sh checks). OUTDIR defaults to dist/. The binary reports TAG and the commit (`vesta version`).
# TAG need not be a git tag: `scripts/release.sh v0.0.0-snapshot /tmp/out` is a dry run of the release, and what
# scripts/installtest.sh installs. .github/workflows/release.yml runs it on a tag and publishes OUTDIR.
# Needs go and GNU tar. The sqlite driver is pure Go, so CGO is off and nothing but go is needed to cross-build.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

[ $# -ge 1 ] && [ $# -le 2 ] || { echo "usage: scripts/release.sh TAG [OUTDIR]" >&2; exit 2; }
tag=$1
out=${2:-dist}
case $tag in
v[0-9]*) ;;
*) echo "release: TAG must look like v0.1.0, got $tag" >&2; exit 2 ;;
esac
version=${tag#v}
commit=$(git rev-parse HEAD)
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
	commit+=+dirty
fi
# Archives of one commit are byte-identical when built twice: file times are the commit's.
epoch=$(git log -1 --format=%ct)

rm -rf "$out"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

for target in linux/amd64 linux/arm64 darwin/arm64; do
	os=${target%/*}
	arch=${target#*/}
	name=vesta_${version}_${os}_${arch}
	mkdir -p "$stage/$name"
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
		-ldflags "-s -w -X main.Version=$tag -X main.Commit=$commit" -o "$stage/$name/vesta" ./cmd/vesta
	cp LICENSE "$stage/$name/LICENSE"
	# The archive holds vesta and LICENSE at its top level, so the installer extracts exactly the file it wants.
	tar -C "$stage/$name" --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" \
		-czf "$out/$name.tar.gz" vesta LICENSE
	echo "built $out/$name.tar.gz"
done

(cd "$out" && sha256sum -- *.tar.gz >checksums.txt)
echo "wrote $out/checksums.txt"
