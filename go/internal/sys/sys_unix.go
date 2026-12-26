//go:build !windows

package sys

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

func FreeSpace(dir string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

// Sparse is only needed on Windows; other systems leave holes by themselves.
func Sparse(*os.File) {}

// Background puts a helper in its own process group, so KillTree reaches its children too.
func Background(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func KillTree(c *exec.Cmd) error { return syscall.Kill(-c.Process.Pid, syscall.SIGTERM) }

func Shell(command string) *exec.Cmd { return exec.Command("/bin/sh", "-c", command) }
