package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/internal/proc"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// What claude and codex print at a usage limit, captured from the real ones
// against a local server (see internal/agent/unavailable_test.go). %s is the time
// of day the limit ends at.
const (
	claudeAtLimit = `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","total_cost_usd":0.25,"usage":{"input_tokens":10,"output_tokens":5},"result":"You've hit your 5-hour limit · resets %s"}`
	claudeDone    = `{"type":"result","subtype":"success","is_error":false,"total_cost_usd":0.10,"usage":{"input_tokens":10,"output_tokens":5},"result":"done"}`
	codexAtLimit  = `{"type":"thread.started","thread_id":"t"}
{"type":"error","message":"You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at %s."}
{"type":"turn.failed","error":{"message":"You’ve hit your usage limit. Upgrade to Pro (https://chatgpt.com/explore/pro), visit https://chatgpt.com/settings/usage to purchase more credits or try again at %[1]s."}}`
	codexDone = `{"type":"thread.started","thread_id":"t"}
{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}`
)

// standIns puts a claude and a codex on PATH, both signed in, whose runs are the
// given shell scripts. A script runs in the task's worktree, with the whole
// command line in $* and say FORMAT TIME to print one of the outputs above.
func standIns(t *testing.T, claude, codex string) {
	t.Helper()
	bin := t.TempDir()
	for name, script := range map[string]string{"claude": claude, "codex": codex} {
		login := map[string]string{"claude": "auth status", "codex": "login status"}[name]
		require.NoError(t, os.WriteFile(filepath.Join(bin, name),
			[]byte("#!/bin/sh\n[ \"$*\" = \""+login+"\" ] && exit 0\nsay() { cat \"$0.$1\"; }\n"+script+"\n"), 0o755))
	}
	soon := time.Now().Add(2 * time.Hour).Format("3:04pm")
	for file, text := range map[string]string{
		"claude.limit": fmt.Sprintf(claudeAtLimit, soon), "claude.done": claudeDone,
		"codex.limit": fmt.Sprintf(codexAtLimit, strings.ToUpper(soon)), "codex.done": codexDone,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, file), []byte(text+"\n"), 0o644))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The promise of the release, as a person sees it: Claude Code runs into its
// limit half way through a task and Codex finishes what it began.
func TestDoCodexFinishesWhatClaudeCodeBegan(t *testing.T) {
	dir := doRepo(t, nil)
	standIns(t, "echo half > half.txt; say limit; exit 1",
		`case "$*" in *"reached its usage limit"*"git status"*) [ -f half.txt ] && echo rest > rest.txt;; esac; say done`)
	var err error
	out := captureStdout(t, func() {
		err = cmdDo([]string{"--repo", dir, "--check", "test ! -f half.txt || test -f rest.txt", "finish the page"})
	})
	require.NoError(t, err, out)
	require.Contains(t, out, "Claude Code, with Codex to take over")
	require.Contains(t, out, "⏸ 1 Claude Code reached its usage limit, next try at ")
	require.Contains(t, out, "▸ 1 Codex carries on with the unfinished work")
	require.Contains(t, out, "1 of 1 task landed")

	runs, err := listRuns(dir)
	require.NoError(t, err)
	v, err := runView(runs[0])
	require.NoError(t, err)
	tk := v.Goals[0].Tickets[0]
	require.Equal(t, "codex", tk.Agent)
	require.Equal(t, 1, tk.Attempts)
	require.InDelta(t, 0.25, tk.CostUSD, 1e-9, "what Claude Code spent is counted")
	require.Len(t, v.AgentsHeld, 1)
	require.Equal(t, api.InterruptLimit, v.AgentsHeld[0].Kind)
	require.Subset(t, filesOn(t, dir, v.Goals[0].Branch), []string{"half.txt", "rest.txt"})
	require.Len(t, strings.Split(gitIn(t, dir, "worktree", "list"), "\n"), 1, "no worktree is left behind")
}

// With both at their limit the run waits, saying for whom and until when, and
// can be stopped and carried on with.
func TestDoWaitsWhenEveryAgentIsAtItsLimit(t *testing.T) {
	dir := doRepo(t, nil)
	standIns(t, "echo half > half.txt; say limit; exit 1", "say limit; exit 1")
	cmd, out := startDo(t, dir, "--no-check", "finish the page")
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "waiting for Claude Code or Codex, next try at ") },
		20*time.Second, 50*time.Millisecond, "%s", out)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	_ = cmd.Wait()
	require.Equal(t, exitInterrupted, cmd.ProcessState.ExitCode(), out.String())
	require.Equal(t, 1, strings.Count(out.String(), "waiting for"), out.String())

	// The limit is still on when the run is resumed, and by then Codex is back.
	runs, err := listRuns(dir)
	require.NoError(t, err)
	v, err := runView(runs[0])
	require.NoError(t, err)
	require.Len(t, v.AgentsHeld, 2)
	require.Equal(t, 0, v.Goals[0].Tickets[0].Attempts, "no attempt was used up")
}

