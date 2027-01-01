package term

import (
	"os"
	"syscall"
)

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool {
	var mode uint32
	return syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode) == nil
}

// HideEcho stops the console showing what is typed until restore is called.
func HideEcho(f *os.File) (restore func(), ok bool) {
	const enableEchoInput = 0x4
	h := syscall.Handle(f.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) != nil {
		return func() {}, false
	}
	if done, _, _ := setConsoleMode.Call(uintptr(h), uintptr(mode&^enableEchoInput)); done == 0 {
		return func() {}, false
	}
	return func() { setConsoleMode.Call(uintptr(h), uintptr(mode)) }, true
}
