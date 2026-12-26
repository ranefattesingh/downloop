package engine

import (
	"errors"
	"os"
	"path/filepath"

	"downloop/internal/sys"
)

// Until version 1.0 this program was called Lanehaul. These are the names that its users still have on disk.
const oldName, oldPart = "lanehaul", ".lanehaul-"

// OldHome is the folder of a Lanehaul whose downloads and settings this program has not taken over yet, or "".
func OldHome(home string) string {
	if os.Getenv("DOWNLOOP_HOME") != "" || exists(filepath.Join(home, "state.json")) {
		return ""
	}
	if old := filepath.Join(filepath.Dir(home), oldName); exists(filepath.Join(old, "state.json")) {
		return old
	}
	return ""
}

// Adopt takes over the folder. Lanehaul must not be running.
func Adopt(old, home string) error {
	if err := os.Remove(home); err != nil && !errors.Is(err, os.ErrNotExist) { // only an empty folder can go
		return err
	}
	if err := os.Rename(old, home); err != nil {
		return err
	}
	sys.ForgetAutostart(oldName)
	return nil
}
