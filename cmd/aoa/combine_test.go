package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// branchWith makes a branch off main with one commit that writes files, and
// leaves main checked out.
func branchWith(t *testing.T, dir, name string, files map[string]string) {
	t.Helper()
	gitIn(t, dir, "checkout", "-q", "-b", name, "main")
	for f, content := range files {
		writeFile(t, filepath.Join(dir, f), content)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", name)
	gitIn(t, dir, "checkout", "-q", "main")
}

// combineJSON runs `aoa combine --json` and returns its result and its error.
func combineJSON(t *testing.T, args ...string) (api.CombineResult, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() { err = cmdCombine(append([]string{"--json"}, args...)) })
	var res api.CombineResult
	if strings.TrimSpace(out) != "" {
		require.NoError(t, json.Unmarshal([]byte(out), &res), "stdout must be one JSON value: %s", out)
	}
	return res, err
}

// statuses is how each branch fared, in order.
func statuses(res api.CombineResult) string {
	var out []string
	for _, b := range res.Branches {
		out = append(out, b.Name+"="+b.Status)
	}
	return strings.Join(out, " ")
}

// untouched checks that nothing but the result is new in the repository.
func untouched(t *testing.T, dir string, res api.CombineResult, before []string) {
	t.Helper()
	want := before
	if res.Branch != "" {
		want = append([]string{}, before...)
		want = append(want, res.Branch)
	}
	require.ElementsMatch(t, want, branches(t, dir))
	require.Equal(t, "main", gitIn(t, dir, "branch", "--show-current"))
	require.Empty(t, gitIn(t, dir, "status", "--porcelain"))
	left, err := filepath.Glob(filepath.Join(dir, ".aoa", "combine-*"))
	require.NoError(t, err)
	require.Empty(t, left)
	require.NotContains(t, gitIn(t, dir, "worktree", "list"), "combine-")
}

// When everything works together, that is found out with one run of the tests.
func TestCombineTestsBranchesTogetherOnce(t *testing.T) {
	dir := doRepo(t, nil)
	for _, n := range []string{"a", "b", "c"} {
		branchWith(t, dir, "feat/"+n, map[string]string{n + ".txt": n})
	}
	before := branches(t, dir)
	runs := filepath.Join(t.TempDir(), "runs")
	res, err := combineJSON(t, "--repo", dir, "--check", `echo x >> "`+runs+`"`, "feat/a", "feat/b", "feat/c", "feat/a")
	require.NoError(t, err)
	require.Equal(t, "feat/a=combined feat/b=combined feat/c=combined", statuses(res), "a branch named twice is one branch")
	require.Subset(t, filesOn(t, dir, res.Branch), []string{"a.txt", "b.txt", "c.txt"})
	require.Equal(t, res.Base, gitIn(t, dir, "rev-parse", "main"))
	b, err := os.ReadFile(runs)
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(string(b), "x"), "once before, once for all of them")
	untouched(t, dir, res, before)
}

// The one that breaks is named, along with whether it is broken or only at odds
// with another, and the rest are still combined.
func TestCombineNamesTheBranchThatBreaks(t *testing.T) {
	dir := doRepo(t, nil)
	branchWith(t, dir, "a", map[string]string{"a.txt": "a"})
	branchWith(t, dir, "bad", map[string]string{"bad.txt": "x"})
	branchWith(t, dir, "not-with-a", map[string]string{"b.txt": "b"})
	branchWith(t, dir, "d", map[string]string{"d.txt": "d"})
	before := branches(t, dir)
	check := "touch leftover.txt; [ ! -f bad.txt ] || { echo bad is bad; exit 1; }; if [ -f a.txt ] && [ -f b.txt ]; then echo a and b do not go together; exit 1; fi"

	res, err := combineJSON(t, "--repo", dir, "--check", check, "a", "bad", "not-with-a", "d")
	require.ErrorContains(t, err, "2 of 4 branches left out")
	require.Equal(t, 1, exitCode(err))
	require.Equal(t, "a=combined bad=breaks not-with-a=breaks d=combined", statuses(res))
	require.Empty(t, res.Branches[1].With, "broken by itself")
	require.Equal(t, "bad is bad", res.Branches[1].Output)
	require.Equal(t, []string{"a"}, res.Branches[2].With, "fine alone")
	files := filesOn(t, dir, res.Branch)
	require.Subset(t, files, []string{"a.txt", "d.txt"})
	require.NotContains(t, files, "b.txt")
	require.NotContains(t, files, "leftover.txt")
	untouched(t, dir, res, before)

	out := captureStdout(t, func() { _ = cmdCombine([]string{"--repo", dir, "--check", check, "a", "bad", "not-with-a"}) })
	require.Contains(t, out, "checking that `touch leftover.txt; ", "the check is shown as it was typed")
	require.Contains(t, out, "✓ a\n")
	require.Contains(t, out, "✗ bad fails the check by itself\n        | bad is bad\n")
	require.Contains(t, out, "✗ not-with-a passes the check alone, and fails it together with a\n")
	require.Contains(t, out, "1 of 3 branches combined on aoa/combined-")
}

