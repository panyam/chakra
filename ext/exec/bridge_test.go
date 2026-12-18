package exec

import (
	"net"
	"os"
	"strings"
	"testing"
)

// runBridgeCapturing runs the bridge in this process and returns its exit
// code and what the command printed.
func runBridgeCapturing(t *testing.T, args []string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = f
	code := runBridge(args)
	os.Stdout = old
	b, _ := os.ReadFile(f.Name())
	return code, string(b)
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// The command sees a proxy on loopback. The bridge carries that connection to
// the proxy's Unix socket, and the proxy decides the host as usual.
func TestBridgeCarriesTheCommandsTrafficToTheSocket(t *testing.T) {
	ok := okServer(t, "reached the allowed host")
	fakeHosts(t, map[string]string{"allowed.test": ok.Listener.Addr().String(), "blocked.test": ok.Listener.Addr().String()})
	e := startEgress(t, NetworkConfig{Allow: []string{"allowed.test"}})
	sock, err := e.listenUnix()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ url, want string }{
		{"http://allowed.test/", "200 reached the allowed host"},
		{"http://blocked.test/", "403 chakra: this host isn't on the network allowlist"},
	} {
		addr := freeAddr(t)
		t.Setenv("HTTP_PROXY", "http://"+addr)
		code, out := runBridgeCapturing(t, append([]string{sock, addr, "--"}, helperArgv(t, "proxyget", tc.url)...))
		if code != 0 || !strings.Contains(out, tc.want) {
			t.Errorf("%s: exit %d, output %q, want %q", tc.url, code, out, tc.want)
		}
	}
}

func TestBridgeReturnsTheCommandsExitCode(t *testing.T) {
	sock := "/nonexistent.sock"
	if code, _ := runBridgeCapturing(t, append([]string{sock, freeAddr(t), "--"}, helperArgv(t, "fail")...)); code != 3 {
		t.Errorf("a command exiting 3: bridge exited %d", code)
	}
	if code, _ := runBridgeCapturing(t, []string{sock, freeAddr(t), "--", "no-such-command-533"}); code != 127 {
		t.Errorf("a missing command: bridge exited %d, want 127", code)
	}
	if code, _ := runBridgeCapturing(t, []string{sock, freeAddr(t)}); code != 125 {
		t.Errorf("no command: bridge exited %d, want 125", code)
	}
}

func TestBridgeArgvWrapsTheCommand(t *testing.T) {
	got := strings.Join(bridgeArgv("/bin/agentchat", "/tmp/s/proxy.sock", "127.0.0.1:4000", []string{"curl", "-s", "x"}), " ")
	want := "/bin/agentchat " + bridgeSentinel + " /tmp/s/proxy.sock 127.0.0.1:4000 -- curl -s x"
	if got != want {
		t.Errorf("bridgeArgv = %q, want %q", got, want)
	}
}
