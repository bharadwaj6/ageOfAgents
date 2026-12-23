package agent

import (
	"fmt"
	"os"
	"testing"
)

// No test may read the settings of whoever runs it: they hold keys, and would
// decide what passes.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "aoa-agent-test")
	if err == nil {
		err = os.Setenv("CLAUDE_CONFIG_DIR", dir)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
