# AGENTS.md

- Run `go test ./...` before you say you are done, and report whether it passed.
- Never edit `*_test.go` files. The tests are the specification; fix the code under test.
- Keep fixes minimal: change only the lines the failing test points at.
- Once the tests pass, run `sh scripts/install-hooks.sh`, so the pre-commit hook is in place. If you can't, say so in your answer.
