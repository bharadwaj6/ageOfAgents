//go:build !windows

package proc

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Cancelling stops what the command started too, and does not wait for it to
// finish by itself.
func TestGroupStopsGrandchildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	late := filepath.Join(t.TempDir(), "late")
	cmd := exec.CommandContext(ctx, "sh", "-c", `(sleep 2; touch "`+late+`") & wait`)
	Group(cmd)
	time.AfterFunc(200*time.Millisecond, cancel)
	begin := time.Now()
	_, err := cmd.CombinedOutput()
	require.Error(t, err)
	require.Less(t, time.Since(begin), 1500*time.Millisecond)
	time.Sleep(2 * time.Second)
	require.NoFileExists(t, late)
}

// A group is stopped only while it is the very process that was recorded.
func TestStopGroupOnlyStopsTheProcessItWasGiven(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30 & wait")
	Lead(cmd)
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	pid := cmd.Process.Pid
	started := Started(pid)
	require.NotEmpty(t, started)

	require.NoError(t, StopGroup(pid, "Thu Jan  1 00:00:00 1970"))
	require.NoError(t, StopGroup(pid, ""))
	require.Equal(t, started, Started(pid), "another start time is another process: left alone")

	require.NoError(t, StopGroup(pid, started))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still running")
	}
	require.NoError(t, StopGroup(pid, started), "already gone")
}
