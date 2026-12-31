package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	osexec "os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/panyam/chakra/surfaces/profiles"
)

// serverFlags are the persistent flags that agentweb has too, with the same
// meaning. agentchat up passes them on to the server that it starts.
var serverFlags = map[string]bool{
	"profile": true, "config": true, "active": true, "model": true, "session-store": true,
	"workspace": true, "workspace-config": true, "no-checkpoint": true, "checkpoint-store": true, "preset": true,
	"memory": true, "memory-inject-summary": true, "memory-summary-max-items": true, "memory-summary-max-chars": true,
	"memory-embed-model": true, "memory-embed-url": true, "memory-embed-api-key-env": true, "memory-embed-dim": true,
	"memory-inject-recall": true, "memory-recall-top-k": true, "memory-recall-min-score": true,
	"compact-tokens": true, "compact-keep-recent": true, "exporter": true, "otlp-endpoint": true,
	"addr": true,
}

// useProfile gives v the profile's values, below the flags and the
// environment and above the flags' defaults. With no profile it does nothing.
func useProfile(v *viper.Viper) error {
	p, err := profiles.Open(v.GetString("profile"))
	if p == nil || err != nil {
		return err
	}
	values, err := p.Flags()
	if err != nil {
		return err
	}
	note, err := p.Use()
	if err != nil {
		return err
	}
	if note != "" {
		fmt.Fprintln(os.Stderr, "note:", note)
	}
	m := map[string]any{}
	for name, value := range values {
		m[name] = value
	}
	return v.MergeConfigMap(m)
}

// needProfile is the profile that up or down works on.
func needProfile(v *viper.Viper, command string) (*profiles.Profile, error) {
	if !canDetach {
		return nil, fmt.Errorf("agentchat %s works on macOS and Linux only. Run agentweb --profile and agentchat --connect instead", command)
	}
	p, err := profiles.Open(v.GetString("profile"))
	if err == nil && p == nil {
		err = fmt.Errorf("agentchat %s needs --profile, such as --profile work", command)
	}
	return p, err
}

// newUpCmd is `agentchat up`: attach to a profile's server, and start one in
// the background first if none runs.
func newUpCmd(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "up --profile <name or folder> [-- agentweb flags]",
		Short: "attach to a profile's server, and start it if none runs",
		Long: "up attaches to the server that runs a profile. If none runs, it starts agentweb in the background first.\n" +
			"Leaving the chat keeps the server and its sessions running. agentchat down stops it.\n" +
			"The server's own flags, such as --workspace and --active, go to the server that up starts. Flags after -- go to agentweb as they are.",
		RunE: func(cmd *cobra.Command, args []string) error {
			extra := args
			if n := cmd.ArgsLenAtDash(); n != 0 && len(args) > 0 {
				return fmt.Errorf("agentchat up takes no %q. Put agentweb's own flags after --", args[0])
			}
			serverArgs, err := splitUpFlags(cmd.Flags())
			if err != nil {
				return err
			}
			p, err := needProfile(v, "up")
			if err != nil {
				return err
			}
			// Only what was typed: an AGENTCHAT_ variable goes to no server.
			workspace, err := cmd.Flags().GetStringSlice("workspace")
			if err != nil {
				return err
			}
			s, err := up(p, workspace, append(serverArgs, extra...), cmd.OutOrStdout())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "agentchat: browser at %s\n", s.URL)
			v.Set("connect", s.URL)
			if v.GetString("token") == "" {
				v.Set("token", os.Getenv("AGENTWEB_ACCESS_TOKEN"))
			}
			ctx, cancel := context.WithCancel(cmd.Context())
			defer cancel()
			if err := runConnected(ctx, v); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "agentchat: the server keeps running at %s. To stop it: agentchat down%s\n", s.URL, p.Arg())
			return nil
		},
	}
	cmd.Flags().String("addr", "", "the address for a server that up starts, such as localhost:8098 (default :8090)")
	return cmd
}

// newDownCmd is `agentchat down`: stop a profile's server.
func newDownCmd(v *viper.Viper) *cobra.Command {
	return &cobra.Command{
		Use:   "down --profile <name or folder>",
		Short: "stop a profile's server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := needProfile(v, "down")
			if err != nil {
				return err
			}
			return down(p, cmd.OutOrStdout())
		},
	}
}

// splitUpFlags returns the typed flags that go to the server. It refuses the
// ones that neither the server nor the terminal would use.
func splitUpFlags(fl *pflag.FlagSet) (server []string, err error) {
	var bad []string
	fl.Visit(func(f *pflag.Flag) {
		switch {
		case serverFlags[f.Name]:
			values := []string{f.Value.String()}
			if list, ok := f.Value.(pflag.SliceValue); ok {
				values = list.GetSlice()
			}
			for _, value := range values {
				server = append(server, "--"+f.Name+"="+value)
			}
		case !connectFlags[f.Name] || f.Name == "connect":
			bad = append(bad, "--"+f.Name)
		}
	})
	if len(bad) > 0 {
		return nil, fmt.Errorf("agentchat up doesn't take %s. Put agentweb's own flags after --", strings.Join(bad, ", "))
	}
	return server, nil
}

