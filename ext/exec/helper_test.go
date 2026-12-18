package exec

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// helperSentinel marks a re-execution of this test binary as a test's child
// process.
//
// The mode travels in argv rather than in the environment. The child inherits
// the parent's environment, so an env switch would also turn the test process
// running the assertions into a helper.
const helperSentinel = "__mcpkit_exec_helper__"

// helperArgv builds an allowlist entry that runs this test binary in helper
// mode. ext/lsp re-executes its test binary the same way for its stub server.
// The trick needs nothing installed, and it behaves identically on every CI
// platform.
func helperArgv(t *testing.T, mode ...string) []string {
	t.Helper()
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{self, "-test.run=TestHelperProcess", "--", helperSentinel}, mode...)
}

// TestHelperProcess is the child. It exits before the testing package prints
// anything, so a test reading the command's output sees only what the mode
// wrote.
func TestHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, helperSentinel) {
		t.Skip("not running as a helper")
	}
	i := slices.Index(os.Args, helperSentinel)
	args := os.Args[i+1:]
	if len(args) == 0 {
		os.Exit(9)
	}

	switch args[0] {
	case "echo":
		// Joined with a separator so a test can tell one argument containing a
		// space from two arguments.
		fmt.Println(strings.Join(args[1:], "|"))

	case "fail-with":
		fmt.Fprintln(os.Stderr, strings.Join(args[1:], " "))
		os.Exit(1)

	case "fail":
		fmt.Fprintln(os.Stderr, "compile error: undefined: x")
		os.Exit(3)

	case "spam":
		n, _ := strconv.Atoi(args[1])
		fmt.Println("FIRST LINE")
		for i := 0; i < n; i++ {
			fmt.Printf("filler %06d\n", i)
		}
		fmt.Println("LAST LINE")

	case "spam-then-sleep":
		n, _ := strconv.Atoi(args[1])
		for i := 0; i < n; i++ {
			fmt.Printf("filler %06d\n", i)
		}
		d, _ := time.ParseDuration(args[2])
		time.Sleep(d)

	case "sleep":
		d, _ := time.ParseDuration(args[1])
		time.Sleep(d)

	case "spawn":
		child := osexec.Command(os.Args[0], "-test.run=TestHelperProcess", "--", helperSentinel, "sleep", "60s")
		if err := child.Start(); err != nil {
			os.Exit(8)
		}
		fmt.Println(child.Process.Pid)
		time.Sleep(60 * time.Second)

	case "daemon":
		// A command that starts a daemon and exits, as `nginx` does (#345). The
		// daemon leaves the process group and keeps this process's stdout. An
		// optional delay before the daemon starts stands in for a loaded runner.
		if len(args) > 2 {
			d, _ := time.ParseDuration(args[2])
			time.Sleep(d)
		}
		fmt.Println(startDaemon(args[1]))

	case "dial":
		conn, err := net.DialTimeout("tcp", args[1], 3*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dial failed:", err)
			os.Exit(6)
		}
		conn.Close()
		fmt.Println("connected")

	case "listen":
		// This mirrors a test suite using httptest. It serves on loopback from
		// inside the command, then dials itself.
		ln, err := net.Listen("tcp", args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, "listen failed:", err)
			os.Exit(7)
		}
		go func() {
			if c, err := ln.Accept(); err == nil {
				c.Close()
			}
		}()
		conn, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, "dial failed:", err)
			os.Exit(6)
		}
		conn.Close()
		fmt.Println("served")

	case "cwd":
		wd, _ := os.Getwd()
		fmt.Println(wd)

	case "touch":
		if err := os.WriteFile(args[1], []byte("x"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}

	case "prompt":
		// An interactive program. It asks, waits for a line, answers and exits.
		fmt.Println("name?")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Printf("hello %s\n", strings.TrimSpace(line))

	case "tick":
		// A dev server or a watcher. It prints until killed.
		for i := 0; ; i++ {
			fmt.Printf("tick %d\n", i)
			time.Sleep(50 * time.Millisecond)
		}

	case "staged":
		// Output that arrives between a model's collections. It prints each
		// word, then sleeps for the duration after it.
		for i := 1; i < len(args); i += 2 {
			fmt.Println(args[i])
			if i+1 < len(args) {
				d, _ := time.ParseDuration(args[i+1])
				time.Sleep(d)
			}
		}

	case "burst":
		// A large write right before exit, for the tty drain (#218).
		os.Stdout.Write([]byte(strings.Repeat("x", 256<<10) + "\nEND OF OUTPUT\n"))
	case "winsize-on-input":
		// Waits for a line, then reports the terminal's size then.
		bufio.NewReader(os.Stdin).ReadString('\n')
		rows, cols, err := pty.Getsize(os.Stdin)
		fmt.Printf("winsize=%dx%d err=%v\n", cols, rows, err)
	case "winsize":
		rows, cols, err := pty.Getsize(os.Stdin)
		fmt.Printf("winsize=%dx%d err=%v\n", cols, rows, err)
	case "isatty":
		fi, _ := os.Stdin.Stat()
		fmt.Printf("tty=%v\n", fi.Mode()&os.ModeCharDevice != 0)
	case "proxyget":
		// The default transport follows HTTP_PROXY, as curl and go mod do.
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, "get failed:", err)
			os.Exit(7)
		}
		b, _ := io.ReadAll(resp.Body)
		fmt.Printf("%d %s\n", resp.StatusCode, b)

	case "writefd":
		n, _ := strconv.Atoi(args[1])
		f := os.NewFile(uintptr(n), "fd")
		if _, err := f.WriteString(args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "write failed:", err)
			os.Exit(8)
		}

	case "getenv":
		fmt.Printf("%s=%s\n", args[1], os.Getenv(args[1]))

	case "read":
		b, err := os.ReadFile(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(5)
		}
		os.Stdout.Write(b)
	}
	os.Exit(0)
}
