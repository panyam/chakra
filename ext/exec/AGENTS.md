# ext/exec — read before editing here

`README.md` has the options and the security model.

- **An exec command's `argv[0]` resolves from the launching process, not the workspace root.**
  `exec` looks it up on PATH at construction, and `shell` looks it up on the same PATH per call. So
  `scripts/foo.sh` only works if agentchat was started in the repo. Write `["sh", "scripts/foo.sh"]`
  instead. `sh` is on PATH, and the script path is an argument, resolved against the command's `Dir`
  (the first root).
- **A pty behaves differently on macOS and Linux**, so an `ext/exec` tty test can pass locally and
  fail in CI (NOTES.md, Testing). Run that module on Linux with Docker, from the worktree:
  `docker run --rm --init -v ~/newstack:/src/newstack:ro -v ~/go/pkg/mod:/go/pkg/mod:ro -e GOFLAGS=-mod=mod
  -e GOPROXY=off -w /src/newstack/chakra/<branch>/ext/exec golang:1.27.5 go test -race ./...`
  Keep `--init`. Without it nothing reaps orphans in the container, and
  `TestATimeoutKillsTheWholeProcessTree` sees a zombie grandchild as alive and fails.
- **A sandbox backend is only checked by a tagged live test.** `ext/exec`'s unit tests cover the
  profile and the bwrap argv, but **nothing in CI exercises a real sandbox**. Before believing a
  backend change, run `go test -tags exec_live ./...` in that module on macOS, and
  `make exec-linux-live` for bwrap on Linux. The live test caught two real bugs that the unit tests
  could not.
- **A short timeout also covers the process's start.** On a busy machine a command can be killed
  before it prints, so a test that expects output from it fails (#592). Try a longer timeout only
  when nothing was printed, as `TestRunCommandKeepsOutputOnTimeout` does.
