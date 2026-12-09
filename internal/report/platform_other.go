//go:build !linux && !darwin && !windows

package report

import "runtime"

func osVersion() string {
	return runtime.GOOS
}
