#!/usr/bin/env bash
# All of CI, in one place, so GitHub's runs and local runs run the same commands
# (panyam/ci-actions local-ci). Each job in .github/workflows/test.yml sets up tools and runs one
# `make ci-<group>`, named after the job. `make ci` runs every group, one after another.
# CI_JOBS=2 runs them at once.
#
#   scripts/ci.sh gates          the structural gates: binaries, extension isolation, split pins
#   scripts/ci.sh static         formatting, tagged pins, vet, api.txt, the docs site
#   scripts/ci.sh test           every module's tests
#   scripts/ci.sh test-web       the workflows check and the web frontend's unit tests
#   scripts/ci.sh test-web-e2e   the web frontend's browser checks, on free ports, and the packed
#                                @panyam/chakra-web client against a live server
#   scripts/ci.sh test-examples  the BIRD slice, then every example and the Python tests
#   scripts/ci.sh all            every group
#
# SHARD=i/n runs one shard of test or test-examples, split by package (scripts/shard.py). GitHub
# gives each shard a machine. The other groups ignore it.
#
# Each step prints `ci: <step> start`, then `ci: <step> pass|FAIL, <details>`, with its output in
# $log_dir/<step>.log. A failed step doesn't stop the others; the script exits 1 at the end. The
# run ends with one `local-ci-summary:` line, also written to $GITHUB_STEP_SUMMARY on GitHub.
set -uo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
# A run from a git hook inherits GIT_DIR, which would point git in the steps below at this repo.
# shellcheck disable=SC2046
unset $(git rev-parse --local-env-vars)

groups_all=(gates static test test-web test-web-e2e test-examples)
group=${1:-all}
case " all ${groups_all[*]} " in *" $group "*) ;; *) echo "usage: $0 [all|${groups_all[*]// /|}]" >&2; exit 2 ;; esac

log_dir=${LOCAL_CI_ARTIFACTS:-$(mktemp -d)}
mkdir -p "$log_dir"

# A step can run in a background lane, so each one adds a line to these files.
state=$(mktemp -d)
touch "$state/steps" "$state/failed"

# Every run has its own checkout, and go's build cache keys a package by its folder. -trimpath
# takes the folder out of the key, so a run reuses what earlier runs compiled.
export GOFLAGS="${GOFLAGS:+$GOFLAGS }-trimpath"

# CI_JOBS is how many modules a step runs at once, and above 1 the groups run at once too. It is 1
# by default: with 2, examples/coding-agent went over its 5-minute limit on 18 cores (#818). CI_SLOTS
# is how many modules run at once on the whole machine, across branches. Each go command also
# starts one process per core by default, and -p keeps it to a quarter of them.
cores=$(getconf _NPROCESSORS_ONLN)
jobs=${CI_JOBS:-1}
if [ "$jobs" -gt 1 ]; then
  export CI_SLOTS=${CI_SLOTS:-$((cores / 3))}
  export GOFLAGS="$GOFLAGS -p=$((cores / 4))"
fi

# CI runs every test (-count=1) with -v, so the summary can count them.
gotestflags='-v -race -count=1 -timeout 300s'

# step <name> <command...>: runs it with its output in $log_dir/<name>.log, and prints one line.
step() {
  local name=$1 start=$SECONDS
  shift
  echo "$name" >>"$state/steps"
  echo "ci: $name start"
  if "$@" >"$log_dir/$name.log" 2>&1; then
    echo "ci: $name pass, $((SECONDS - start))s"
  else
    echo "ci: $name FAIL, $((SECONDS - start))s. Log: $log_dir/$name.log" >&2
    { grep -E '^(FAIL|--- FAIL|panic:)' "$log_dir/$name.log" || tail -20 "$log_dir/$name.log"; } | head -20 | sed 's/^/  /' >&2
    # On GitHub the log folder goes away with the runner, so the whole log goes in the job output.
    [ -z "${GITHUB_ACTIONS:-}" ] || cat "$log_dir/$name.log" >&2
    echo "$name" >>"$state/failed"
  fi
}