// startDo starts `aoa do` as a process of its own and collects what it prints.
func startDo(t *testing.T, dir string, args ...string) (*exec.Cmd, *syncBuffer) {
	t.Helper()
	return startCLI(t, append([]string{"do", "--repo", dir}, args...)...)
}

// startCLI starts aoa as a process of its own and collects what it prints.
func startCLI(t *testing.T, args ...string) (*exec.Cmd, *syncBuffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(os.Environ(), "AOA_TEST_CLI=1")
	out := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, out
}

// aoa is killed outright, which leaves its agent running. Resuming stops that
// agent, and the next one goes on in the same directory.
func TestDoResumesAfterAoaWasKilled(t *testing.T) {
	dir := doRepo(t, nil)
	pidFile := filepath.Join(t.TempDir(), "pid")
	standIns(t, `if [ -f half.txt ]; then echo rest > rest.txt; say done; exit; fi
echo half > half.txt; echo $$ > "`+pidFile+`.new"; mv "`+pidFile+`.new" "`+pidFile+`"; sleep 60; echo late > late.txt`, "exit 1")
	cmd, out := startDo(t, dir, "--no-check", "finish the page")
	var pid int
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return false
		}
		_, err = fmt.Sscan(string(b), &pid)
		runs, lerr := listRuns(dir)
		if err != nil || lerr != nil || len(runs) != 1 {
			return false
		}
		log, err := os.ReadFile(runs[0].ledgerPath)
		return err == nil && strings.Contains(string(log), fmt.Sprintf(`"pid":%d,`, pid))
	}, 20*time.Second, 20*time.Millisecond, "%s", out)
	require.NoError(t, cmd.Process.Kill())
	_ = cmd.Wait()
	require.NotEmpty(t, proc.Started(pid), "the agent outlived aoa")

	var err error
	text := captureStdout(t, func() { err = cmdDo([]string{"--repo", dir, "--resume"}) })
	require.NoError(t, err, text)
	require.Empty(t, proc.Started(pid), "the old agent was stopped")
	require.Contains(t, text, "↻ 1 was cut off when aoa last died")
	require.Contains(t, text, "▸ 1 finish the page — carrying on with the unfinished work")

	runs, err := listRuns(dir)
	require.NoError(t, err)
	v, err := runView(runs[0])
	require.NoError(t, err)
	require.Equal(t, 1, v.Goals[0].Tickets[0].Attempts)
	files := filesOn(t, dir, v.Goals[0].Branch)
	require.Subset(t, files, []string{"half.txt", "rest.txt"})
	require.NotContains(t, files, "late.txt")
}

// Nobody signed in, half way through: the run stops with what to do about it.
func TestDoStopsWhenNobodyIsSignedIn(t *testing.T) {
	dir := doRepo(t, nil)
	standIns(t, `echo '{"type":"result","is_error":true,"api_error_status":401,"result":"Not logged in · Please run /login"}'; exit 1`,
		`echo '{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: token expired"}}'; exit 1`)
	res, err := doJSON(t, "--repo", dir, "--no-check", "one", "two")
	require.ErrorContains(t, err, "claude auth login")
	require.ErrorContains(t, err, "codex login")
	require.ErrorContains(t, err, "aoa do --resume "+res.RunID)
	require.True(t, res.Interrupted)
	require.Contains(t, res.Reason, "no agent is signed in")
	for _, tk := range res.Goal.Tickets {
		require.Equal(t, 0, tk.Attempts)
	}
}

// With a second agent standing by, a task the first cannot get right reaches it.
func TestDoHandsOnATaskAnAgentKeepsGettingWrong(t *testing.T) {
	dir := doRepo(t, nil)
	standIns(t, "echo x > bad.txt; say done", "echo x > good.txt; say done")
	var err error
	out := captureStdout(t, func() { err = cmdDo([]string{"--repo", dir, "--check", "test ! -f bad.txt", "one"}) })
	require.NoError(t, err, out)
	require.Equal(t, 2, strings.Count(out, "↻ 1 check failed"), out)
	require.Contains(t, out, "▸ 1 Codex takes over")
}
