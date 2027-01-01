#!/usr/bin/env bash
# make dev's build step (#652). It builds each demo's binary into bin/dev and
# touches bin/dev/<name>.built only when that binary's bytes changed. Each
# demo's rule in .devloop.yaml watches its stamp. So a Go edit restarts the
# demos whose binary it changed, and leaves the rest running. A rule watches
# the stamp rather than the binary, because running a binary changes its
# access time and devloop counts that as a change (panyam/devloop#126).
#
# -buildvcs=false keeps the commit out of the binary. Otherwise every commit
# would change every binary and restart every demo.
set -uo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
BIN="$ROOT/bin/dev"
mkdir -p "$BIN"

# name  module dir  package
DEMOS="
agentweb       surfaces/web                 ./cmd/agentweb
copilot-web    examples/agents/copilot/web  .
host-exercise  examples/host-exercise       .
helpdesk       examples/agents              ./helpdesk/cmd/serve
ui-builder     examples/ui-builder          .
docsite        docs/site                    .
"

build() {
	local name=$1 dir=$2 pkg=$3
	local tmp="$BIN/.$name.new"
	if ! (cd "$ROOT/$dir" && go build -buildvcs=false -o "$tmp" "$pkg"); then
		echo "build: $name failed; its demo keeps running the last build" >&2
		rm -f "$tmp"
		return 1
	fi
	local sum
	sum=$(shasum -a 256 "$tmp" | cut -d' ' -f1)
	if [ -f "$BIN/$name" ] && [ "$(cat "$BIN/$name.sum" 2>/dev/null)" = "$sum" ]; then
		rm -f "$tmp"
		return 0
	fi
	mv "$tmp" "$BIN/$name"
	echo "$sum" >"$BIN/$name.sum"
	touch "$BIN/$name.built"
	echo "build: $name changed"
}

pids=()
while read -r name dir pkg; do
	[ -n "$name" ] || continue
	build "$name" "$dir" "$pkg" &
	pids+=($!)
done <<<"$DEMOS"
status=0
for p in "${pids[@]}"; do
	wait "$p" || status=1
done
exit $status
