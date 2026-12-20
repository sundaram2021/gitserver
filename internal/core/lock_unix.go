//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package core

import (
	"fmt"
	"os"
	"syscall"
)

// Keep the inode stable. Removing and re-creating a lock file can let two
// processes lock different inodes. A directory lock dies with its owner.
func acquireWriter(dir string) (func(), error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock repository: %w", err)
	}
	return func() { f.Close() }, nil
}
