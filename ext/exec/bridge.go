package exec

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	osexec "os/exec"
	"os/signal"
	"sync"
	"syscall"
)

// bridgeSentinel marks a re-execution of the host binary as the bridge. It
// travels in argv for the reason helperSentinel does in the tests: the
// environment is inherited, so an env switch would also reach the command.
const bridgeSentinel = "__chakra_exec_bridge__"

var (
	bridgeMu   sync.Mutex
	bridgeSelf string
)

// HandleBridge lets this program act as the network bridge for commands under
// bwrap. Call it first thing in main, before flags are parsed.
//
// A command under bwrap has a network namespace of its own, so it can't reach
// Config.Network's proxy on the host's loopback. bwrap therefore starts this
// program again inside the sandbox, as the bridge. The bridge listens on the
// namespace's loopback at the proxy's address, forwards each connection to
// the proxy's Unix socket, and runs the command as its child.
//
// In that copy, HandleBridge runs the bridge and exits with the command's
// exit code. In every other run it only records this binary's path and
// returns. NewSource refuses Network under bwrap until it has been called, so
// a program that never calls it gets an error at startup rather than bwrap
// starting it with arguments it doesn't parse.
//
// It does nothing useful off Linux, and is safe to call everywhere.
func HandleBridge() {
	if len(os.Args) > 1 && os.Args[1] == bridgeSentinel {
		os.Exit(runBridge(os.Args[2:]))
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	bridgeMu.Lock()
	bridgeSelf = self
	bridgeMu.Unlock()
}

// bridgeBinary is the path HandleBridge recorded, or "" if it never ran.
func bridgeBinary() string {
	bridgeMu.Lock()
	defer bridgeMu.Unlock()
	return bridgeSelf
}

// bridgeArgv is what bwrap runs instead of argv: the bridge, which then runs
// argv. sock is the proxy's Unix socket and addr the address the command's
// proxy variables point at.
func bridgeArgv(self, sock, addr string, argv []string) []string {
	return append([]string{self, bridgeSentinel, sock, addr, "--"}, argv...)
}

// runBridge serves args, which are "<sock> <addr> -- <argv...>", and returns
// the exit code. 125 means the bridge itself failed and 127 that the command
// wasn't found, as with env(1).
//
// A detached command's wrapper writes its exit code to fd 3. The command
// inherits that descriptor through the bridge, because Go leaves open any
// inherited descriptor without close-on-exec.
func runBridge(args []string) int {
	if len(args) < 4 || args[2] != "--" {
		fmt.Fprintln(os.Stderr, "chakra exec bridge: want <sock> <addr> -- <command...>")
		return 125
	}
	sock, addr, argv := args[0], args[1], args[3:]
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "chakra exec bridge:", err)
		return 125
	}
	defer ln.Close()
	go bridgeServe(ln, sock)

	path, err := osexec.LookPath(argv[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "chakra exec bridge:", err)
		return 127
	}
	cmd := osexec.Command(path, argv[1:]...)
	cmd.Args = argv
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr

	// Every signal this package sends goes to the process group, and a
	// terminal's Ctrl-C goes to the foreground group. The command is in the
	// same group, so it gets each one already. The bridge catches them only so
	// it outlives the command and passes its exit code back. Forwarding them
	// would deliver each one twice.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "chakra exec bridge:", err)
		return 125
	}
	err = cmd.Wait()
	var ee *osexec.ExitError
	if err != nil && !errors.As(err, &ee) {
		fmt.Fprintln(os.Stderr, "chakra exec bridge:", err)
		return 125
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// bridgeServe forwards each connection on ln to the Unix socket.
func bridgeServe(ln net.Listener, sock string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			up, err := net.Dial("unix", sock)
			if err != nil {
				return
			}
			defer up.Close()
			done := make(chan struct{}, 2)
			go func() { io.Copy(up, c); closeWrite(up); done <- struct{}{} }()
			go func() { io.Copy(c, up); closeWrite(c); done <- struct{}{} }()
			<-done
			<-done
		}()
	}
}