// A conflict is named by file, and by the branch it is with.
func TestCombineSaysWhatConflicts(t *testing.T) {
	dir := doRepo(t, map[string]string{"one.txt": "1\n", "two.txt": "2\n"})
	branchWith(t, dir, "a", map[string]string{"one.txt": "a\n"})
	branchWith(t, dir, "b", map[string]string{"other.txt": "b\n"})
	branchWith(t, dir, "c", map[string]string{"one.txt": "c\n"})
	branchWith(t, dir, "old", map[string]string{"two.txt": "old\n"})
	writeFile(t, filepath.Join(dir, "two.txt"), "new\n")
	gitIn(t, dir, "commit", "-qam", "main moved on")
	before := branches(t, dir)

	res, err := combineJSON(t, "--repo", dir, "--check", "true", "a", "b", "c", "old")
	require.ErrorContains(t, err, "2 of 4 branches left out")
	require.Equal(t, "a=combined b=combined c=conflict old=conflict", statuses(res))
	require.Equal(t, []string{"one.txt"}, res.Branches[2].Files)
	require.Equal(t, []string{"a"}, res.Branches[2].With)
	require.Equal(t, []string{"two.txt"}, res.Branches[3].Files)
	require.Empty(t, res.Branches[3].With, "it was the base that changed it")
	untouched(t, dir, res, before)
	require.Contains(t, captureStdout(t, func() { _ = cmdCombine([]string{"--repo", dir, "--no-check", "a", "c", "old"}) }),
		"✗ c conflicts with a in one.txt\n  ✗ old conflicts with your last commit in two.txt\n")
}

// What a branch is held against changes when another is left out: a branch that
// a broken one contained, or conflicted with, gets its own chance.
func TestCombineJudgesTheRestWithoutTheBrokenOne(t *testing.T) {
	dir := doRepo(t, map[string]string{"one.txt": "1\n"})
	branchWith(t, dir, "part", map[string]string{"part.txt": "p"})
	gitIn(t, dir, "checkout", "-q", "-b", "broken", "part")
	writeFile(t, filepath.Join(dir, "bad.txt"), "x")
	writeFile(t, filepath.Join(dir, "one.txt"), "broken\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "broken")
	gitIn(t, dir, "checkout", "-q", "main")
	branchWith(t, dir, "rival", map[string]string{"one.txt": "rival\n"})

	res, err := combineJSON(t, "--repo", dir, "--check", "test ! -f bad.txt", "broken", "part", "rival")
	require.Error(t, err)
	require.Equal(t, "broken=breaks part=combined rival=combined", statuses(res))
	require.Empty(t, res.Branches[2].With)
	require.Empty(t, res.Branches[2].Files)
}

func TestCombineSaysWhatItLeavesOut(t *testing.T) {
	dir := doRepo(t, nil)
	branchWith(t, dir, "a", map[string]string{"a.txt": "a"})
	gitIn(t, dir, "branch", "same")
	wt := filepath.Join(t.TempDir(), "wt")
	gitIn(t, dir, "worktree", "add", "-q", wt, "a")
	writeFile(t, filepath.Join(wt, "more.txt"), "not committed")

	out := captureStdout(t, func() { require.NoError(t, cmdCombine([]string{"--repo", dir, "a", "same"})) })
	require.Contains(t, out, "(a has changes in its worktree that are not committed, so they are not included)")
	require.Contains(t, out, "· same has nothing that is not there already")
	require.Contains(t, out, "UNCHECKED: no test command ran")

	res, err := combineJSON(t, "--repo", dir, "same")
	require.NoError(t, err)
	require.Empty(t, res.Branch, "no branch for nothing")
}

func TestCombineRefusesWhatItCannotStart(t *testing.T) {
	dir := doRepo(t, nil)
	branchWith(t, dir, "a", map[string]string{"a.txt": "a"})
	before := branches(t, dir)
	_, err := combineJSON(t, "--repo", dir)
	require.Equal(t, 2, exitCode(err))
	_, err = combineJSON(t, "--repo", dir, "a", "nope")
	require.Equal(t, 2, exitCode(err))
	require.ErrorContains(t, err, `no branch or commit "nope"`)
	_, err = combineJSON(t, "--repo", dir, "--check", "echo why; exit 3", "a")
	require.ErrorContains(t, err, "nothing was combined: ")
	require.ErrorContains(t, err, "why")
	untouched(t, dir, api.CombineResult{}, before)
}

// Ctrl-C while the tests run leaves nothing behind.
func TestCombineCleansUpWhenStopped(t *testing.T) {
	dir := doRepo(t, nil)
	branchWith(t, dir, "a", map[string]string{"a.txt": "a"})
	before := branches(t, dir)
	cmd, out := startCLI(t, "combine", "--repo", dir, "--check", "[ ! -f a.txt ] || { echo > "+filepath.Join(dir, ".git", "started")+"; sleep 60; }", "a")
	require.Eventually(t, func() bool { return fileExists(filepath.Join(dir, ".git", "started")) }, 20*time.Second, 20*time.Millisecond, "%s", out)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	_ = cmd.Wait()
	require.Equal(t, exitInterrupted, cmd.ProcessState.ExitCode(), out.String())
	untouched(t, dir, api.CombineResult{}, before)
}
