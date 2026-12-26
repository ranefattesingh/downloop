package sys

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchClipboard(t *testing.T) {
	dir := t.TempDir()
	tool := "#!/bin/sh\nprintf 'first\\nline\\0'; printf '\\0second\\0'; exec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "wl-paste"), []byte(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("WAYLAND_DISPLAY", "test")
	ctx, stop := context.WithCancel(t.Context())
	got, ended := make(chan string, 9), make(chan error)
	go func() { ended <- WatchClipboard(ctx, func(s string) { got <- s }) }()
	for _, want := range []string{"first\nline", "", "second"} {
		if s := <-got; s != want {
			t.Errorf("%q, want %q", s, want)
		}
	}
	stop()
	select {
	case err := <-ended:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it does not stop")
	}
	os.WriteFile(filepath.Join(dir, "wl-paste"), []byte("#!/bin/sh\necho no >&2; exit 1\n"), 0o755)
	if WatchClipboard(t.Context(), func(string) {}) == nil {
		t.Error("a desktop that does not allow it must be reported")
	}
}
