#!/usr/bin/env bash
# The onboarding acceptance test, the machine form of docs/research/onboarding-audit.md: scripts/onboarding-smoke.sh
#
# In a fresh ubuntu:24.04 container with Docker (its own daemon: the container is privileged, as Docker in Docker
# needs), as a user with an empty home and no GPU, it walks the Quick start of a CPU evaluation Host and times each step
# against the budgets of docs/superpowers/specs/2026-12-14-install-onboarding-design.md ("Target first run"):
#
#   install.sh                                  nothing to vesta on PATH                    30 s
#   vesta init --yes --cpu, vesta serve        a running service and a vesta doctor ok     90 s
#   vesta try                                   the first answer (LFM3 1.7B, 1 GiB)         10 min
#   vesta connect other                         a Client configured, with its own key       30 s
#
# then sends the curl `vesta connect other` prints, with that key, and wants a completion back (its time is the model's,
# not a budget). It prints a "budget" line per step and fails when a step fails or goes over its budget. The container has no systemd,
# so init runs with --no-service and the script starts `vesta serve` the way the user service would.
#
# vesta comes from site/install.sh over a release: a snapshot of this tree built by scripts/release.sh (or the one in
# RELEASE_DIR, built for VESTA_TEST_TAG, default v0.0.0-snapshot), or with VESTA_VERSION=vX.Y.Z the published GitHub
# release. SMOKE_OUT names a directory to keep the logs in (serve, dockerd, the engine); IMAGE replaces ubuntu:24.04.
# Needs docker, and go and GNU tar for the snapshot. Pulls the image, Ubuntu's docker.io, the llama.cpp CPU image and 1
# GiB of weights: about five minutes on a 100 Mbit link. .github/workflows/onboarding-smoke.yml runs it nightly.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

image=${IMAGE:-ubuntu:24.04}
work=$(mktemp -d)
cleanup() { rm -rf "$work"; }
trap cleanup EXIT
out=${SMOKE_OUT:-$work/out}
mkdir -p "$out"
chmod 777 "$out"

base=
tag=${VESTA_VERSION:-}
if [ -z "$tag" ]; then
	tag=${VESTA_TEST_TAG:-v0.0.0-snapshot}
	release=${RELEASE_DIR:-}
	if [ -z "$release" ]; then
		release=$work/release
		echo "building the $tag release of this tree"
		scripts/release.sh "$tag" "$release" >/dev/null
	fi
	cp -R "$release" "$work/release-mount"
	base=file:///smoke/release
fi
cp site/install.sh "$work/install.sh"

# inside.sh runs as root in the container: it sets up the machine a newcomer brings (Docker, git, curl; untimed),
# then walks the Quick start as the user newbie.
cat >"$work/inside.sh" <<'INSIDE'
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq >/dev/null
apt-get install -y -qq --no-install-recommends docker.io git curl ca-certificates >/dev/null
# Docker in Docker on cgroup v2: move this container's processes out of its root cgroup so dockerd can delegate the
# controllers (what the docker:dind image's entrypoint does).
if [ -f /sys/fs/cgroup/cgroup.controllers ]; then
	mkdir -p /sys/fs/cgroup/init
	xargs -rn1 </sys/fs/cgroup/cgroup.procs >/sys/fs/cgroup/init/cgroup.procs 2>/dev/null || :
	sed -e 's/ / +/g' -e 's/^/+/' </sys/fs/cgroup/cgroup.controllers >/sys/fs/cgroup/cgroup.subtree_control
fi
dockerd >/smoke/out/dockerd.log 2>&1 &
for _ in $(seq 60); do docker info >/dev/null 2>&1 && break; sleep 1; done
docker info >/dev/null || { tail -n 20 /smoke/out/dockerd.log; exit 1; }
useradd -m -G docker -s /bin/bash newbie
runuser -u newbie -- env -i HOME=/home/newbie USER=newbie SHELL=/bin/bash PATH=/usr/local/bin:/usr/bin:/bin \
	VESTA_VERSION="$VESTA_VERSION" ${VESTA_BASE_URL:+VESTA_BASE_URL="$VESTA_BASE_URL"} bash /smoke/user.sh
