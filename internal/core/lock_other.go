//go:build !linux && !darwin && !dragonfly && !freebsd && !netbsd && !openbsd

package core

import (
	"fmt"
	"os"
	"path/filepath"
)

// Preserve the exclusive-file protocol on systems without flock.
func acquireWriter(dir string) (func(), error) {
	path := filepath.Join(dir, "write.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("cannot lock repository: %w", err)
	}
	f.Close()
	return func() { os.Remove(path) }, nil
}