// startTimeout is how long up waits for a server to listen. A server connects
// to its MCP servers first.
const startTimeout = time.Minute

// up returns the profile's running server, started with args if there was
// none. workspace is what --workspace said.
func up(p *profiles.Profile, workspace, args []string, out io.Writer) (*profiles.Server, error) {
	// A second terminal waits here until the first one's server listens.
	unlock, err := p.LockStart()
	if err != nil {
		return nil, err
	}
	defer unlock()
	// A server for another folder is an error here. The server's own claim
	// gives the note about a folder that used the sessions before, and up
	// shows it, since the server's output goes to a file.
	note, err := p.Use()
	if err != nil {
		return nil, err
	}
	if note != "" {
		fmt.Fprintln(out, "note:", note)
	}
	s, err := p.Running()
	if err != nil {
		return nil, err
	}
	if s == nil {
		fmt.Fprintf(out, "agentchat: starting a server for %s\n", p.Name)
		return start(p, args)
	}
	if err := sameSetup(p, s, workspace, args, out); err != nil {
		return nil, err
	}
	return wait(p, nil)
}

// sameSetup checks what the user asked for against the server that runs. A
// different workspace is an error, since the agent would edit other files. The
// other flags only get a note.
func sameSetup(p *profiles.Profile, s *profiles.Server, workspace, args []string, out io.Writer) error {
	want, err := profiles.Folders(workspace)
	if err != nil {
		return err
	}
	if len(want) > 0 && !slices.Equal(want, s.Workspace) {
		has := strings.Join(s.Workspace, ", ")
		if has == "" {
			has = "no folder"
		}
		return fmt.Errorf("the server for %s works on %s, not on %s. Stop it with \"agentchat down%s\", or set %s and --addr to run a second one",
			p.Name, has, strings.Join(want, ", "), p.Arg(), profiles.FolderEnv)
	}
	var unused []string
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--profile=") && !strings.HasPrefix(arg, "--workspace=") {
			unused = append(unused, arg)
		}
	}
	if len(unused) > 0 {
		fmt.Fprintf(out, "agentchat: the server already runs, so this does nothing: %s. In a session, /provider switches the model\n", strings.Join(unused, " "))
	}
	return nil
}

// agentwebPath finds the agentweb beside this program, where make install and
// make dogfood put both, or else the one on PATH.
func agentwebPath() (string, error) {
	if self, err := os.Executable(); err == nil {
		if beside := filepath.Join(filepath.Dir(self), "agentweb"); isFile(beside) {
			return beside, nil
		}
	}
	path, err := osexec.LookPath("agentweb")
	if err != nil {
		return "", errors.New("can't find agentweb beside agentchat or on PATH. In a chakra checkout, make install puts both in one folder")
	}
	return path, nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// start runs agentweb in the background, with its output in the profile's
// server.log, and returns once it listens.
func start(p *profiles.Profile, args []string) (*profiles.Server, error) {
	bin, err := agentwebPath()
	if err != nil {
		return nil, err
	}
	logPath := filepath.Join(p.State, "server.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	cmd := osexec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = log, log
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ended := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ended)
	}()
	s, err := wait(p, ended)
	if err != nil {
		b, _ := os.ReadFile(logPath)
		return nil, fmt.Errorf("%w. From %s:\n%s", err, logPath, tail(string(b), 20))
	}
	return s, nil
}

// wait returns the profile's server once it listens. ended, when set, is
// closed when the server that this process started exits.
func wait(p *profiles.Profile, ended <-chan struct{}) (*profiles.Server, error) {
	deadline := time.After(startTimeout)
	for {
		s, err := p.Running()
		if err != nil {
			return nil, err
		}
		if s != nil && s.URL != "" && answers(s.URL) {
			return s, nil
		}
		select {
		case <-ended:
			return nil, errors.New("the server stopped before it listened")
		case <-deadline:
			return nil, fmt.Errorf("the server doesn't listen after %s", startTimeout)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func answers(at string) bool {
	u, err := url.Parse(at)
	if err != nil {
		return false
	}
	c, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// stopTimeout is longer than agentweb's own drain of open requests.
const stopTimeout = 10 * time.Second

// down stops the profile's server and returns once it is gone.
func down(p *profiles.Profile, out io.Writer) error {
	s, err := p.Running()
	if err != nil {
		return err
	}
	if s == nil {
		fmt.Fprintf(out, "agentchat: no server is running for %s\n", p.Name)
		return nil
	}
	if err := terminate(s.PID); err != nil {
		return fmt.Errorf("stop the server (process %d): %w", s.PID, err)
	}
	for end := time.Now().Add(stopTimeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		now, err := p.Running()
		if err != nil {
			return err
		}
		if now == nil || now.PID != s.PID {
			fmt.Fprintf(out, "agentchat: stopped the server for %s at %s\n", s.Dir, s.URL)
			return nil
		}
	}
	return fmt.Errorf("the server (process %d) is still running after %s", s.PID, stopTimeout)
}
