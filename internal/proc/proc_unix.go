//go:build !windows

package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Group makes cmd, which must come from exec.CommandContext, the leader of its
// own process group, so that cancelling its context signals the whole group: an
// agent CLI or a test runner, and every subprocess it spawned. Without it only
// the direct child is stopped (#217).
//
// Cancellation sends SIGTERM to the group, and WaitDelay later SIGKILL to
// whatever has not exited.
func Group(cmd *exec.Cmd) {
	Lead(cmd)
	cmd.WaitDelay = WaitDelay
	// A nil return makes Run report ctx.Err() for a command that exits cleanly on
	// the signal, rather than no error at all.
	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid // Setpgid makes pgid == pid of the child
		if err := syscall.Kill(-pgid, syscall.SIGTERM); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone // the group had already exited
			}
			return fmt.Errorf("kill process group -%d: %w", pgid, err)
		}
		return nil
	}
}

// Lead makes cmd the leader of a process group of its own.
func Lead(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// KillGroup kills what is left of the process group that pid led, once pid itself
// has ended. Nothing left is not an error.
func KillGroup(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("kill process group %d: %w", pid, err)
	}
	return nil
}

// Started returns when the process pid started, as the system prints it, or ""
// when there is no such process. Together with the pid it names one process for
// good, where a pid alone is soon given to another.
func Started(pid int) string {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// StopGroup stops the process group that pid leads, if pid is still the process
// that started at started, and returns once it is gone. Nothing to stop is not
// an error.
func StopGroup(pid int, started string) error {
	alive := func() bool { return started != "" && Started(pid) == started }
	if pid <= 1 || !alive() {
		return nil
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if err := syscall.Kill(-pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("stop process group %d: %w", pid, err)
		}
		for end := time.Now().Add(WaitDelay); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if !alive() {
				return nil
			}
		}
	}
	return fmt.Errorf("process group %d did not stop", pid)
}
