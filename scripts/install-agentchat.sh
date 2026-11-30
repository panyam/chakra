#!/bin/sh
# Build and install agentchat at a released version (#335).
#
#   sh scripts/install-agentchat.sh v0.4.0
#
# `go install github.com/panyam/chakra/surfaces/chat@v0.4.0` fails, because
# surfaces/chat's go.mod keeps relative replace lines at its tags, and go
# install refuses a main module that has any. So this clones the tag
# surfaces/chat/<version> and the mcpkit version that tag requires, side by
# side in the layout the replaces expect, and builds there. The binary goes
# to `go env GOBIN`, or GOPATH/bin, and `agentchat --version` reports
# <version>.
set -eu

version="${1:?usage: install-agentchat.sh <version>, such as v0.4.0}"
repo="${CHAKRA_REPO:-https://github.com/panyam/chakra}"
mcpkit_repo="${MCPKIT_REPO:-https://github.com/panyam/mcpkit}"

root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT

echo "cloning chakra at surfaces/chat/$version"
git -c advice.detachedHead=false clone -q --depth 1 --branch "surfaces/chat/$version" "$repo" "$root/chakra/release"

mcpkit="$(awk '$1 == "github.com/panyam/mcpkit" { print $2; exit }' "$root/chakra/release/surfaces/chat/go.mod")"
[ -n "$mcpkit" ] || { echo "surfaces/chat/go.mod at $version requires no mcpkit version" >&2; exit 1; }
echo "cloning mcpkit at $mcpkit"
git -c advice.detachedHead=false clone -q --depth 1 --branch "$mcpkit" "$mcpkit_repo" "$root/mcpkit/main"

bin="$(go env GOBIN)"
[ -n "$bin" ] || bin="$(go env GOPATH)/bin"
mkdir -p "$bin"
(cd "$root/chakra/release/surfaces/chat" &&
	GOFLAGS=-mod=mod go build -ldflags "-X main.releaseVersion=$version" -o "$bin/agentchat" .)
echo "installed $bin/agentchat"
"$bin/agentchat" --version
