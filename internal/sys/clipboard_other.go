//go:build !linux

package sys

import (
	"context"
	"errors"
)

// WatchClipboard is not needed here: the window's own clipboard can be read at any time.
func WatchClipboard(context.Context, func(string)) error { return errors.ErrUnsupported }