# lanes <function>...: runs the functions at the same time, or in order when jobs is 1. Two lanes
# must not write the same files. Both web groups install into one node_modules, so they share one.
lanes() {
  local f pids=""
  for f in "$@"; do
    if [ "$jobs" -gt 1 ]; then
      "$f" &
      pids="$pids $!"
    else
      "$f"
    fi
  done
  # shellcheck disable=SC2086 # a list of pids
  [ -z "$pids" ] || wait $pids
}

free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'; }

# A split pin means the lower modules silently build against the higher version (MVS), so
# dep-consistency catches it on the PR that introduces it.
group_gates() {
  step no-binaries scripts/local-ci check-binaries
  step ext-isolation sh scripts/check-ext-isolation.sh
  step dep-consistency python3 scripts/check_dep_consistency.py
}

group_static() {
  step check-fmt make check-fmt
  step tagged-requires python3 scripts/check_tagged_requires.py
  step api-report make api-report
  step vet env SHARD= make vet
  step docsite-exercise make docsite-exercise
}

group_test() { step module-tests make test JOBS="$jobs" GOTESTFLAGS="$gotestflags"; }

# check-workflows compares the Node major the workflows set up with this machine's, so it runs in
# the job that sets up Node.
group_test_web() {
  step check-workflows scripts/local-ci check-workflows
  step web-unit-tests make test-web
}

# Playwright starts the e2e server and the two app servers on these ports (playwright.config.ts).
group_test_web_e2e() {
  step web-e2e env E2E_PORT="$(free_port)" E2E_PAGES_PORT="$(free_port)" \
    E2E_ROOMS_APP_PORT="$(free_port)" E2E_ROOMS_AGENT_PORT="$(free_port)" \
    E2E_COPILOT_APP_PORT="$(free_port)" E2E_COPILOT_AGENT_PORT="$(free_port)" \
    make test-web-e2e
  step web-client-acceptance make test-web-client
}

# The analyst's bird ladder reads a slice of BIRD mini-dev (#425), and BIRD_REQUIRED makes its test
# fail rather than skip without it. Only the shard with the analyst needs it.
group_test_examples() {
  if [ -z "${SHARD:-}" ] || make -s shard-packages | grep -qx examples/agents/analyst; then
    step fetch-bird make -C examples/agents/analyst fetch-bird
  fi
  step example-tests env BIRD_REQUIRED=1 make test-examples JOBS="$jobs" GOTESTFLAGS="$gotestflags"
}

run_group() {
  case "$1" in
    gates) group_gates ;;
    static) group_static ;;
    test) group_test ;;
    test-web) group_test_web ;;
    test-web-e2e) group_test_web_e2e ;;
    test-examples) group_test_examples ;;
  esac
}

web_groups() {
  group_test_web
  group_test_web_e2e
}

echo "ci: $group${SHARD:+ shard $SHARD} (logs in $log_dir, $jobs modules at a time)"
if [ "$group" = all ]; then
  group_gates
  lanes group_static group_test group_test_examples web_groups
else
  run_group "$group"
fi

# make ci leaves the tracked files as it found them.
dirty=$(git status --porcelain)
if [ -n "$dirty" ]; then
  echo "ci: the run left the tree dirty:" >&2
  echo "$dirty" | sed 's/^/  /' >&2
  echo clean-tree >>"$state/failed"
fi

go_tests=$(cat "$log_dir"/*.log 2>/dev/null | grep -cE '^[[:space:]]*--- PASS' || true)
go_pkgs=$(cat "$log_dir"/*.log 2>/dev/null | grep -cE '^ok[[:space:]]' || true)
steps=$(wc -l <"$state/steps" | tr -d ' ')
failed_steps=$(tr '\n' ' ' <"$state/failed" | sed 's/ $//')
line="local-ci-summary: $group${SHARD:+ shard $SHARD}: $steps steps, $go_tests Go tests passed in $go_pkgs packages"
[ -z "$failed_steps" ] || line="$line, FAILED: $failed_steps"
echo "$line"
[ -z "${GITHUB_STEP_SUMMARY:-}" ] || echo "$line" >>"$GITHUB_STEP_SUMMARY"
[ -z "$failed_steps" ]
