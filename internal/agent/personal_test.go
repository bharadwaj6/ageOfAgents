package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Claude Code is started without what is personal to whoever runs aoa, except
// how it signs in, its model, and what it may not do.
func TestClaudePersonal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	args, env, err := claudePersonal()
	require.NoError(t, err)
	require.Equal(t, []string{"--setting-sources", "project"}, args, "no settings to pass on")
	require.Equal(t, []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}, env)

	settings := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(settings, []byte(`{
		"model": "some-model", "apiKeyHelper": "/bin/key", "outputStyle": "pirate",
		"env": {"PROVIDER_KEY": "s3cret", "CLAUDE_CODE_DISABLE_AUTO_MEMORY": "0"},
		"permissions": {"allow": ["Bash(git push:*)"], "deny": ["Read(./.env)"], "defaultMode": "bypassPermissions"},
		"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "say done"}]}]}}`), 0o600))
	args, env, err = claudePersonal()
	require.NoError(t, err)
	require.Len(t, args, 4)
	require.Equal(t, "--settings", args[2])
	var kept map[string]any
	require.NoError(t, json.Unmarshal([]byte(args[3]), &kept))
	require.Equal(t, map[string]any{
		"model": "some-model", "apiKeyHelper": "/bin/key", "permissions": map[string]any{"deny": []any{"Read(./.env)"}},
	}, kept)
	require.NotContains(t, strings.Join(args, " "), "s3cret", "arguments are visible to every user of the machine")
	require.Contains(t, env, "PROVIDER_KEY=s3cret")
	require.Equal(t, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", env[len(env)-1], "the last one counts")

	require.NoError(t, os.WriteFile(settings, []byte(`{"permissions": {"deny": [`), 0o600))
	_, _, err = claudePersonal()
	require.ErrorContains(t, err, settings, "going on could mean without what the user forbade")
}

// What a harness gets to see in the end: the arguments in an order that keeps
// the prompt last, and the environment.
func TestCLIGetsItsEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the harness here is a shell script")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" \"$2\" \"$AOA_INSIDE $EXTRA $CLAUDE_CODE_DISABLE_AUTO_MEMORY\"\nfor a; do last=$a; done\nprintf '%s' \"$last\" > prompt\n"), 0o755))
	c, ok := CLIPreset("claudecode")
	require.True(t, ok)
	c.Bin = bin
	task := Task{Title: "t", Worktree: dir, Env: []string{"EXTRA=x"}}
	res, err := c.Run(context.Background(), task)
	require.NoError(t, err)
	require.Equal(t, "--setting-sources\nproject\n1 x 1", res.Trace)
	prompt, err := os.ReadFile(filepath.Join(dir, "prompt"))
	require.NoError(t, err)
	require.Equal(t, BuildPrompt(task), string(prompt))
	require.Contains(t, string(prompt), "do not push, open a pull request, merge")
	require.Contains(t, string(prompt), "do not apply here")
}
