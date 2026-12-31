//go:build unix

package folder

import "golang.org/x/sys/unix"

// writable reports a folder this process may make a file in.
func writable(root string) bool {
	return unix.Access(root, unix.W_OK|unix.X_OK) == nil
}
