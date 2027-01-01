//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package term

import "os"

// IsTerminal reports whether f is a terminal. Here gotero cannot tell one from
// a pipe, so it never prompts for a choice and cannot hide input.
func IsTerminal(*os.File) bool { return false }

// HideEcho does nothing here and reports that it could not.
func HideEcho(*os.File) (restore func(), ok bool) { return func() {}, false }
