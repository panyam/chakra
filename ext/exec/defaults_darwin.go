package exec

// DefaultWritePaths lists the caches a build or test command writes to outside
// the workspace. Without them a sandboxed `go test` fails on its build cache
// before it compiles anything. The list is per platform, since macOS keeps
// caches under ~/Library/Caches and its temp directories under /private.
var DefaultWritePaths = []string{
	"$TMPDIR",
	"/tmp",
	"/private/tmp",
	"/private/var/tmp",
	"$HOME/Library/Caches",
	"$HOME/.cache",
	"$HOME/go/pkg/mod",
	"$HOME/.cargo/registry",
	"$HOME/.npm",
}
