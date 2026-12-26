package sys

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
