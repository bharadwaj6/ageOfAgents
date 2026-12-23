package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/internal/config"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// An agent that pushes, as personal instructions have told one to, gets nowhere.
func TestAgentsCannotPush(t *testing.T) {
	dir := doRepo(t, nil)
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, dir, "init", "-q", "--bare", origin)
	gitIn(t, dir, "remote", "add", "origin", origin)
	gitIn(t, dir, "push", "-q", "origin", "main")
	scriptAgent(t, dir, "echo x > work.txt; git add -A; git commit -qm work\n"+
		"{ git push origin HEAD:main; git push \""+origin+"\" HEAD:main; git push --all; } > pushed.txt 2>&1; git fetch origin >> fetched.txt 2>&1 && echo fetched >> fetched.txt")
	before := gitIn(t, dir, "ls-remote", origin)

	res, err := doJSON(t, "--repo", dir, "--no-check", "one")
	require.NoError(t, err)
	require.Contains(t, gitIn(t, dir, "show", res.Goal.Branch+":pushed.txt"), "aoa-agents-do-not-push")
	require.Contains(t, gitIn(t, dir, "show", res.Goal.Branch+":fetched.txt"), "fetched")
	require.Equal(t, before, gitIn(t, dir, "ls-remote", origin))
}

func TestDoBudget(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    doOptions
		want state.Budget
		says string
	}{
		{"nobody has said", doOptions{}, state.Budget{USD: 15, Tokens: 30_000_000}, "$15.00 or 30M tokens"},
		{"dollars", doOptions{maxUSD: 2.5, usdSet: true}, state.Budget{USD: 2.5, Tokens: 5_000_000}, "$2.50 or 5M tokens"},
		{"tokens", doOptions{maxTokens: 500_000, tokensSet: true}, state.Budget{USD: 0.25, Tokens: 500_000}, "$0.25 or 500000 tokens"},
		{"both", doOptions{maxUSD: 1, usdSet: true, maxTokens: 9, tokensSet: true}, state.Budget{USD: 1, Tokens: 9}, "$1.00 or 9 tokens"},
		{"none", doOptions{usdSet: true}, state.Budget{}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.o.budget(3)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.says, budgetLine(got))
		})
	}
}

// Without being told, a run stops an agent that goes in circles, also one that
// reports only tokens. Resuming it is a decision to spend as much again.
func TestDoStopsAtASpendingLimitByItself(t *testing.T) {
	dir := doRepo(t, nil)
	standIns(t, "exit 1", `echo x >> "f$$.txt"; echo '{"type":"turn.completed","usage":{"input_tokens":25000000,"output_tokens":5}}'`)
	args := []string{"--repo", dir, "--no-check", "--agent", "codex", "--parallel", "1"}
	res, err := doJSON(t, append(args, "one", "two", "three")...)
	require.Error(t, err)
	require.True(t, res.Interrupted)
	require.Contains(t, res.Reason, "spending limit")
	require.Equal(t, 2, landed(res), "30M tokens allowed, 25M a task: the third is not started")

	res, err = doJSON(t, append(args, "--resume", res.RunID)...)
	require.NoError(t, err)
	require.Equal(t, 3, landed(res))
}

func landed(res api.DoResult) (n int) {
	for _, t := range res.Goal.Tickets {
		if t.Status == "merged" {
			n++
		}
	}
	return n
}

func TestGateForReadsTheTimeLimit(t *testing.T) {
	v, err := gateFor(config.Config{VerifyTimeout: "90s"}, [][]string{{"true"}})
	require.NoError(t, err)
	require.Equal(t, "1m30s", v.Timeout.String())
	_, err = gateFor(config.Config{VerifyTimeout: "soon"}, nil)
	require.ErrorContains(t, err, "verify_timeout")
}
