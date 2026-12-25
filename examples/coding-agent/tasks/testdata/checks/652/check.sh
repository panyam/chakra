#!/bin/sh
# Behavior checks for #652. The code under test doesn't exist at base, so the
# checks use only what the issue gives: a .devloop.yaml at the repo root,
# `make dev`, its devloop install hint
# (go install github.com/panyam/devloop@latest), the
# `devloop ... -c .devloop.yaml` command it runs, one rule per demo, a Go
# change rebuilding, and a page in docs/ that CLAUDE.md points at.
#
# Usage, from the repo root: sh <this file> <check>
set -u

fail() { echo "FAIL: $*" >&2; exit 1; }

# nodevloop_path prints $PATH without any directory that holds devloop.
nodevloop_path() {
	out=
	old_ifs=$IFS
	IFS=:
	for d in $PATH; do
		[ -n "$d" ] || continue
		[ -x "$d/devloop" ] && continue
		out=${out:+$out:}$d
	done
	IFS=$old_ifs
	printf '%s\n' "$out"
}

case ${1:-} in
needs-devloop)
	# make dev without devloop installed fails and says how to install it.
	p=$(nodevloop_path)
	out=$(PATH=$p make dev 2>&1 </dev/null) && fail "make dev succeeded with no devloop on PATH: $out"
	printf '%s\n' "$out"
	case $out in
	*"go install github.com/panyam/devloop@latest"*) echo "ok: make dev names the install command" ;;
	*) fail "make dev without devloop doesn't print 'go install github.com/panyam/devloop@latest'" ;;
	esac
	;;
runs-devloop)
	# make dev runs devloop on the root .devloop.yaml. A fake devloop records
	# its arguments and exits at once.
	fake=$(mktemp -d)
	trap 'rm -rf "$fake"' EXIT
	cat >"$fake/devloop" <<FAKE
#!/bin/sh
printf '%s\n' "\$PWD" >"$fake/pwd"
printf '%s\n' "\$@" >"$fake/args"
exit 0
FAKE
	chmod +x "$fake/devloop"
	p=$(nodevloop_path)
	PATH=$fake:$p make dev </dev/null >"$fake/out" 2>&1 || { tail -40 "$fake/out"; fail "make dev failed with a fake devloop on PATH"; }
	[ -f "$fake/args" ] || { tail -40 "$fake/out"; fail "make dev never ran devloop"; }
	echo "devloop ran in $(cat "$fake/pwd") with:"; cat "$fake/args"
	# The config is -c .devloop.yaml, -c=.devloop.yaml, --config ... or an
	# absolute path to the root file.
	root=$(pwd -P)
	cfg=$(awk 'prev ~ /^(-c|--config)$/ { print; exit } /^(-c|--config)=/ { sub(/^[^=]*=/, ""); print; exit } { prev = $0 }' "$fake/args")
	[ -n "$cfg" ] || fail "devloop ran without -c"
	dir=$(cd "$(cat "$fake/pwd")" && pwd -P)
	case $cfg in /*) abs=$cfg ;; *) abs=$dir/$cfg ;; esac
	[ "$(cd "$(dirname "$abs")" && pwd -P)/$(basename "$abs")" = "$root/.devloop.yaml" ] || fail "devloop's config is $cfg from $dir, not the root .devloop.yaml"
	echo "ok: make dev runs devloop -c on the root .devloop.yaml"
	;;
config-rules)
	# The root .devloop.yaml has a rule for each of the five demos the issue
	# lists, and something in it watches Go files.
	f=.devloop.yaml
	[ -f "$f" ] || fail "no .devloop.yaml at the repo root"
	grep -q '^rules:' "$f" || fail "$f has no top-level rules:"
	n=$(grep -cE '^[[:space:]]*-[[:space:]]+name:' "$f")
	echo "$f has $n rules"
	[ "$n" -ge 5 ] || fail "$f has $n rules, want one per demo (5)"
	grep -qE '\*\.go|\.go"|\.go'"'" "$f" || fail "$f watches no Go files"
	echo "ok: $n rules, and Go files are watched"
	;;
docs-page)
	# CLAUDE.md points at a page in docs/ about make dev and .devloop.yaml.
	for p in $(grep -oE 'docs/[A-Za-z0-9_./-]+\.md' CLAUDE.md | sort -u); do
		[ -f "$p" ] || continue
		if grep -q 'make dev' "$p" && grep -q '\.devloop\.yaml' "$p"; then
			echo "ok: CLAUDE.md points at $p, which covers make dev and .devloop.yaml"
			exit 0
		fi
	done
	fail "CLAUDE.md points at no docs/ page that mentions both 'make dev' and '.devloop.yaml'"
	;;
*)
	echo "usage: $0 needs-devloop|runs-devloop|config-rules|docs-page" >&2
	exit 2
	;;
esac
