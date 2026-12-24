//go:build windows

package proc

import (
	"errors"
	"os/exec"
)

// Group bounds how long a cancelled command may hold on to its output. Process
// groups are not POSIX-compatible on Windows, so cancellation kills the direct
// child and what that started is not stopped.
func Group(cmd *exec.Cmd) { cmd.WaitDelay = WaitDelay }

// Lead does nothing on Windows.
func Lead(*exec.Cmd) {}

// KillGroup does nothing on Windows, where no process is known to die of a signal.
func KillGroup(int) error { return nil }

// Started returns "": a process is not looked for again on Windows.
func Started(int) string { return "" }

// StopGroup fails on Windows whenever there was a process to stop: it cannot be
// known to be gone.
func StopGroup(pid int, _ string) error {
	if pid > 0 {
		return errors.New("a leftover process cannot be identified on Windows")
	}
	return nil
}
