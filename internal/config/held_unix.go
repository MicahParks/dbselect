//go:build !windows

package config

import (
	"errors"
	"os"
	"syscall"
)

// lock waits for the file's lock, which goes with the last handle on the file.
func lock(file *os.File) error {
	for {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
