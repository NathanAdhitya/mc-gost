//go:build windows && !headless

package main

import (
	"os"
	"syscall"
)

// The release binary uses the Windows GUI subsystem. Attach to the parent
// console for `doctor` so its diagnostics are visible when launched from a
// terminal. This has no effect on the GUI path.
func init() {
	if len(os.Args) < 2 || os.Args[1] != "doctor" {
		return
	}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	attach := kernel32.NewProc("AttachConsole")
	_, _, _ = attach.Call(^uintptr(0)) // ATTACH_PARENT_PROCESS
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = f
		os.Stderr = f
	}
}
