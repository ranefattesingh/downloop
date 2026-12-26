// Package sys holds everything that differs between Linux, macOS and Windows.
package sys

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func PowerOff() error { return start(power(true)) }
func Suspend() error  { return start(power(false)) }

// Reveal shows a file in the system's file manager; Open opens it with its usual program.
func Reveal(path string) error { return start(reveal(path)) }
func Open(path string) error   { return start(open(path)) }

func start(c *exec.Cmd) error {
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

func toolDirs() []string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if runtime.GOOS != "windows" { // apps started from a dock or menu get a short PATH
		home, _ := os.UserHomeDir()
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local/bin"),
			filepath.Join(home, ".nix-profile/bin"))
	}
	return dirs
}

// FindTool locates a helper program on PATH, next to Downloop, or in the usual install folders.
func FindTool(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, d := range toolDirs() {
		if p, err := exec.LookPath(filepath.Join(d, name)); err == nil {
			return p
		}
	}
	return ""
}

// ToolEnv is the environment for helpers, so that yt-dlp finds ffmpeg where FindTool would.
func ToolEnv() []string {
	sep := string(os.PathListSeparator)
	return append(os.Environ(), "PATH="+os.Getenv("PATH")+sep+strings.Join(toolDirs(), sep))
}

// parseWindowsProxy reads "host:port" or "http=a:1;https=b:2;socks=c:3" and the bypass list.
func parseWindowsProxy(server, skip, scheme, host string) (*url.URL, error) {
	for _, s := range strings.Split(skip, ";") {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "<local>" && !strings.Contains(host, ".") {
			return nil, nil
		}
		if s == "" || s == "<local>" {
			continue
		}
		if ok, _ := filepath.Match(s, strings.ToLower(host)); ok {
			return nil, nil
		}
	}
	pick := map[string]string{}
	for _, part := range strings.Split(server, ";") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			pick[strings.ToLower(k)] = v
		} else if part != "" {
			pick["http"], pick["https"] = part, part
		}
	}
	addr, kind := pick[scheme], "http"
	if addr == "" {
		addr, kind = pick["socks"], "socks5"
	}
	if addr == "" {
		return nil, nil
	}
	if !strings.Contains(addr, "://") {
		addr = kind + "://" + addr
	}
	return url.Parse(addr)
}
