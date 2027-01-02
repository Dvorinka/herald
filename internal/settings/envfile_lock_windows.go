//go:build windows

package settings

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockExclusive takes a blocking exclusive lock on the whole file. Windows has
// no syscall.Flock, so the release cross-build needs LockFileEx.
func lockExclusive(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, ^uint32(0), ^uint32(0), &windows.Overlapped{})
}

func unlockExclusive(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, ^uint32(0), ^uint32(0), &windows.Overlapped{})
}
