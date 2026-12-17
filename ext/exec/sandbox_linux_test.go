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
