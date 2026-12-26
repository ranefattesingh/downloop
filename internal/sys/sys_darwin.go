package sys

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var scutilLine = regexp.MustCompile(`(?m)^\s*(\w+) : (\S+)\s*$`)

// Proxy uses the environment first, then the macOS network settings.
func Proxy(r *http.Request) (*url.URL, error) {
	if u, err := http.ProxyFromEnvironment(r); u != nil || err != nil {
		return u, err
	}
	host := r.URL.Hostname()
	if host == "localhost" || strings.HasPrefix(host, "127.") {
		return nil, nil
	}
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return nil, nil
	}
	v := map[string]string{}
	for _, m := range scutilLine.FindAllStringSubmatch(string(out), -1) {
		v[m[1]] = m[2]
	}
	kind := "HTTP"
	if r.URL.Scheme == "https" {
		kind = "HTTPS"
	}
	if v[kind+"Enable"] == "1" {
		return &url.URL{Scheme: "http", Host: v[kind+"Proxy"] + ":" + v[kind+"Port"]}, nil
	}
	if v["SOCKSEnable"] == "1" {
		return &url.URL{Scheme: "socks5", Host: v["SOCKSProxy"] + ":" + v["SOCKSPort"]}, nil
	}
	return nil, nil
}

func DownloadDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads")
}

// MarkDownloaded sets the quarantine flag, so Gatekeeper checks programs before their first run.
func MarkDownloaded(path, _ string) {
	flag := fmt.Sprintf("0081;%x;Downloop;", time.Now().Unix())
	_ = unix.Setxattr(path, "com.apple.quarantine", []byte(flag), 0)
}

func power(off bool) *exec.Cmd {
	if off {
		return exec.Command("osascript", "-e", `tell application "System Events" to shut down`)
	}
	return exec.Command("pmset", "sleepnow")
}

func reveal(path string) *exec.Cmd { return exec.Command("open", "-R", path) }
func open(path string) *exec.Cmd   { return exec.Command("open", path) }

// ForgetAutostart removes the entry that starts a program of that name with the computer.
func ForgetAutostart(name string) {
	if home, err := os.UserHomeDir(); err == nil {
		_ = os.Remove(filepath.Join(home, "Library", "LaunchAgents", name+".plist"))
	}
}
