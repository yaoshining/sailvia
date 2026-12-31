//go:build !linux

package procguard

import "os/exec"

// Non-Linux builds are host fixtures. Explicit Close still stops the child.
func Arm(_ *exec.Cmd) {}

func ArmDNSWorker(_ *exec.Cmd) error { return nil }
