#!/usr/bin/env bash
# Builds vesta once, stamped with the current commit, and rolls it to the Fleet: every peer first over ssh, this Host last,
# so the daemon this script talks to is the final one restarted. See AGENTS.md: only run it when Genar asks.
#
#   scripts/deploy.sh [--dry-run] [HOST...]
#   scripts/deploy.sh --rollback [--dry-run] [HOST...]
#
# HOST is a peer name from `vesta host ls` (its ssh target is the one `vesta host add` recorded), `local` or this
# machine's short hostname for this Host, or else an ssh target. Without HOST: every peer plus this Host. A peer that
# `vesta host ls` reports as down is skipped with a warning; a failing step stops the run, so a broken Host is not
# followed by more restarts (a rerun redoes every Host, which is harmless). --dry-run prints the steps and changes
# nothing: no build, no ssh, no copy, no restart.
#
# Each Host keeps the binary it replaced as ~/.local/bin/vesta.prev (not when it already runs the version being
# deployed, so a rerun keeps the real previous one). --rollback puts that one back on every Host
# (peers first, this Host last, same restart and wait); it builds nothing, needs no clean tree, and checks that every
# Host has a vesta.prev before it restarts any.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

WAIT_SECONDS=300 # alpaca drains its Deployment for up to ~2 min before systemd restarts it
SSH_OPTS=(-o BatchMode=yes -o ConnectTimeout=10)

dry=0
rollback=0
hosts=()
for a in "$@"; do
	case "$a" in
	--dry-run) dry=1 ;;
	--rollback) rollback=1 ;;
	-h | --help)
		sed -n '2,17p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	-*)
		echo "deploy.sh: unknown flag $a" >&2
		exit 2
		;;
	*) hosts+=("$a") ;;
	esac
done

die() {
	echo "deploy.sh: $*" >&2
	exit 1
}
warn() { echo "deploy.sh: warning: $*" >&2; }
step() { printf '\n==> %s\n' "$*"; }
# act prints a command in a dry run and runs it otherwise.
act() {
	if [ "$dry" = 1 ]; then
		printf '    would run: %s\n' "$*"
	else
		"$@"
	fi
}

command -v jq >/dev/null || die "jq is required"
command -v vesta >/dev/null || die "vesta is not on PATH (needed for vesta host ls)"

# --- the tree must be clean: the stamp has to name the code that is built (a rollback builds nothing)
version=$(git rev-parse --short=12 HEAD)
if [ "$rollback" = 0 ] && [ -n "$(git status --porcelain)" ]; then
	if [ "$dry" = 1 ]; then
		warn "the tree is dirty: a real run would refuse"
	else
		die "the tree is dirty; commit or stash first so the stamp $version names what is deployed"
	fi
fi

# --- the Hosts: peers from vesta host ls, this Host last
rows=$(vesta --json host ls) || die "vesta host ls failed; is vesta serve running here?"
declare -A target state
peers=()
# Fields are split on the unit separator, which is no whitespace: read keeps an empty ssh (a peer that joined this
# Host) as an empty field, where a tab would collapse and shift the state into ssh.
while IFS=$'\x1f' read -r name ssh st; do
	target[$name]=$ssh
	state[$name]=$st
	peers+=("$name")
done < <(jq -r '.[] | [.name, (.ssh // ""), .state] | join("\u001f")' <<<"$rows")

self_short=$(hostname -s)
local_wanted=1
wanted=() # peer names or raw ssh targets, in order
if [ "${#hosts[@]}" -gt 0 ]; then
	local_wanted=0
	for h in "${hosts[@]}"; do
		if [ "$h" = local ] || [ "$h" = "$self_short" ]; then
			local_wanted=1
		else
			wanted+=("$h")
		fi
	done
else
	wanted=("${peers[@]}")
fi

# todo is "name<TAB>ssh target" per Host to deploy.
todo=()
for h in "${wanted[@]}"; do
	if [ -n "${state[$h]+x}" ]; then
		if [ "${state[$h]}" = down ]; then
			warn "$h is down; skipped"
			continue
		fi
		if [ -z "${target[$h]}" ]; then
			warn "$h has no ssh target (it joined this Host rather than being added); skipped"
			continue
		fi
		todo+=("$h"$'\t'"${target[$h]}")
	else
		todo+=("$h"$'\t'"$h") # not a peer: take the name as an ssh target
	fi
