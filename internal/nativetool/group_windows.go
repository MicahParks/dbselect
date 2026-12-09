package nativetool

import "os/exec"

// group leaves cmd's context's end to kill the process, as exec does: Windows has no process group to signal.
func group(*exec.Cmd, <-chan struct{}) {}
