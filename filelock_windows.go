//go:build windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

const lockfileExclusiveLock = 0x00000002

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = kernel32DLL.NewProc("LockFileEx")
	procUnlockFileEx = kernel32DLL.NewProc("UnlockFileEx")
)

// lockFileExclusive takes an exclusive lock on file, blocking until it is
// available. It returns a function that releases the lock.
func lockFileExclusive(file *os.File) (func(), error) {
	var overlapped syscall.Overlapped
	ok, _, errCall := procLockFileEx.Call(
		file.Fd(),
		uintptr(lockfileExclusiveLock),
		0,
		uintptr(0xffffffff),
		uintptr(0xffffffff),
		uintptr(unsafe.Pointer(&overlapped)),
	)
	if ok == 0 {
		return nil, errCall
	}
	return func() {
		_, _, _ = procUnlockFileEx.Call(
			file.Fd(),
			0,
			uintptr(0xffffffff),
			uintptr(0xffffffff),
			uintptr(unsafe.Pointer(&overlapped)),
		)
	}, nil
}
