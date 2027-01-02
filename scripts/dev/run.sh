#!/usr/bin/env bash
# make dev's run step (#652): scripts/dev/run.sh <demo> starts one demo from
# its binary in bin/dev, as its rule in .devloop.yaml asks. Every demo runs on
# a stub model by default. DEV_LIVE=<connection> runs the ones with a model
# on that connection instead. The connection comes from DEV_PROFILE, which
# defaults to ~/.chakra/exercise-agents.json, as LIVE does for the
# exercises. docs/DEV_LOOP.md says how a mission adds its demo here.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
BIN="$ROOT/bin/dev"
PROFILE="$HOME/.chakra/exercise-agents.json"
[ -e "$PROFILE" ] || [ ! -e "$HOME/.agentchat/exercise-agents.json" ] || PROFILE="$HOME/.agentchat/exercise-agents.json"
PROFILE="${DEV_PROFILE:-$PROFILE}"
STATE="${DEV_STATE:-$HOME/.chakra/dev}"
LIVE="${DEV_LIVE:-}"

# live_dir SRC NAME copies SRC's config.json and workspace.json into
# bin/dev/live/NAME, with the connections replaced by DEV_PROFILE's and
# DEV_LIVE active. It prints the new directory.
live_dir() {
	local src="$ROOT/$1" out="$BIN/live/$2"
	mkdir -p "$out"
	[ -f "$src/workspace.json" ] && cp "$src/workspace.json" "$out/"
	python3 - "$src/config.json" "$PROFILE" "$LIVE" "$out/config.json" <<'PY' || return 1
import json, sys
src, profile, live, out = sys.argv[1:]
cfg = json.load(open(src))
conns = json.load(open(profile))["connections"]
if live not in conns["connections"]:
    sys.exit(f"DEV_LIVE={live} isn't a connection in {profile}: {', '.join(conns['connections'])}")
conns["active"] = live
cfg["connections"] = conns
json.dump(cfg, open(out, "w"), indent=2)
PY
	echo "$out"
}

demo="${1:?usage: scripts/dev/run.sh <demo>}"
case "$demo" in
agentweb)
	if [ -z "$LIVE" ]; then
		exec "$BIN/agentweb" --addr localhost:8090 --demo
	fi
	cfg=$(live_dir examples/dogfood agentweb)
	mkdir -p "$STATE/agentweb"
	exec "$BIN/agentweb" --addr localhost:8090 --config "$cfg/config.json" \
		--workspace "$ROOT" --workspace-config "$cfg/workspace.json" \
		--checkpoint-store "$STATE/agentweb/checkpoints" \
		--session-store "sqlite://$STATE/agentweb/sessions.db"
	;;
coding)
	# :8096, since the shared llama-servers take 8091 to 8094.
	fixture="$ROOT/examples/coding-harness/testdata/fixture"
	if [ -z "$LIVE" ]; then
		exec "$BIN/agentweb" --addr localhost:8096 --demo \
			--coding "$ROOT/examples/coding-harness" --coding-fixture "$fixture" --coding-demo
	fi
	cfg=$(live_dir examples/coding-harness coding)
	exec "$BIN/agentweb" --addr localhost:8096 --config "$cfg/config.json" \
		--coding "$cfg" --coding-fixture "$fixture"
	;;
copilot)
	if [ -z "$LIVE" ]; then
		exec "$BIN/copilot-web" --app-addr localhost:8781 --agent-addr localhost:8782 --stub
	fi
	exec "$BIN/copilot-web" --app-addr localhost:8781 --agent-addr localhost:8782 --live "$LIVE" --profile "$PROFILE"
	;;
host-exercise)
	exec "$BIN/host-exercise" --serve localhost:8790
	;;
helpdesk)
	exec "$BIN/helpdesk" --addr localhost:8789 --tokens "$ROOT/bin/helpdesk-tokens"
	;;
ui-builder)
	if [ -z "$LIVE" ]; then
		exec "$BIN/ui-builder" --serve localhost:8097
	fi
	exec "$BIN/ui-builder" --serve localhost:8097 --live "$LIVE" --profile "$PROFILE"
	;;
docs)
	cd "$ROOT/docs/site"
	CHAKRA_DOCS_ENV=dev exec "$BIN/docsite" --addr localhost:8085
	;;
*)
	echo "run.sh: no demo named $demo" >&2
	exit 2
	;;
esac
