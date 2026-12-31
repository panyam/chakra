//go:build unix

package main

import (
	osexec "os/exec"
	"syscall"
)

// canDetach says whether up and down work here.
const canDetach = true

// detach gives cmd a session of its own, so Ctrl-C in this terminal, or
// closing it, doesn't stop cmd.
func detach(cmd *osexec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// terminate asks a process to stop, as Ctrl-C would.
func terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
