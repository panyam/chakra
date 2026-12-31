package exec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBwrapArgsMountInOrder(t *testing.T) {
	ws, cache, home := t.TempDir(), t.TempDir(), t.TempDir()
	ssh := filepath.Join(home, ".ssh")
	netrc := filepath.Join(home, ".netrc")
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(netrc, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	args := bwrapArgs(Policy{
		Write:    []string{ws, cache, filepath.Join(home, "missing")},
		DenyRead: []string{ssh, netrc, filepath.Join(home, ".aws")},
		Dir:      ws,
	}, "/usr/bin/bwrap")
	got := strings.Join(args, " ")
	want := "/usr/bin/bwrap --ro-bind / / --dev /dev --proc /proc" +
		" --bind " + ws + " " + ws + " --bind " + cache + " " + cache +
		" --tmpfs " + ssh + " --ro-bind /dev/null " + netrc +
		" --unshare-net --die-with-parent --chdir " + ws + " --"
	if got != want {
		t.Fatalf("args\n%s\nwant\n%s", got, want)
	}
}

func TestBwrapArgsKeepTheNetworkWhenAllowed(t *testing.T) {
	args := bwrapArgs(Policy{AllowNetwork: true}, "bwrap")
	if slices.Contains(args, "--unshare-net") {
		t.Errorf("AllowNetwork still unshared the network: %v", args)
	}
	if args[len(args)-1] != "--" {
		t.Errorf("args don't end in --: %v", args)
	}
}

// A command with the proxy runs under the bridge. The socket's directory is
// bound after the denied paths, so a tmpfs over a parent can't hide it.
func TestBwrapArgsBindTheProxySocket(t *testing.T) {
	sockDir := t.TempDir()
	sock := filepath.Join(sockDir, "proxy.sock")
	args := strings.Join(bwrapArgs(Policy{DenyRead: []string{filepath.Dir(sockDir)}, ProxyAddr: "127.0.0.1:4000", ProxySocket: sock}, "bwrap"), " ")
	want := "--tmpfs " + filepath.Dir(sockDir) + " --ro-bind " + sockDir + " " + sockDir + " --unshare-net"
	if !strings.Contains(args, want) {
		t.Errorf("args\n%s\nwant them to contain\n%s", args, want)
	}
	if args := bwrapArgs(Policy{AllowNetwork: true, ProxySocket: sock}, "bwrap"); slices.Contains(args, sockDir) {
		t.Errorf("a command with AllowNetwork got the socket bound: %v", args)
	}
}

// A guarded path is read-only inside the writable root, and the directory
// above it is a mount of its own, so it can't be moved.
func TestBwrapArgsGuardGit(t *testing.T) {
	ws := t.TempDir()
	dot := filepath.Join(ws, ".git")
	if err := os.Mkdir(dot, 0o755); err != nil {
		t.Fatal(err)
	}
	config, hooks := filepath.Join(dot, "config"), filepath.Join(dot, "hooks")
	if err := os.WriteFile(config, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	args := strings.Join(bwrapArgs(Policy{Write: []string{ws}, DenyWrite: []string{hooks, config}}, "bwrap"), " ")
	want := " --bind " + ws + " " + ws + " --bind " + dot + " " + dot +
		" --tmpfs " + hooks + " --remount-ro " + hooks + " --ro-bind " + config + " " + config + " --unshare-net"
	if !strings.Contains(args, want) {
		t.Errorf("args\n%s\nwant them to contain\n%s", args, want)
	}
}
