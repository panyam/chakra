#!/bin/sh
# Follows docs/QUICKSTART.md the way a newcomer would (#475). It makes an empty
# module outside the repo, runs the page's `go get` against the module proxy,
# then runs step 1 and checks its output. It fails when the version the page
# pins is not the latest tag, so the page cannot fall behind a release.
# Needs the network. The docsite exercise compiles the same code against the
# checkout and needs none.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd)
page="$repo/docs/QUICKSTART.md"

pinned=$(sed -n 's/^go get github.com\/panyam\/chakra@\(v[0-9][^ ]*\)$/\1/p' "$page")
[ -n "$pinned" ] || { echo "docsite-quickstart: no 'go get github.com/panyam/chakra@vX' line in $page"; exit 1; }
latest=$(cd "$repo" && GOFLAGS=-mod=mod GOWORK=off go list -m -f '{{.Version}}' github.com/panyam/chakra@latest)
if [ "$pinned" != "$latest" ]; then
	echo "docsite-quickstart: the page pins $pinned but the latest tag is $latest"
	exit 1
fi

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
# Step 1 is the page's only `go run` block.
awk '/^```go run$/{on=1; next} /^```$/{on=0} on' "$page" > "$dir/main.go"
cd "$dir"
GOWORK=off go mod init hello-agent >/dev/null 2>&1
GOWORK=off go get "github.com/panyam/chakra@$pinned" >/dev/null 2>&1
out=$(GOWORK=off go run .)
echo "$out"
want="Hello! I'm a scripted reply."
if [ "$out" != "$want" ]; then
	echo "docsite-quickstart: step 1 printed '$out', want '$want'"
	exit 1
fi
echo "docsite-quickstart: step 1 runs from an empty module against $pinned"
