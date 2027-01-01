//go:build !windows && !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd

package main

import "os"

// Here gotero cannot tell a terminal from a pipe, so it never prompts for a
// choice and cannot hide input.
func isTerminal(*os.File) bool { return false }

func hideEcho(*os.File) (restore func(), ok bool) { return func() {}, false }