done

if [ "${#todo[@]}" -eq 0 ] && [ "$local_wanted" = 0 ]; then
	die "no Host to deploy to"
fi

# --- build once (a rollback has nothing to build)
bin_dir=
bin=
if [ "$rollback" = 0 ]; then
	if [ "$dry" = 1 ]; then
		bin=/tmp/vesta.XXXXXX/vesta
	else
		bin_dir=$(mktemp -d)
		trap 'rm -rf "$bin_dir"' EXIT
		bin=$bin_dir/vesta
	fi
	step "build vesta $version"
	act env CGO_ENABLED=0 go build -ldflags "-X main.Version=$version" -o "$bin" ./cmd/vesta
fi

# One script runs on the peer (through ssh) and here, in three parts. $1 is the wait in seconds, $2 the version a
# deploy must end up with. The swap keeps the old binary as vesta.prev (copied under a temporary name, then renamed, so
# vesta.prev is never half written) unless it already is the version being deployed: a rerun then keeps the real
# previous binary; a rollback copies vesta.prev over vesta the same way and keeps vesta.prev. Then it
# restarts without blocking, waits until a new process is active and checks the installed binary's version.
IFS= read -r -d '' SCRIPT_HEAD <<'EOF' || true
set -eu
export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
bin=$HOME/.local/bin
systemctl --user cat vesta.service >/dev/null 2>&1 ||
	{ echo "no vesta.service here: this Host has not moved from llamOS yet (see docs/migrating-from-llamos.md)" >&2; exit 1; }
EOF
IFS= read -r -d '' SCRIPT_DEPLOY <<'EOF' || true
chmod 755 "$bin/vesta.new"
if [ -e "$bin/vesta" ] && [ "$("$bin/vesta" version 2>/dev/null || true)" != "vesta $2" ]; then
	cp -p "$bin/vesta" "$bin/vesta.prev.new"
	mv "$bin/vesta.prev.new" "$bin/vesta.prev"
fi
mv "$bin/vesta.new" "$bin/vesta"
want="vesta $2"
EOF
IFS= read -r -d '' SCRIPT_ROLLBACK <<'EOF' || true
[ -x "$bin/vesta.prev" ] || { echo "no $bin/vesta.prev" >&2; exit 1; }
want=$("$bin/vesta.prev" version)
cp -p "$bin/vesta.prev" "$bin/vesta.rollback"
mv "$bin/vesta.rollback" "$bin/vesta"
EOF
IFS= read -r -d '' SCRIPT_TAIL <<'EOF' || true
old=$(systemctl --user show -p MainPID --value vesta)
systemctl --user restart --no-block vesta
end=$(( $(date +%s) + $1 ))
while :; do
	pid=$(systemctl --user show -p MainPID --value vesta)
	if [ "$(systemctl --user is-active vesta)" = active ] && [ "$pid" != 0 ] && [ "$pid" != "$old" ]; then
		break
	fi
	if [ "$(date +%s)" -ge "$end" ]; then
		echo "vesta did not come back within $1 s (is-active: $(systemctl --user is-active vesta))" >&2
		exit 1
	fi
	sleep 2
done
got=$("$bin/vesta" version)
[ "$got" = "$want" ] || { echo "installed binary says '$got', expected '$want'" >&2; exit 1; }
echo "$got"
EOF
if [ "$rollback" = 1 ]; then
	ACTIVATE=$SCRIPT_HEAD$'\n'$SCRIPT_ROLLBACK$'\n'$SCRIPT_TAIL
	verb=rollback
else
	ACTIVATE=$SCRIPT_HEAD$'\n'$SCRIPT_DEPLOY$'\n'$SCRIPT_TAIL
	verb=deploy
fi

# run_on SSH-TARGET CMD...: CMD on the peer, or here when the target is empty.
run_on() {
	local t=$1
	shift
	if [ -n "$t" ]; then
		ssh "${SSH_OPTS[@]}" "$t" "$@"
	else
		"$@"
	fi
}

