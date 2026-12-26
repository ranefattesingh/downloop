package sys

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func Proxy(r *http.Request) (*url.URL, error) { return http.ProxyFromEnvironment(r) }

func DownloadDir() string {
	home, _ := os.UserHomeDir()
	if out, err := exec.Command("xdg-user-dir", "DOWNLOAD").Output(); err == nil {
		if p := strings.TrimSpace(string(out)); p != "" && p != home {
			return p
		}
	}
	return filepath.Join(home, "Downloads")
}

func MarkDownloaded(string, string) {}

func power(off bool) *exec.Cmd {
	if off {
		return exec.Command("systemctl", "poweroff")
	}
	return exec.Command("systemctl", "suspend")
}

func reveal(path string) *exec.Cmd { return exec.Command("xdg-open", filepath.Dir(path)) }
func open(path string) *exec.Cmd   { return exec.Command("xdg-open", path) }

// WatchClipboard calls f with the text of every copy until ctx ends. Wayland shows the clipboard only to the
// window in front, so this uses wl-paste, which desktops such as KDE and Sway let look at any time. It fails
// where that is not possible.
func WatchClipboard(ctx context.Context, f func(string)) error {
	tool := FindTool("wl-paste")
	if os.Getenv("WAYLAND_DISPLAY") == "" || tool == "" {
		return errors.ErrUnsupported
	}
	// "sensitive" marks what a password manager copied
	c := exec.CommandContext(ctx, tool, "--type", "text", "--watch", "sh", "-c",
		`[ "$CLIPBOARD_STATE" = sensitive ] || head -c 100001; printf '\0'`)
	Background(c)
	runtime.LockOSThread() // the next line ends wl-paste together with the thread that started it
	defer runtime.UnlockOSThread()
	c.SysProcAttr.Pdeathsig = syscall.SIGTERM
	c.Cancel = func() error { return KillTree(c) }
	out, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	in := bufio.NewScanner(out)
	in.Buffer(nil, 1<<20)
	in.Split(func(b []byte, end bool) (int, []byte, error) {
		if i := bytes.IndexByte(b, 0); i >= 0 {
			return i + 1, b[:i], nil
		}
		return 0, nil, nil
	})
	for in.Scan() {
		f(in.Text())
	}
	if err = errors.Join(in.Err(), KillTree(c), c.Wait()); ctx.Err() != nil {
		return nil
	}
	return errors.Join(errors.New("wl-paste ended"), err)
}

// ForgetAutostart removes the entry that starts a program of that name with the computer.
func ForgetAutostart(name string) {
	if dir, err := os.UserConfigDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, "autostart", name+".desktop"))
	}
}
