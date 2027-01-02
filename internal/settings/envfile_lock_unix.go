//go:build unix

package settings

import (
	"os"
	"syscall"
)

// lockExclusive takes a blocking advisory exclusive lock on f, so two herald
// processes never interleave an ENV writeback.
func lockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func unlockExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
