//go:build !windows

package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// An agent that exits cleanly on SIGTERM must still read as cancelled, never as
// a success: a success would hand its half-finished worktree to the Gate (#217).
func TestDefaultRunnerReportsCancellationOfAGracefulAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)

	start := time.Now()
	_, _, err := runCLI(ctx, nil, nil, t.TempDir(), "sh", "-c", `trap 'exit 0' TERM; sleep 30 & wait`)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want it to wrap context.Canceled", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("runCLI took %v to return after cancel", d)
	}
}

// An agent that dies of a signal was interrupted, whatever it logged before. One
// that chose to exit was not, and says why.
func TestAKilledAgentIsInterrupted(t *testing.T) {
	for name, c := range map[string]struct {
		script string
		want   api.InterruptKind // "" for a failure of the attempt's own
	}{
		"killed":                      {`kill -9 $$`, api.InterruptKilled},
		"asked to stop":               {`kill -15 $$`, api.InterruptKilled},
		"a wrapper of one":            {`sh -c 'kill -9 $$'; exit $?`, api.InterruptKilled},
		"stops in good order":         {`trap 'exit 143' TERM; kill -15 $$; sleep 5`, api.InterruptKilled},
		"with a warning before":       {`echo "Not logged in to the registry" >&2; kill -9 $$`, api.InterruptKilled},
		"after it reported its limit": {`echo '{"type":"turn.failed","error":{"message":"You have hit your usage limit."}}'; kill -9 $$`, api.InterruptLimit},
		"gives up":                    {`echo broken >&2; exit 1`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := NewCLI("x", "sh", []string{"-c", c.script}).Run(context.Background(), Task{Title: "t", Worktree: t.TempDir()})
			require.Error(t, err)
			var u *Unavailable
			if c.want == "" {
				require.False(t, errors.As(err, &u), "%v", err)
				return
			}
			require.ErrorAs(t, err, &u)
			require.Equal(t, c.want, u.Kind)
		})
	}
}

// What a killed agent had started is stopped too: the next one carries on in the
// same directory.
func TestAKilledAgentLeavesNothingRunning(t *testing.T) {
	dir := t.TempDir()
	// The child lets go of the output, so nothing waits for it.
	_, _, err := runCLI(context.Background(), nil, nil, dir, "sh", "-c", `(sleep 1; echo late > late.txt) >/dev/null 2>&1 & kill -9 $$`)
	require.True(t, killed(err), "%v", err)
	time.Sleep(1500 * time.Millisecond)
	require.NoFileExists(t, filepath.Join(dir, "late.txt"))
	_, err = os.Stat(dir)
	require.NoError(t, err)
}
