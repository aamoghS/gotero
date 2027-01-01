//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package term

import "syscall"

const (
	getTermios = syscall.TIOCGETA
	setTermios = syscall.TIOCSETA
)
