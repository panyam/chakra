#!/usr/bin/env bash
# The dogfood server and the terminals attached to it (#706). The Makefile's
# dogfood targets run this, and examples/dogfood/README.md says how to use them.
#
#   serve    run the server in this terminal
#   attach   attach agentchat, starting a server in the background if none runs
#   stop     stop the server
#
# One server runs per DOGFOOD_DIR, since its sessions are in one SQLite file.
# $DOGFOOD_DIR/server records its process id, its URL and its checkout.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIR="${DOGFOOD_DIR:-$HOME/.agentchat/dogfood}"
ADDR="${DOGFOOD_ADDR:-:8090}"
ACTIVE="${DOGFOOD_ACTIVE:-}"
mkdir -p "$DIR"
DIR="$(cd "$DIR" && pwd)"
RECORD="$DIR/server"

die() {
	echo "dogfood: $*" >&2
	exit 1
}

# lock holds off every other dogfood.sh on this DIR until unlock, or until this
# process ends. The lock is on file descriptor 9, which outlives the python that
# takes it. The server must not inherit it.
lock() {
	exec 9>"$DIR/lock"
	python3 -c 'import fcntl; fcntl.flock(9, fcntl.LOCK_EX)' || die "can't lock $DIR"
}
unlock() { exec 9>&-; }

# build leaves the program $1, from module directory $2 and package $3, in DIR.
# The rename keeps a copy that is running intact.
build() {
	(cd "$ROOT/$2" && go build -o "$DIR/$1.$$" "$3") || die "can't build $1"
	mv -f "$DIR/$1.$$" "$DIR/$1"
}

# server_args sets ARGS, agentweb's flags. DOGFOOD_DEMO=1 runs its offline demo
# model with only the file tools, for the tests.
server_args() {
	ARGS=(--addr "$ADDR" --workspace "$ROOT"
		--session-store "sqlite://$DIR/sessions.db" --checkpoint-store "$DIR/checkpoints")
	if [ -n "${DOGFOOD_DEMO:-}" ]; then
		ARGS+=(--demo)
		return
	fi
	command -v gopls >/dev/null || die "gopls isn't on PATH: go install golang.org/x/tools/gopls@latest"
	[ -n "$ACTIVE" ] || [ -n "${ANTHROPIC_API_KEY:-}" ] ||
		echo "note: ANTHROPIC_API_KEY is unset; pick another connection with DOGFOOD_ACTIVE=deepseek (or openrouter, local)" >&2
	ARGS+=(--config "$ROOT/examples/dogfood/config.json"
		--workspace-config "$ROOT/examples/dogfood/workspace.json"
		--preset coding ${ACTIVE:+--active "$ACTIVE"})
}

# url is where a browser or terminal on this machine reaches address $1.
url() {
	case "${1%:*}" in
	"" | 0.0.0.0 | "[::]") echo "http://localhost:${1##*:}" ;;
	*) echo "http://$1" ;;
	esac
}

# answers reports whether something listens at URL $1.
answers() {
	local at="${1#http://}" host
	host="${at%:*}"
	host="${host#[}"
	(exec 3<>"/dev/tcp/${host%]}/${at##*:}") 2>/dev/null
}

# running reads the record into PID, URL and CHECKOUT, and fails when that
# server is gone. The command check rules out another process that got its id.
# For a moment the server is still this script, before its exec.
running() {
	[ -f "$RECORD" ] || return 1
	{ read -r PID && read -r URL && read -r CHECKOUT; } <"$RECORD" || return 1
	case "$(ps -ww -o command= -p "$PID" 2>/dev/null)" in
	"$DIR/agentweb "* | *"dogfood.sh serve") ;;
	*) return 1 ;;
	esac
}

record() { printf '%s\n' "$1" "$(url "$ADDR")" "$ROOT" >"$RECORD"; }

# check_port stops when another program has the port. It could be make dev's
# demo, and that isn't an agent on this checkout.
check_port() {
	! answers "$(url "$ADDR")" ||
		die "another program is listening at $(url "$ADDR"), and make dogfood didn't start it. Stop it, or pick another port with DOGFOOD_ADDR=:8098"
}

serve() {
	server_args
	build agentweb surfaces/web ./cmd/agentweb
	lock
	if running; then
		die "a server for $CHECKOUT is already running at $URL. make dogfood-stop stops it"
	fi
	check_port
	record $$ # exec keeps the process id
	# macOS's bash keeps a copy of 9 open in "exec ... 9>&-", so close it first.
	unlock
	exec "$DIR/agentweb" "${ARGS[@]}"
}

# start runs the server in the background. A session of its own keeps it alive
# after Ctrl-C or a closed terminal. The caller holds the lock.
start() {
	server_args
	check_port
	echo "dogfood: starting a server for $ROOT"
	build agentweb surfaces/web ./cmd/agentweb
	python3 -c 'import os, sys; os.setsid(); os.execv(sys.argv[1], sys.argv[1:])' \
		"$DIR/agentweb" "${ARGS[@]}" </dev/null >"$DIR/server.log" 2>&1 9>&- &
	record $!
}

# ready waits until server PID answers at URL, however it was started.
ready() {
	for _ in $(seq 300); do
		! answers "$URL" || return 0
		kill -0 "$PID" 2>/dev/null || break
		sleep 0.1
	done
	[ ! -f "$DIR/server.log" ] || tail -20 "$DIR/server.log" >&2
	die "the server at $URL doesn't answer"
}

attach() {
	build agentchat surfaces/chat .
	lock
	if running; then
		[ "$CHECKOUT" = "$ROOT" ] ||
			die "the server at $URL works on $CHECKOUT, not on this checkout. Stop it with make dogfood-stop, or run a second one with DOGFOOD_DIR and DOGFOOD_ADDR set"
		[ -z "$ACTIVE" ] || echo "dogfood: the server is already running, so DOGFOOD_ACTIVE does nothing. /provider $ACTIVE switches a session"
	else
		start
		{ read -r PID && read -r URL; } <"$RECORD"
		# Another terminal sees this server as running only once it is agentweb.
		ready
	fi
	unlock
	ready
	echo "dogfood: browser at $URL"
	"$DIR/agentchat" --connect "$URL" --ui "${DOGFOOD_UI:-tui}"
	echo "dogfood: the server keeps running at $URL. make dogfood-stop stops it"
}

stop() {
	lock
	running || {
		echo "dogfood: no server is running"
		return
	}
	kill "$PID"
	for _ in $(seq 100); do
		running || {
			rm -f "$RECORD"
			echo "dogfood: stopped the server for $CHECKOUT at $URL"
			return
		}
		sleep 0.1
	done
	die "the server (process $PID) is still running after 10 seconds"
}

case "${1:-}" in
serve | attach | stop) "$1" ;;
*)
	echo "usage: $0 serve | attach | stop" >&2
	exit 2
	;;
esac
