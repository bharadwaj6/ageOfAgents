package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
)

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, v), path)
}

// The plug-in in this repository is what Claude Code and Codex install. Both read
// the same two files, and neither says much when a name or a path in them is off.
func TestPluginIsInstallable(t *testing.T) {
	root := filepath.Join("..", "..")
	var market struct {
		Name    string
		Owner   struct{ Name string }
		Plugins []struct{ Name, Source, Description string }
	}
	readJSON(t, filepath.Join(root, ".claude-plugin", "marketplace.json"), &market)
	require.NotEmpty(t, market.Owner.Name)
	require.Len(t, market.Plugins, 1)
	entry := market.Plugins[0]
	require.True(t, strings.HasPrefix(entry.Source, "./"), "a path from the top of the repository")

	var manifest struct{ Name, Description, Version string }
	readJSON(t, filepath.Join(root, entry.Source, ".claude-plugin", "plugin.json"), &manifest)
	require.Equal(t, entry.Name, manifest.Name)
	require.Equal(t, entry.Description, manifest.Description)
	require.Empty(t, manifest.Version, "a version pins those who installed it until someone remembers to change it")

	docs, err := os.ReadFile(filepath.Join(root, "docs", "plugin.md"))
	require.NoError(t, err)
	require.Contains(t, string(docs), "claude plugin install "+entry.Name+"@"+market.Name)
	require.Contains(t, string(docs), "codex plugin add "+entry.Name+"@"+market.Name)
}

// Every aoa command and flag the skills tell an agent to use has to exist. Codex
// shows its model only a skill's name, so the names say more than the command's.
func TestPluginSkillsMatchTheCLI(t *testing.T) {
	skills, err := filepath.Glob(filepath.Join("..", "..", "plugin", "skills", "*", "SKILL.md"))
	require.NoError(t, err)
	require.Len(t, skills, 2)
	front := regexp.MustCompile(`(?s)^---\nname: (\S+)\ndescription: ([^\n]+)\n.*?---\n(.*)$`)
	command := regexp.MustCompile("(?m)(?:^|`)aoa ([a-z]+)([^`\n]*)")
	flags := regexp.MustCompile(`--([a-z][a-z-]*)`)
	about := map[string]string{"run-coding-tasks": "do", "combine-branches": "combine"}
	for _, path := range skills {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		m := front.FindStringSubmatch(string(b))
		require.NotNil(t, m, "%s: the front matter starts with a name and a description", path)
		require.Equal(t, filepath.Base(filepath.Dir(path)), m[1])
		require.LessOrEqual(t, len(m[2]), 1024, "%s: a longer description is refused", path)

		var used []string
		for _, c := range command.FindAllStringSubmatch(m[3], -1) {
			cmd, out := startCLI(t, c[1], "-h")
			require.NoError(t, cmd.Wait(), "%s: aoa %s: %s", path, c[1], out)
			require.Contains(t, commands, c[1])
			used = append(used, c[1])
			// A task may talk about flags too, and go on for several lines.
			args := regexp.MustCompile(`"[^"]*"|'[^']*('|$)`).ReplaceAllString(c[2], "")
			for _, f := range flags.FindAllStringSubmatch(args, -1) {
				require.Contains(t, out.String(), "\n  -"+f[1], "%s: aoa %s has no --%s", path, c[1], f[1])
			}
		}
		require.Contains(t, about, m[1])
		require.True(t, slices.Contains(used, about[m[1]]), "%s shows how to run aoa %s", path, about[m[1]])
	}
}

// An agent that aoa started may have the plug-in too. It must not pass its task on.
func TestDoRefusesInsideAnAgent(t *testing.T) {
	dir := doRepo(t, nil)
	scriptAgent(t, dir, "\""+os.Args[0]+"\" do --no-check again > said.txt 2>&1; echo $? >> said.txt")
	t.Setenv("AOA_TEST_CLI", "1")
	res, err := doJSON(t, "--repo", dir, "--no-check", "one")
	require.NoError(t, err)
	said := gitIn(t, dir, "show", res.Goal.Branch+":said.txt")
	require.Contains(t, said, "do the task yourself")
	require.Contains(t, said, "\n2", "a usage error")

	t.Setenv(agent.InsideEnv, "1")
	require.Error(t, cmdDo([]string{"--repo", dir, "one"}))
	require.NoError(t, cmdCombine([]string{"--repo", dir, "--no-check", res.Goal.Branch}), "testing branches starts no agent")
}

func TestExplainSandbox(t *testing.T) {
	// What git prints under Codex's workspace-write sandbox on macOS.
	blocked := errors.New("git worktree add: exit status 128\nfatal: could not create leading directories of '.git/worktrees/tree': Operation not permitted")
	err := explainSandbox(blocked)
	require.ErrorIs(t, err, blocked)
	require.ErrorContains(t, err, "outside the sandbox")
	other := errors.New("fatal: not a valid object name")
	require.Equal(t, other, explainSandbox(other))
	require.NoError(t, explainSandbox(nil))
}
