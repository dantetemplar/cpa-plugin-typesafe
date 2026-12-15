//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// lockFileExclusive takes an exclusive advisory lock on file, blocking until it
// is available. It returns a function that releases the lock.
func lockFileExclusive(file *os.File) (func(), error) {
	for {
		errLock := syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if errors.Is(errLock, syscall.EINTR) {
			continue
		}
		if errLock != nil {
			return nil, errLock
		}
		break
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}, nil
}
