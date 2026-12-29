// Package workspacelock gives one Dex process exclusive use of a data directory.
package workspacelock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func Acquire(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open workspace directory: %w", err)
	}
	defer root.Close()
	lock, err := root.OpenFile(".dex.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open workspace lock: %w", err)
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		closeErr := lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(fmt.Errorf("workspace is already open in Dex: %s: %w", dir, err), closeErr)
		}
		return nil, errors.Join(fmt.Errorf("lock workspace: %w", err), closeErr)
	}
	return lock, nil
}

func Release(file *os.File) error {
	// Unlock before close. A concurrent fork can hold the descriptor until exec.
	return errors.Join(syscall.Flock(int(file.Fd()), syscall.LOCK_UN), file.Close())
}
