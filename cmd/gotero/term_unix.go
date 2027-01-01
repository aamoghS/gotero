//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func termios(f *os.File, request uintptr, t *syscall.Termios) bool {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(unsafe.Pointer(t)))
	return errno == 0
}

func isTerminal(f *os.File) bool {
	var t syscall.Termios
	return termios(f, getTermios, &t)
}

// hideEcho stops the terminal showing what is typed until restore is called.
func hideEcho(f *os.File) (restore func(), ok bool) {
	var old syscall.Termios
	if !termios(f, getTermios, &old) {
		return func() {}, false
	}
	quiet := old
	quiet.Lflag &^= syscall.ECHO
	if !termios(f, setTermios, &quiet) {
		return func() {}, false
	}
	return func() { termios(f, setTermios, &old) }, true
}
