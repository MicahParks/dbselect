package config

import (
	"os"

	"golang.org/x/sys/windows"
)

// lock waits for the file's lock, which goes with the handle. It is on a byte past the end, which nothing reads.
func lock(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{OffsetHigh: 1})
}
