#!/usr/bin/env bash
# make coding-harness-web: agentweb with chat at /chat/ and the coding agent at
# /code/ (#178), both from examples/coding-harness's config. Each coding session
# works in a fresh copy of the fixture, unless CH_WORKSPACE names the folders a
# session can pick, separated by colons.
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
EX="$ROOT/examples/coding-harness"
ADDR="${CH_ADDR:-localhost:8091}"

if [ -n "${CH_WORKSPACE:-}" ]; then
	WS_FLAG=()
	IFS=: read -ra DIRS <<<"$CH_WORKSPACE"
	for d in "${DIRS[@]}"; do
		d="$(cd "$d" && pwd)"
		WS_FLAG+=(--coding-workspace "$d")
	done
else
	WS_FLAG=(--coding-fixture "$EX/testdata/fixture")
fi

echo "chat on http://$ADDR/chat/ and the coding agent on http://$ADDR/code/"
cd "$ROOT/surfaces/web"
exec go run ./cmd/agentweb --addr "$ADDR" \
	--config "$EX/config.json" --active "${CH_ACTIVE:-openai}" ${CH_MODEL:+--model "$CH_MODEL"} \
	--coding "$EX" "${WS_FLAG[@]}" --coding-active "${CH_ACTIVE:-openai}" ${CH_MODEL:+--coding-model "$CH_MODEL"} \
	${CH_INSTRUCTIONS:+--coding-instructions "$CH_INSTRUCTIONS"}
