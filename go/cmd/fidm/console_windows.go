package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// The program is built without a console window. When it is started from a terminal, write there.
func init() {
	if st, err := os.Stdout.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 && os.Stdout.Fd() != 0 {
		return // already sent to a file or pipe
	}
	attach := windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")
	if ok, _, _ := attach.Call(uintptr(^uint32(0))); ok == 0 {
		return
	}
	if out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0); err == nil {
		os.Stdout, os.Stderr = out, out
	}
}