INSIDE

# user.sh is the newcomer's walk, timed.
cat >"$work/user.sh" <<'USER'
set -euo pipefail
cd "$HOME"
over=0
budget() { # budget NAME SECONDS START
	local took=$(($(date +%s) - $3)) line
	if [ "$took" -le "$2" ]; then
		line="budget ok    $1: ${took} s of $2 s"
	else
		line="budget OVER  $1: ${took} s of $2 s"
		over=1
	fi
	echo "$line"
	echo "$line" >>/smoke/out/budgets
}
keep_logs() {
	cp -f "$HOME/serve.log" /smoke/out/serve.log 2>/dev/null || :
	cp -Rf "$HOME/.local/state/vesta/logs" /smoke/out/engine-logs 2>/dev/null || :
}
trap keep_logs EXIT
step() { printf '\n$ %s\n' "$*"; }

step 'curl -fsSL https://getvesta.app/install.sh | sh'
t=$(date +%s)
curl -fsSL file:///smoke/install.sh | sh
export PATH="$HOME/.local/bin:$PATH"
vesta version
budget "nothing to vesta on PATH" 30 "$t"

step 'vesta init --yes --cpu --no-service; vesta serve &'
t=$(date +%s)
vesta init --yes --cpu --no-service || echo "(vesta init exits non-zero before vesta serve runs; vesta doctor below decides)"
nohup vesta serve >"$HOME/serve.log" 2>&1 &
for _ in $(seq 30); do vesta ps >/dev/null 2>&1 && break; sleep 1; done
vesta doctor
budget "vesta to a running service and a healthy vesta doctor" 90 "$t"

step 'vesta try'
t=$(date +%s)
# A download the network cut is resumed by running it again, as a person would; the budget counts both runs.
vesta try || { echo "vesta try failed; once more, as a person would after a network error"; vesta try; }
budget "service to the first answer (vesta try)" 600 "$t"

step 'vesta connect other'
t=$(date +%s)
connect=$(vesta connect other)
echo "$connect"
budget "first answer to a Client configured (vesta connect other)" 30 "$t"

step 'the curl vesta connect other printed'
request=$(sed -n 's/^ *curl: *//p' <<<"$connect")
[ -n "$request" ] || { echo "vesta connect other printed no curl"; exit 1; }
t=$(date +%s)
reply=$(bash -c "$request -fsS --max-time 300")
echo "$reply"
grep -q '"choices"' <<<"$reply" || { echo "the curl got no completion"; exit 1; }
echo "answered in $(($(date +%s) - t)) s"

exit "$over"
USER

docker pull -q "$image" >/dev/null
echo "walking the Quick start in $image (Docker in Docker, no GPU)"
status=0
docker run --rm --privileged -v /var/lib/docker \
	-v "$work/inside.sh:/smoke/inside.sh:ro" -v "$work/user.sh:/smoke/user.sh:ro" -v "$work/install.sh:/smoke/install.sh:ro" \
	${base:+-v "$work/release-mount:/smoke/release:ro"} -v "$out:/smoke/out" \
	-e VESTA_VERSION="$tag" ${base:+-e VESTA_BASE_URL="$base"} \
	"$image" bash /smoke/inside.sh || status=$?

echo
[ ! -f "$out/budgets" ] || cat "$out/budgets"
if [ "$status" -ne 0 ]; then
	echo "onboarding smoke: FAILED (exit $status); logs in ${SMOKE_OUT:-the container, gone: set SMOKE_OUT to keep them}"
	[ -f "$out/serve.log" ] && { echo "--- vesta serve, last lines"; tail -n 30 "$out/serve.log"; }
	exit 1
fi
echo "onboarding smoke: green, every budget met"