# roll NAME SSH-TARGET: the deploy or rollback of one Host; an empty target is this Host.
roll() {
	local name=$1 t=$2 got
	step "$name${t:+ ($t)}"
	if [ "$dry" = 1 ]; then
		if [ "$rollback" = 0 ]; then
			if [ -n "$t" ]; then
				printf '    would run: scp %s %s %s:.local/bin/vesta.new\n' "${SSH_OPTS[*]}" "$bin" "$t"
			else
				printf '    would run: install -m 755 %s ~/.local/bin/vesta.new\n' "$bin"
			fi
			printf '    would run%s: copy vesta to vesta.prev (temp name, then mv) unless it already is vesta %s; mv vesta.new over vesta;\n' "${t:+ on $t over ssh}" "$version"
		else
			printf '    would run%s: cp vesta.prev to a temp name and mv it over vesta (vesta.prev stays; it must exist);\n' "${t:+ on $t over ssh}"
		fi
		printf '      systemctl --user restart --no-block vesta (XDG_RUNTIME_DIR=/run/user/$(id -u) when not set);\n'
		printf '      wait up to %s s for a new MainPID that is-active; then ~/.local/bin/vesta version must print "%s"\n' \
			"$WAIT_SECONDS" "$([ "$rollback" = 1 ] && echo "what vesta.prev reports" || echo "vesta $version")"
		return
	fi
	if [ "$rollback" = 0 ]; then
		if [ -n "$t" ]; then
			scp "${SSH_OPTS[@]}" -q "$bin" "$t:.local/bin/vesta.new" || die "$name: copy over ssh failed"
		else
			install -m 755 "$bin" "$HOME/.local/bin/vesta.new"
		fi
	fi
	got=$(run_on "$t" bash -s -- "$WAIT_SECONDS" "$version" <<<"$ACTIVATE") || die "$name: $verb failed"
	echo "$name: $got, daemon active"
}

# A rollback restarts nothing before every Host is known to have a vesta.prev.
if [ "$rollback" = 1 ]; then
	step "check that every Host has vesta.prev"
	for entry in "${todo[@]}"; do
		if [ "$dry" = 1 ]; then
			printf '    would run: ssh %s test -x ~/.local/bin/vesta.prev\n' "${entry#*$'\t'}"
		else
			ssh "${SSH_OPTS[@]}" "${entry#*$'\t'}" 'test -x ~/.local/bin/vesta.prev' || die "${entry%%$'\t'*} has no ~/.local/bin/vesta.prev (or ssh failed); nothing was restarted"
		fi
	done
	if [ "$local_wanted" = 1 ]; then
		if [ "$dry" = 1 ]; then
			printf '    would run: test -x ~/.local/bin/vesta.prev\n'
		else
			[ -x "$HOME/.local/bin/vesta.prev" ] || die "this Host has no ~/.local/bin/vesta.prev; nothing was restarted"
		fi
	fi
fi

for entry in "${todo[@]}"; do
	roll "${entry%%$'\t'*}" "${entry#*$'\t'}"
done
if [ "$local_wanted" = 1 ]; then
	roll "this Host ($self_short)" ""
fi

# --- the Fleet must agree: host ls marks a peer that differs, and says so when this vesta binary is not the daemon's
if [ "$rollback" = 1 ]; then
	step "vesta host ls"
else
	step "vesta host ls (every Host should run $version)"
fi
if [ "$dry" = 1 ]; then
	printf '    would run: vesta host ls, retried until the local daemon answers; %s any row is marked "(differs)"\n' \
		"$([ "$rollback" = 1 ] && echo warns if || echo fails if)"
	printf '    or the footer says this vesta binary is not the daemon'"'"'s\n'
	exit 0
fi
table=
for _ in $(seq 1 30); do
	if table=$(vesta host ls 2>&1); then break; fi
	table=
	sleep 2
done
[ -n "$table" ] || die "vesta host ls does not answer after the restart"
printf '%s\n' "$table"
if grep -qE '\(differs\)|this vesta binary is' <<<"$table"; then
	if [ "$rollback" = 1 ] || [ "${#hosts[@]}" -gt 0 ]; then
		warn "Hosts differ; expected after a rollback or a deploy to a subset"
	else
		die "the Fleet does not agree on $version; see the table above"
	fi
fi
echo
if [ "$rollback" = 1 ]; then echo "rolled back"; else echo "deployed $version"; fi
