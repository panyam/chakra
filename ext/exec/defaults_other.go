//go:build !darwin

package exec

// DefaultWritePaths lists the caches a build or test command writes to outside
// the workspace. Without them a sandboxed `go test` fails on its build cache
// before it compiles anything. The list is per platform. Linux keeps caches
// under XDG's ~/.cache, the Go build cache included, and has no /private.
var DefaultWritePaths = []string{
	"$TMPDIR",
	"/tmp",
	"/var/tmp",
	"$HOME/.cache",
	"$HOME/go/pkg/mod",
	"$HOME/.cargo/registry",
	"$HOME/.npm",
}
