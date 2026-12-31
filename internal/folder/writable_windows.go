package folder

import (
	"os"
	"sync"
	"time"
)

var probed struct {
	sync.Mutex
	root string
	at   time.Time
	ok   bool
}

// writable reports a folder this process may make a file in. Only making one says so on Windows, whose access lists no
// call sums up, so the answer is kept for a minute.
func writable(root string) bool {
	probed.Lock()
	defer probed.Unlock()
	if probed.root == root && time.Since(probed.at) < time.Minute {
		return probed.ok
	}
	file, err := os.CreateTemp(root, ".dbselect-*.tmp")
	if err == nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}
	probed.root, probed.at, probed.ok = root, time.Now(), err == nil
	return probed.ok
}
