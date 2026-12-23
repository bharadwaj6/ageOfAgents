package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNoPushConfig(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	root := t.TempDir()
	repo, err := InitRepo(ctx, filepath.Join(root, "repo"))
	require.NoError(t, err)
	run := func(env, dir string, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		if env != "" {
			cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+env)
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) {
		t.Helper()
		out, err := run("", repo.Dir, args...)
		require.NoError(t, err, out)
	}
	bare := func(name string) string {
		dir := filepath.Join(root, name)
		must("init", "-q", "--bare", dir)
		return dir
	}
	origin, fork, other := bare("or\"ig in.git"), bare("fork.git"), bare("other.git")
	must("remote", "add", "origin", origin)
	must("remote", "add", "fork", origin)
	must("remote", "set-url", "--push", "fork", fork) // pushes somewhere else than it fetches from
	must("remote", "add", "far", "https://example.invalid/x.git")
	must("push", "-q", "origin", "HEAD:refs/heads/main")

	own := filepath.Join(root, "own.gitconfig")
	require.NoError(t, os.WriteFile(own, []byte("[alias]\n\tmine = rev-parse HEAD\n"), 0o644))
	t.Setenv("GIT_CONFIG_GLOBAL", own)
	conf := filepath.Join(root, "made", "agents.gitconfig")
	require.NoError(t, repo.WriteNoPushConfig(ctx, conf))
	require.NoError(t, repo.WriteNoPushConfig(ctx, conf), "a second run writes it again")

	for _, to := range []string{"origin", "fork", "far", origin, "https://example.invalid/y.git", "git@example.invalid:y.git", "ssh://example.invalid/y.git"} {
		out, err := run(conf, repo.Dir, "push", "--no-verify", to, "HEAD:refs/heads/theirs")
		require.Error(t, err, "push to %s", to)
		require.Contains(t, out, "aoa-agents-do-not-push", "push to %s says why", to)
	}
	for _, dir := range []string{origin, fork} {
		out, err := run("", dir, "branch", "--list", "theirs")
		require.NoError(t, err)
		require.Empty(t, out)
	}

	out, err := run(conf, repo.Dir, "fetch", "-q", "origin")
	require.NoError(t, err, "fetching works: %s", out)
	out, err = run(conf, repo.Dir, "mine")
	require.NoError(t, err, "the user's own configuration counts: %s", out)
	out, err = run(conf, repo.Dir, "push", "-q", other, "HEAD:refs/heads/main")
	require.NoError(t, err, "a test suite may push between directories of its own: %s", out)

	lone, err := InitRepo(ctx, filepath.Join(root, "lone"))
	require.NoError(t, err)
	require.NoError(t, lone.WriteNoPushConfig(ctx, conf), "a repository without remotes")
}
