//go:build !windows

package verify

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Stopping aoa while the Gate runs stops the tests too, not just the shell that
// started them, and does not wait for them to end by themselves.
func TestStoppingTheGateStopsWhatItStarted(t *testing.T) {
	late := filepath.Join(t.TempDir(), "late")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	begin := time.Now()
	res := Verifier{Commands: []Command{{"sh", "-c", `(sleep 2; touch "` + late + `") & wait`}}}.Run(ctx, t.TempDir())
	require.False(t, res.Passed)
	require.Less(t, time.Since(begin), 1500*time.Millisecond)
	time.Sleep(2 * time.Second)
	require.NoFileExists(t, late)
}

// A test that never ends is a failure like any other, and says that it was this.
func TestTheGateHasATimeLimit(t *testing.T) {
	begin := time.Now()
	res := Verifier{Commands: []Command{{"sh", "-c", "echo started; sleep 60"}}, Timeout: 300 * time.Millisecond}.Run(context.Background(), t.TempDir())
	if res.Passed || res.Infra || time.Since(begin) > 20*time.Second {
		t.Fatalf("got %+v after %s", res, time.Since(begin))
	}
	if !strings.Contains(res.Output, "started") || !strings.Contains(res.Output, "still running after 300ms") {
		t.Errorf("output: %q", res.Output)
	}
}
