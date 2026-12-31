#!/bin/sh
# Build and install the shipped surfaces at a released version (#335).
#
#   sh scripts/install.sh v0.4.0
#
# `go install github.com/panyam/chakra/surfaces/chat@v0.4.0` fails, because
# surfaces/chat's go.mod keeps relative replace lines at its tags, and go
# install refuses a main module that has any. surfaces/web is the same, and its
# binary is agentweb. So this clones each module's tag and the mcpkit version
# that tag requires, side by side in the layout the replaces expect, and builds
# there. The binaries go to `go env GOBIN`, or GOPATH/bin. agentchat reports
# <version> from `--version`; agentweb has no --version flag, so the build stamp
# it would need is left out until it grows one.
#
# Each module is tagged on its own, as surfaces/chat/<version> and
# surfaces/web/<version>, and each names its own mcpkit require, so the clone
# and the lookup happen per module. The mcpkit clone is shared: one version
# serves a module that requires it, and a second module that requires a
# different one re-clones.
set -eu

version="${1:?usage: install.sh <version>, such as v0.4.0}"
repo="${CHAKRA_REPO:-https://github.com/panyam/chakra}"
mcpkit_repo="${MCPKIT_REPO:-https://github.com/panyam/mcpkit}"

bin="$(go env GOBIN)"
[ -n "$bin" ] || bin="$(go env GOPATH)/bin"
mkdir -p "$bin"

root="$(mktemp -d)"
trap 'rm -rf "$root"' EXIT

# install <module dir> <binary name>: build one surface from its own tag.
install() {
	mod="$1"
	name="$2"

	echo "cloning chakra at $mod/$version"
	git -c advice.detachedHead=false clone -q --depth 1 \
		--branch "$mod/$version" "$repo" "$root/chakra/$name"

	mcpkit="$(awk '$1 == "github.com/panyam/mcpkit" { print $2; exit }' \
		"$root/chakra/$name/$mod/go.mod")"
	[ -n "$mcpkit" ] || {
		echo "$mod/go.mod at $version requires no mcpkit version" >&2
		exit 1
	}
	if [ ! -d "$root/mcpkit/$mcpkit" ]; then
		echo "cloning mcpkit at $mcpkit"
		git -c advice.detachedHead=false clone -q --depth 1 \
			--branch "$mcpkit" "$mcpkit_repo" "$root/mcpkit/$mcpkit"
	fi

	# agentchat carries --version and reports it; agentweb has no --version
	# flag, so it gets no stamp.
	ldflags=""
	case "$name" in
	agentchat) ldflags="-X main.releaseVersion=$version" ;;
	esac
	(cd "$root/chakra/$name/$mod" &&
		GOFLAGS=-mod=mod go build ${ldflags:+-ldflags "$ldflags"} -o "$bin/$name" .)
	echo "installed $bin/$name"
	case "$name" in
	agentchat) "$bin/$name" --version ;;
	esac
}

# surfaces/chat builds agentchat; surfaces/web builds agentweb, whose command
# is under cmd/agentweb in that module.
install surfaces/chat agentchat
install surfaces/web/cmd/agentweb agentweb
