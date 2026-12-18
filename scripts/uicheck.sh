#!/usr/bin/env bash
# The UI gate in one command: builds the dev server (internal/ui/devserver, tag uidev) into a temporary directory,
# starts it, waits for its pairing URL, runs internal/ui/devserver/check.mjs against it and stops the server on exit.
# Exit status is check.mjs's: 0 green, 1 a check failed, 2 bad usage; 3 means this script could not set up.
#
#   scripts/uicheck.sh [ADDR|PORT]
#
# ADDR is the dev server's -addr (127.0.0.1:PORT; a bare PORT means that host). Without one, the first port from 18600
# in steps of 150 whose own range (PORT..PORT+149, where the fake engines listen) is free. More dev servers run for
# the extra passes of check.mjs: -fixture mac at PORT+30, -fixture empty at PORT+50, -fixture nogpu at PORT+60, -fixture
# single at PORT+70, -fixture single -gpu unusable at PORT+90 and -fixture single -berth down at PORT+110 and -fixture single -foreign at PORT+130. 18300 stays the default of
# a hand-started dev server, 7700 and 18200 are the real vesta's: never pass them.
# Environment: PW_CORE (playwright-core's index.mjs) and CHROME (a Chromium binary) default to /tmp/uicheck's
# playwright-core (installed into ~/.cache/vesta-uicheck when missing) and the newest ~/.cache/ms-playwright/chromium-*;
# UI_OUT is the screenshot directory (default /tmp/vesta-ui). The run takes about 40 s.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

die() { echo "uicheck: $*" >&2; exit 3; }

port_range_free() {
	local p=$1 used
	used=$(ss -Hltn | awk '{n=split($4, a, ":"); print a[n]}')
	for ((q = p; q <= p + 149; q++)); do
		grep -qx "$q" <<<"$used" && return 1
	done
	return 0
}

addr=${1:-}
if [ -z "$addr" ]; then
	for ((p = 18600; p < 65000; p += 150)); do
		if port_range_free "$p"; then addr=127.0.0.1:$p; break; fi
	done
	[ -n "$addr" ] || die "no free port range from 18600"
elif [[ $addr =~ ^[0-9]+$ ]]; then
	addr=127.0.0.1:$addr
fi
case ${addr##*:} in 7700 | 18200) die "$addr is the real vesta's port" ;; esac

if [ -z "${PW_CORE:-}" ]; then
	PW_CORE=/tmp/uicheck/node_modules/playwright-core/index.mjs
	if [ ! -f "$PW_CORE" ]; then
		PW_CORE=${XDG_CACHE_HOME:-$HOME/.cache}/vesta-uicheck/node_modules/playwright-core/index.mjs
		if [ ! -f "$PW_CORE" ]; then
			echo "uicheck: installing playwright-core into ${PW_CORE%/node_modules/*}" >&2
			mkdir -p "${PW_CORE%/node_modules/*}"
			(cd "${PW_CORE%/node_modules/*}" && npm init -y >/dev/null && npm install --silent playwright-core) \
				|| die "npm install playwright-core failed; set PW_CORE"
		fi
	fi
fi
[ -f "$PW_CORE" ] || die "PW_CORE=$PW_CORE does not exist"

if [ -z "${CHROME:-}" ]; then
	for d in $(ls -d "$HOME"/.cache/ms-playwright/chromium-*/ 2>/dev/null | sort -V -r); do
		for c in "$d"chrome-linux64/chrome "$d"chrome-linux/chrome; do
			if [ -x "$c" ]; then CHROME=$c; break 2; fi
		done
	done
fi
[ -x "${CHROME:-}" ] || die "no Chromium under ~/.cache/ms-playwright/chromium-*; set CHROME"

tmp=$(mktemp -d)
pids=()
cleanup() {
	for p in "${pids[@]}"; do kill -TERM "$p" 2>/dev/null || true; done
	for p in "${pids[@]}"; do wait "$p" 2>/dev/null || true; done
	rm -rf "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

go build -tags uidev -o "$tmp/vesta-devserver" ./internal/ui/devserver

# start_server NAME FIXTURE PORT [FLAG...] starts a dev server and sets the variable NAME to its pair URL once it has one (not
# in a subshell: the server must stay a child of this script, so cleanup can stop it).
start_server() {
	local name=$1 fixture=$2 port=$3 log=$tmp/$1.log found=
	shift 3
	"$tmp/vesta-devserver" -addr "${addr%:*}:$port" -fixture "$fixture" "$@" >"$log" 2>&1 &
	local pid=$!
	pids+=("$pid")
	for ((i = 0; i < 150; i++)); do
		found=$(grep -o 'http://[^ ]*' "$log" | head -1 || true)
		[ -n "$found" ] && break
		kill -0 "$pid" 2>/dev/null || { cat "$log" >&2; die "the $name dev server exited before printing its pairing URL"; }
		sleep 0.2
	done
	[ -n "$found" ] || { cat "$log" >&2; die "no pairing URL from the $name dev server after 30 s"; }
	printf -v "$name" %s "$found"
}

port=${addr##*:}
start_server url full "$port"
start_server empty empty $((port + 50))
start_server nogpu nogpu $((port + 60))
start_server single single $((port + 70))
start_server mac mac $((port + 30))
start_server unusable single $((port + 90)) -gpu unusable
start_server berth single $((port + 110)) -berth down
start_server foreign single $((port + 130)) -foreign

status=0
PW_CORE=$PW_CORE CHROME=$CHROME node internal/ui/devserver/check.mjs "$url" "${UI_OUT:-/tmp/vesta-ui}" --empty "$empty" --nogpu "$nogpu" --single "$single" --mac "$mac" --unusable "$unusable" --berth "$berth" --foreign "$foreign" || status=$?
exit "$status"
