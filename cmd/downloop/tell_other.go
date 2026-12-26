//go:build !windows && (!linux || server)

package main

import (
	"os/exec"
	"strconv"
)

// tell shows a message before there is a window.
func tell(text string) {
	_ = exec.Command("osascript", "-e", "display dialog "+strconv.Quote(text)+` buttons {"OK"} with title "`+title+`"`).Run()
}
