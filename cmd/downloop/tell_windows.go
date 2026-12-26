package main

import "golang.org/x/sys/windows"

// tell shows a message before there is a window.
func tell(text string) {
	body, _ := windows.UTF16PtrFromString(text)
	head, _ := windows.UTF16PtrFromString(title)
	_, _ = windows.MessageBox(0, body, head, windows.MB_OK|windows.MB_ICONINFORMATION|windows.MB_SETFOREGROUND)
}
