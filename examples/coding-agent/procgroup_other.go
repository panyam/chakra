//go:build !unix

package main

import "os/exec"

// ownGroup does nothing here: the context's cancel kills only cmd.
func ownGroup(*exec.Cmd) {}
