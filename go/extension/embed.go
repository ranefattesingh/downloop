// Package extension carries the browser extension inside the program, so every install has it.
package extension

import (
	"embed"
	"io/fs"
	"os"
	"path/filepath"
)

//go:embed *.js *.html *.css manifest.json icons
var files embed.FS

// Unpack writes the extension to dir, where a browser can load it.
func Unpack(dir string) error {
	return fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		raw, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, raw, 0o644)
	})
}
