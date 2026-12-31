package exec

import (
	"bytes"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// defaultSandbox picks the bubblewrap backend on Linux (#32).
func defaultSandbox() Sandbox { return bwrap{} }

// bwrap confines a command with bubblewrap, which most tools in this space
// delegate to. It builds a mount namespace where the whole filesystem is
// read-only, the write paths are writable, and the denied paths are hidden.
// Unless the policy allows the network, the command also gets a network
// namespace of its own, with nothing in it but a loopback no other process
// shares.
//
// That last part differs from sandbox-exec. There a command can reach the
// host's loopback, so it can talk to a dev server another command started,
// or to NetworkConfig's egress proxy. Here it can't. With a NetworkConfig,
// bwrap runs the bridge (see HandleBridge) in front of the command, and the
// bridge carries the proxy's address to its Unix socket.
type bwrap struct{}

func (bwrap) Name() string { return "bwrap" }

// Available finds bwrap on PATH and runs it once with the flags Confine uses.
// The error names the cause, since each one has a different fix: install
// bubblewrap, or allow unprivileged user namespaces (an AppArmor rule on
// Ubuntu 24.04, or a container started without the capabilities).
func (bwrap) Available() error {
	path, err := osexec.LookPath("bwrap")
	if err != nil {
		return fmt.Errorf("bwrap is not on PATH; install bubblewrap: %w", err)
	}
	probe := osexec.Command(path, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--unshare-net", "--die-with-parent", "true")
	var stderr bytes.Buffer
	probe.Stderr = &stderr
	if err := probe.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "namespace") || strings.Contains(msg, "Operation not permitted") {
			return fmt.Errorf("bwrap can't create namespaces here (%s); allow unprivileged user namespaces, or in a container add SYS_ADMIN and NET_ADMIN with seccomp unconfined", msg)
		}
		return fmt.Errorf("bwrap failed a probe run: %s: %w", msg, err)
	}
	return nil
}

// Confine re-points cmd at bwrap. Mounts apply in order, so a denied path
// inside a write path stays hidden.
func (bwrap) Confine(cmd *osexec.Cmd, p Policy) error {
	path, err := osexec.LookPath("bwrap")
	if err != nil {
		return err
	}
	args := bwrapArgs(p, path)
	if bridged(p) {
		self := bridgeBinary()
		if self == "" {
			return errNetworkConfigUnderBwrap
		}
		cmd.Args = append(args, bridgeArgv(self, p.ProxySocket, p.ProxyAddr, cmd.Args)...)
	} else {
		cmd.Args = append(args, cmd.Args...)
	}
	cmd.Path = path
	return nil
}

// bridged reports whether a command under p reaches the proxy through the
// bridge. A command with AllowNetwork shares the host's network and reaches
// the proxy directly.
func bridged(p Policy) bool { return p.ProxySocket != "" && !p.AllowNetwork }

// bwrapArgs builds bwrap's argv for p, ending in "--". A write path that
// doesn't exist is skipped, since bwrap can't bind it. A denied directory is
// covered by an empty tmpfs, and a denied file by /dev/null.
func bwrapArgs(p Policy, path string) []string {
	args := []string{path, "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc"}
	for _, w := range p.Write {
		if info, err := os.Stat(w); err == nil && info.IsDir() {
			args = append(args, "--bind", w, w)
		}
	}
	// A mount can't be moved or deleted, so each directory above a guarded path
	// is mounted on itself.
	for _, d := range guardedParents(p.DenyWrite, p.Write) {
		if !slices.Contains(p.Write, d) {
			args = append(args, "--bind", d, d)
		}
	}
	for _, d := range p.DenyWrite {
		_, err := os.Stat(d)
		switch {
		case err == nil:
			args = append(args, "--ro-bind", d, d)
		case filepath.Base(d) == "hooks":
			// A repository can have no hooks directory, and a command could
			// make one.
			args = append(args, "--tmpfs", d, "--remount-ro", d)
		}
	}
	for _, d := range p.DenyRead {
		info, err := os.Stat(d)
		switch {
		case err != nil:
		case info.IsDir():
			args = append(args, "--tmpfs", d)
		default:
			args = append(args, "--ro-bind", "/dev/null", d)
		}
	}
	if bridged(p) {
		// Binding the socket's directory keeps it reachable when a denied
		// path above it was covered by a tmpfs.
		dir := filepath.Dir(p.ProxySocket)
		args = append(args, "--ro-bind", dir, dir)
	}
	if !p.AllowNetwork {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--die-with-parent")
	if p.Dir != "" {
		args = append(args, "--chdir", p.Dir)
	}
	return append(args, "--")
}
