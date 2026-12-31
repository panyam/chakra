//go:build !unix

package main

import (
	"errors"
	osexec "os/exec"
)

// canDetach is false, since profiles take no lock here and so can't tell
// whether a server runs.
const canDetach = false

func detach(*osexec.Cmd) {}

func terminate(int) error { return errors.ErrUnsupported }
