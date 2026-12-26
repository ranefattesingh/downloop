//go:build !server

package main

import (
	"errors"
	"os/exec"

	"github.com/ebitengine/purego"
)

// checkSystem explains a missing web view, which would otherwise end the program without a word.
func checkSystem() error {
	if _, err := purego.Dlopen("libwebkitgtk-6.0.so.4", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err == nil {
		return nil
	}
	text := "WebKitGTK 6.0 is needed to show the window. Install it with one of:\n" +
		"  Fedora:         sudo dnf install webkitgtk6.0\n" +
		"  Debian, Ubuntu: sudo apt install libwebkitgtk-6.0-4\n" +
		"  Arch:           sudo pacman -S webkitgtk-6.0\n" +
		"  openSUSE:       sudo zypper install libwebkitgtk-6_0-4\n" +
		"Downloading in the terminal works without it: downloop -get <link>"
	tell(text)
	return errors.New(text)
}

// tell shows a message to people who started the program from a menu, before there is a window.
func tell(text string) {
	for _, c := range [][]string{{"kdialog", "--error", text}, {"zenity", "--error", "--no-markup", "--text", text}, {"notify-send", title, text}} {
		if p, err := exec.LookPath(c[0]); err == nil {
			_ = exec.Command(p, c[1:]...).Start() // for people who started it from a menu
			break
		}
	}
}
