package ggcef

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// released waits until no file in a closed profile's directory is open. Chromium
// closes its databases on threads of their own and does not tell when it has. A profile
// that is opened before that goes without those that are still open.
func released(ctx context.Context, dir string) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil // Chromium may still be tidying up
		}
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		for {
			// Shared with nobody, which fails while somebody has it.
			h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
			if err == nil {
				return windows.CloseHandle(h)
			}
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				return nil
			}
			select {
			case <-time.After(5 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	})
}
