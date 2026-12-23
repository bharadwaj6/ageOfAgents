//go:build !windows

package verify

import (
	"context"
	"path/filepath"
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
