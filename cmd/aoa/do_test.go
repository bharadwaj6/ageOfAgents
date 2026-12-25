package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bharadwaj6/ageOfAgents/internal/config"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// doRepo is a git repository with one commit holding files, and nothing of
// aoa's: what a person who has just installed aoa runs `aoa do` in.
func doRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the checks and agents in these tests are shell scripts")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir()) // git reports resolved paths
	require.NoError(t, err)
	gitIn(t, dir, "init", "-q", "--template=", "-b", "main")
	writeFile(t, filepath.Join(dir, "README.md"), "hello\n")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "first commit")
	return dir
}

// gitIn runs git in dir as an identity of its own and returns its output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimRight(string(out), "\n")
}

// scriptAgent makes `aoa do` in dir use a shell script as its agent. The script
// runs in the task's worktree with the prompt as $1.
func scriptAgent(t *testing.T, dir, script string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "agent.sh")
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o755))
	writeFile(t, filepath.Join(dir, "aoa.toml"), fmt.Sprintf("backend = \"script\"\nmax_attempts = 2\n[backends.script]\ntype = \"cli\"\nbin = %q\n", bin))
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "configure aoa")
}

// taskOf pulls the one-word task out of a prompt in a scriptAgent script.
const taskOf = `task=$(printf '%s\n' "$1" | sed -n 's/^Task: //p')` + "\n"

// doJSON runs `aoa do --json` and returns its result and its error.
func doJSON(t *testing.T, args ...string) (api.DoResult, error) {
	t.Helper()
	var err error
	out := captureStdout(t, func() { err = cmdDo(append([]string{"--json"}, args...)) })
	var res api.DoResult
	if strings.TrimSpace(out) != "" {
		require.NoError(t, json.Unmarshal([]byte(out), &res), "stdout must be one JSON value: %s", out)
	}
	if err != nil {
		t.Logf("aoa do: %v\n%s", err, out) // the test that wanted it to work needs the reason
	}
	return res, err
}

// filesOn lists the files a branch holds.
func filesOn(t *testing.T, dir, branch string) []string {
	t.Helper()
	return strings.Split(gitIn(t, dir, "ls-tree", "-r", "--name-only", branch), "\n")
}

// The promise of the command: in a repository aoa has never seen, two tasks end
// up on one new branch, and the checkout is exactly as it was, uncommitted work
// included.
func TestDoLandsTasksOnOneBranchAndLeavesTheCheckoutAlone(t *testing.T) {
	dir := doRepo(t, map[string]string{"kept.txt": "v1\n"})
	writeFile(t, filepath.Join(dir, "kept.txt"), "edited, not committed\n")
	writeFile(t, filepath.Join(dir, "staged.txt"), "staged\n")
	gitIn(t, dir, "add", "staged.txt")
	writeFile(t, filepath.Join(dir, "sub", "new.txt"), "untracked\n")
	head, status := gitIn(t, dir, "rev-parse", "HEAD"), gitIn(t, dir, "status", "--porcelain")

	res, err := doJSON(t, "--repo", filepath.Join(dir, "sub"), "--agent", "mock", "--check", "test -f README.md", "one", "two")
	require.NoError(t, err)

	require.Equal(t, api.OutcomeDelivered, res.Goal.Outcome)
	require.Equal(t, head, res.Base)
	require.Equal(t, "aoa/"+res.RunID, res.Goal.Branch)
	require.Len(t, res.Goal.Tickets, 2)
	require.Equal(t, "one", res.Goal.Tickets[0].Title)
	require.Subset(t, filesOn(t, dir, res.Goal.Branch), []string{"README.md", res.RunID + "/1.txt", res.RunID + "/2.txt"})

	require.Equal(t, head, gitIn(t, dir, "rev-parse", "HEAD"))
	require.Equal(t, "main", gitIn(t, dir, "branch", "--show-current"))
	require.Equal(t, status, gitIn(t, dir, "status", "--porcelain"), "git sees nothing new in the checkout")
	require.Equal(t, "main\n"+res.Goal.Branch, strings.Join(branches(t, dir), "\n"), "only the run's branch is new")
	require.Len(t, strings.Split(gitIn(t, dir, "worktree", "list"), "\n"), 1, "no worktree is left behind")
}

// branches lists the local branches, main first.
func branches(t *testing.T, dir string) []string {
	t.Helper()
	out := []string{"main"}
	for _, b := range strings.Split(gitIn(t, dir, "for-each-ref", "--format=%(refname:short)", "refs/heads"), "\n") {
		if b != "main" {
			out = append(out, b)
		}
	}
	return out
}

// A project can insist on a type in every commit message. Tasks written that way
// land there, and so does what aoa commits itself.
func TestDoLandsInAProjectThatWantsTypedCommits(t *testing.T) {
	dir := doRepo(t, nil)
	hook := filepath.Join(dir, ".git", "hooks", "commit-msg")
	require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
	require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\ngrep -qE '^(feat|fix|chore): ' \"$1\"\n"), 0o755))

	res, err := doJSON(t, "--repo", dir, "--agent", "mock", "--check", "test -f README.md", "feat: one", "fix: two")
	require.NoError(t, err)

	require.Equal(t, api.OutcomeDelivered, res.Goal.Outcome)
	subjects := strings.Split(gitIn(t, dir, "log", "--format=%s", "main.."+res.Goal.Branch), "\n")
	require.Len(t, subjects, 4, "two tasks and their merges: %q", subjects)
	require.Subset(t, subjects, []string{"feat: one", "fix: two"})
}

// What the project's hooks refuse is only worth a second attempt if the agent can
// do something about it. The message is aoa's, made from the task, so it cannot.
func TestDoSaysWhatTheProjectsHooksRefused(t *testing.T) {
	for _, tc := range []struct {
		name, hook, script string
		landed             bool
		attempts           int
		reason, output     string
	}{
		{
			name: "the message", hook: "commit-msg", script: `echo "type may not be empty"; exit 1`,
			attempts: 1, reason: `the project's commit rules refused the message "add a thing"`, output: "type may not be empty",
		},
		{
			name: "changes the agent puts right", hook: "pre-commit", script: `[ -f formatted.txt ] || { echo "not formatted"; exit 1; }`,
			landed: true, attempts: 2,
		},
		{
			name: "changes the agent leaves wrong", hook: "pre-commit", script: `echo "still not formatted"; exit 1`,
			attempts: 2, reason: "git could not commit the changes", output: "still not formatted",
		},
		{
			name: "the merge", hook: "pre-merge-commit", script: `echo "no merges today"; exit 1`,
			attempts: 2, reason: "git could not merge the changes", output: "no merges today",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := doRepo(t, nil)
			runs := filepath.Join(t.TempDir(), "runs")
			// The agent formats once it has been told to.
			scriptAgent(t, dir, "echo run >> '"+runs+"'\ntouch thing.txt\n"+`case "$1" in *"not formatted"*) touch formatted.txt;; esac`)
			hook := filepath.Join(dir, ".git", "hooks", tc.hook)
			require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
			require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755))

			res, err := doJSON(t, "--repo", dir, "--no-check", "add a thing")

			tk := res.Goal.Tickets[0]
			ran, rerr := os.ReadFile(runs)
			require.NoError(t, rerr)
			require.Equal(t, tc.attempts, strings.Count(string(ran), "run"), "times the agent ran")
			require.Equal(t, tc.attempts, tk.Attempts)
			if tc.landed {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "1 of 1 task did not land")
			require.Equal(t, tc.reason, plainReason(tk.FailReason))
			require.Contains(t, tk.FailOutput, tc.output, "the hook's own words are shown")
			require.FileExists(t, filepath.Join(tk.Worktree, "thing.txt"), "the work is kept")
		})
	}
}

// Two changes that each pass alone and fail together must not both land.
func TestDoTestsEachTaskWithTheOnesThatLandedBefore(t *testing.T) {
	dir := doRepo(t, nil)
	scriptAgent(t, dir, taskOf+`touch "$task.txt"`)

	res, err := doJSON(t, "--repo", dir, "--check", "if [ -f a.txt ] && [ -f b.txt ]; then echo a and b do not go together; exit 1; fi", "a", "b", "c")
	require.ErrorContains(t, err, "1 of 3 tasks did not land")
	require.Equal(t, api.OutcomeFailed, res.Goal.Outcome)

	var landed, failed []string
	for _, tk := range res.Goal.Tickets {
		if tk.Status == "merged" {
			landed = append(landed, tk.Title)
			continue
		}
		failed = append(failed, tk.Title)
		require.Contains(t, tk.FailReason, "verification failed")
		require.Equal(t, "a and b do not go together", tk.FailOutput, "the check says why")
	}
	require.Contains(t, landed, "c", "an unrelated task still lands")
	require.Len(t, failed, 1)
	files := filesOn(t, dir, res.Goal.Branch)
	require.NotContains(t, files, failed[0]+".txt", "the change that broke the build is not on the branch")
}

// The reason shown is the last attempt's, not an earlier one's.
func TestDoShowsWhyTheLastAttemptFailed(t *testing.T) {
	dir := doRepo(t, nil)
	n := filepath.Join(t.TempDir(), "n")
	scriptAgent(t, dir, `echo x >> "`+n+`"; wc -l < "`+n+`" | tr -d ' ' > attempt.txt`)
	res, err := doJSON(t, "--repo", dir, "--check", "[ ! -f attempt.txt ] || { echo attempt $(cat attempt.txt) is wrong; exit 1; }", "one")
	require.Error(t, err)
	require.Equal(t, 2, res.Goal.Tickets[0].Attempts)
	require.Equal(t, "attempt 2 is wrong", res.Goal.Tickets[0].FailOutput)
}

// A check that already fails would reject every task after paying for it, so
// nothing starts, and nothing is left behind.
func TestDoStartsNoAgentWhenTheCheckAlreadyFails(t *testing.T) {
	dir := doRepo(t, nil)
	marker := filepath.Join(t.TempDir(), "agent-ran")
	scriptAgent(t, dir, `touch "`+marker+`"`)

	_, err := doJSON(t, "--repo", dir, "--check", "echo the reason; exit 3", "one")
	require.ErrorContains(t, err, "no agent was started")
	require.ErrorContains(t, err, "the reason", "the check's own output is shown")
	require.NoFileExists(t, marker)
	require.Equal(t, []string{"main"}, branches(t, dir))
	runs, err := listRuns(dir)
	require.NoError(t, err)
	require.Empty(t, runs)
	require.Len(t, strings.Split(gitIn(t, dir, "worktree", "list"), "\n"), 1)
}

// With nothing to test a change with, it lands, and no output calls it tested.
func TestDoSaysWhenNothingWasChecked(t *testing.T) {
	dir := doRepo(t, nil)
	var err error
	out := captureStdout(t, func() { err = cmdDo([]string{"--repo", dir, "--agent", "mock", "one"}) })
	require.NoError(t, err)
	require.Contains(t, out, "UNCHECKED: no test command to run")
	require.Contains(t, out, "1 landed, unchecked")
	require.Contains(t, out, "UNCHECKED: no test command ran")

	runs, err := listRuns(dir)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	v, err := runView(runs[0])
	require.NoError(t, err)
	require.True(t, v.Goals[0].Tickets[0].Unchecked)
	for _, c := range v.Goals[0].Conditions {
		if c.Type == api.ConditionVerified {
			require.Equal(t, api.ConditionUnknown, c.Status)
			require.Equal(t, "NoChecks", c.Reason)
		}
	}
}

// What a check leaves in the merge worktree must not block a change that
// touches the same path: agents run the tests too, and commit the same litter.
func TestDoCheckLeftoversDoNotBlockAMerge(t *testing.T) {
	dir := doRepo(t, map[string]string{"snapshot.txt": "v1\n"})
	scriptAgent(t, dir, taskOf+`echo agent > coverage.out; echo "$task" > snapshot.txt; touch "$task.txt"`)

	res, err := doJSON(t, "--repo", dir, "--check", "echo gate > coverage.out; echo gate >> snapshot.txt", "one")
	require.NoError(t, err)
	require.Equal(t, 1, res.Goal.Tickets[0].Attempts)
	require.Equal(t, "one", gitIn(t, dir, "show", res.Goal.Branch+":snapshot.txt"))
}

// The settings in a repository's own aoa.toml hold, except where the work goes.
func TestDoRespectsTheRepositorysSettings(t *testing.T) {
	bare := doRepo(t, map[string]string{"Makefile": "test:\n\ttrue\n"})
	scriptAgent(t, bare, "touch done.txt")
	res, err := doJSON(t, "--repo", bare, "one")
	require.NoError(t, err)
	require.Equal(t, "make test", res.Check, "an aoa.toml without verify does not stop the check from being found")

	dir := doRepo(t, map[string]string{"CONVENTIONS.md": "always say please\n"})
	scriptAgent(t, dir, `printf '%s' "$1" > prompt.txt`)
	toml, err := os.ReadFile(filepath.Join(dir, "aoa.toml"))
	require.NoError(t, err)
	writeFile(t, filepath.Join(dir, "aoa.toml"), "conventions_file = \"CONVENTIONS.md\"\nverify = [[\"test\", \"-f\", \"prompt.txt\"]]\n"+string(toml))

	_, err = doJSON(t, "--repo", dir, "one")
	require.ErrorContains(t, err, "`test -f prompt.txt` fails on your last commit", "its verify is the check")

	res, err = doJSON(t, "--repo", dir, "--no-check", "one", "two")
	require.NoError(t, err)
	prompt := gitIn(t, dir, "show", res.Goal.Branch+":prompt.txt")
	require.Contains(t, prompt, "always say please")
	require.Contains(t, prompt, "2 separate tasks, each done by a different agent")
}

// Ctrl-C stops the agents and says how to carry on; carrying on finishes what
// was left without doing again what had landed.
func TestDoResumesAnInterruptedRun(t *testing.T) {
	dir := doRepo(t, nil)
	calls := filepath.Join(t.TempDir(), "calls")
	gate := filepath.Join(t.TempDir(), "go")
	scriptAgent(t, dir, taskOf+`echo "$task" >> "`+calls+`"
if [ "$task" = slow ] && [ ! -f "`+gate+`" ]; then sleep 60; fi
touch "$task.txt"`)
	cmd := exec.Command(os.Args[0], "do", "--repo", dir, "--no-check", "quick", "slow")
	cmd.Env = append(os.Environ(), "AOA_TEST_CLI=1")
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(calls)
		runs, lerr := listRuns(dir)
		if err != nil || lerr != nil || len(runs) != 1 || !strings.Contains(string(b), "slow") {
			return false
		}
		v, err := runView(runs[0])
		return err == nil && v.Totals.Merged == 1
	}, 30*time.Second, 50*time.Millisecond, "the quick task lands while the slow one works")
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	werr := cmd.Wait()
	require.Equal(t, exitInterrupted, cmd.ProcessState.ExitCode(), "%v\n%s", werr, out.String())
	require.Contains(t, out.String(), "aoa do --resume g-")

	writeFile(t, gate, "")
	res, err := doJSON(t, "--repo", dir, "--resume")
	require.NoError(t, err)
	require.False(t, res.Interrupted)
	require.Subset(t, filesOn(t, dir, res.Goal.Branch), []string{"quick.txt", "slow.txt"})
	b, err := os.ReadFile(calls)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(b), "quick"), "landed work is not done again")

	_, err = doJSON(t, "--repo", dir, "--resume")
	require.ErrorContains(t, err, "nothing to resume")
}

// Two runs in one repository are independent: neither waits for the other, and
// neither sees the other's tasks.
func TestDoRunsDoNotShareAnything(t *testing.T) {
	dir := doRepo(t, nil)
	first, err := doJSON(t, "--repo", dir, "--agent", "mock", "--no-check", "one")
	require.NoError(t, err)
	second, err := doJSON(t, "--repo", dir, "--agent", "mock", "--no-check", "two")
	require.NoError(t, err)
	require.NotEqual(t, first.Goal.Branch, second.Goal.Branch)
	require.Len(t, second.Goal.Tickets, 1)
	require.NotContains(t, filesOn(t, dir, second.Goal.Branch), first.RunID+"/1.txt")
}

// The other commands find a run by its id, and the reading ones find the latest
// without one. A command that writes never picks a run by itself.
func TestOtherCommandsFindRuns(t *testing.T) {
	dir := doRepo(t, nil)
	first, err := doJSON(t, "--repo", dir, "--agent", "mock", "--no-check", "the first task")
	require.NoError(t, err)
	time.Sleep(10 * time.Millisecond)
	_, err = doJSON(t, "--repo", dir, "--agent", "mock", "--no-check", "the second task")
	require.NoError(t, err)

	out := captureStdout(t, func() { err = cmdStatus([]string{"--path", dir}) })
	require.NoError(t, err)
	require.Contains(t, out, "the second task")
	out = captureStdout(t, func() { err = cmdStatus([]string{"--path", dir, first.RunID}) })
	require.NoError(t, err)
	require.Contains(t, out, "the first task")
	require.Contains(t, out, "git merge "+first.Goal.Branch)
	require.NoError(t, cmdWait([]string{"--path", dir, first.RunID}))
	out = captureStdout(t, func() { err = cmdEvents([]string{"--path", dir}) })
	require.NoError(t, err)
	require.Contains(t, out, "TicketCreated")

	require.ErrorContains(t, cmdGoal([]string{"--path", dir, "one more"}), "not an aoa workspace")
	writeFile(t, filepath.Join(dir, "aoa.toml"), "concurrency = 2\n")
	out = captureStdout(t, func() { err = cmdStatus([]string{"--path", dir}) })
	require.NoError(t, err)
	require.Contains(t, out, "the second task", "an aoa.toml with settings does not hide the runs")
	require.ErrorContains(t, cmdStatus([]string{"--path", dir, "g-nope"}), "no run")
}

func TestDoRefusesWhatItCannotStart(t *testing.T) {
	repo := doRepo(t, nil)
	empty := t.TempDir()
	unborn := t.TempDir()
	gitIn(t, unborn, "init", "-q", "--template=")
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no task":            {[]string{"--repo", repo}, "say what to do"},
		"not a repository":   {[]string{"--repo", empty, "x"}, "not inside a git repository"},
		"no commit":          {[]string{"--repo", unborn, "--agent", "mock", "x"}, "no commit yet"},
		"flag after a task":  {[]string{"--repo", repo, "x", "--no-check"}, "came after the text"},
		"contradiction":      {[]string{"--repo", repo, "--agent", "mock", "--check", "true", "--no-check", "x"}, "contradict"},
		"unknown agent":      {[]string{"--repo", repo, "--agent", "nobody", "--no-check", "x"}, "unknown backend"},
		"nothing to resume":  {[]string{"--repo", repo, "--resume"}, "nothing to resume"},
		"resume unknown run": {[]string{"--repo", repo, "--resume", "g-x"}, "no run"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := doJSON(t, c.args...)
			require.ErrorContains(t, err, c.want)
			if name != "not a repository" && name != "no commit" {
				require.Equal(t, []string{"main"}, branches(t, repo))
				runs, err := listRuns(repo)
				require.NoError(t, err)
				require.Empty(t, runs, "a run that never started leaves nothing")
			}
		})
	}
}

func TestDetectGateKnowsHowProjectsAreTested(t *testing.T) {
	// Which Python there is must not depend on the machine running the test.
	bin := t.TempDir()
	py3 := filepath.Join(bin, "python3")
	if runtime.GOOS == "windows" {
		py3 += ".exe"
	}
	require.NoError(t, os.WriteFile(py3, []byte("#!/bin/sh\n"), 0o755))
	t.Setenv("PATH", bin)
	venv := "env PYTHONPATH=src:. DIR/.venv/bin/python -m pytest"
	pkg := `{"scripts":{"test":"vitest run"}}`
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"go":                    {map[string]string{"go.mod": "module x"}, "go build ./... && go test ./..."},
		"rust":                  {map[string]string{"Cargo.toml": ""}, "cargo test"},
		"npm":                   {map[string]string{"package.json": pkg}, "npm test"},
		"pnpm":                  {map[string]string{"package.json": pkg, "pnpm-lock.yaml": ""}, "pnpm test"},
		"yarn":                  {map[string]string{"package.json": pkg, "yarn.lock": ""}, "yarn test"},
		"bun":                   {map[string]string{"package.json": pkg, "bun.lock": ""}, "bun run test"},
		"npm init's own script": {map[string]string{"package.json": `{"scripts":{"test":"echo \"Error: no test specified\" && exit 1"}}`}, ""},
		"no test script":        {map[string]string{"package.json": `{"name":"x"}`}, ""},
		"no test script, make":  {map[string]string{"package.json": `{"name":"x"}`, "Makefile": "check: lint\n"}, "make check"},
		"npm monorepo":          {map[string]string{"package.json": `{"workspaces":["a"],"scripts":{"test":"x"}}`, "package-lock.json": ""}, "npm ci && npm test"},
		"pnpm monorepo":         {map[string]string{"package.json": pkg, "pnpm-lock.yaml": "", "pnpm-workspace.yaml": ""}, "pnpm install --frozen-lockfile && pnpm test"},
		"uv":                    {map[string]string{"pyproject.toml": "", "uv.lock": ""}, "uv run pytest"},
		"python":                {map[string]string{"setup.py": ""}, "python3 -m pytest"},
		"python with a venv":    {map[string]string{"pyproject.toml": "", ".venv/bin/python": ""}, venv},
		"make test over check":  {map[string]string{"Makefile": "check: test\n\ntest:\n\ttrue\n"}, "make test"},
		"make without tests":    {map[string]string{"Makefile": "build:\n\ttrue\ntest := no\n"}, ""},
		"nothing":               {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.Contains(c.want, "venv") {
				t.Skip("no env command")
			}
			dir := t.TempDir()
			for f, content := range c.files {
				writeFile(t, filepath.Join(dir, f), content)
			}
			gate, _ := detectGate(dir)
			require.Equal(t, strings.ReplaceAll(c.want, "DIR", dir), gateString(gate))
		})
	}
}

// Agents are found by asking each one whether it is signed in, Claude Code
// first, and the message for a signed-out one names the command to run.
func TestDetectAgentsAsksEachOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-ins are shell scripts")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	harness := func(name, want string) {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n[ \"$*\" = \""+want+"\" ]\n"), 0o755))
	}
	ready, out := detectAgents()
	require.Empty(t, ready)
	require.ErrorContains(t, noAgentError(out), "no coding agent found")

	harness("claude", "signed out")
	ready, out = detectAgents()
	require.Empty(t, ready)
	require.EqualError(t, noAgentError(out), "Claude Code installed but not signed in — run `claude auth login` first")

	c := checkOneBackend("claudecode", config.Config{})
	require.False(t, c.ok, "doctor finds the same thing")
	require.Equal(t, "run `claude auth login`", c.fix)

	harness("codex", "login status")
	harness("claude", "auth status")
	c = checkOneBackend("claudecode", config.Config{})
	require.True(t, c.ok)
	require.Contains(t, c.detail, "signed in")
	ready, _ = detectAgents()
	require.Equal(t, []string{"claudecode", "codex"}, ready)
}

// A run's setup is undone when a signal stops it, though its context is dead.
func TestDoCleansUpWhenStoppedDuringTheCheck(t *testing.T) {
	dir := doRepo(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := startRun(ctx, dir, []string{"one"}, doOptions{agents: "mock", check: "sleep 30"}, &strings.Builder{})
	require.Equal(t, exitInterrupted, exitCode(err), "%v", err)
	runs, err := listRuns(dir)
	require.NoError(t, err)
	require.Empty(t, runs)
	require.Len(t, strings.Split(gitIn(t, dir, "worktree", "list"), "\n"), 1)
}

// An attempt that is still going has not been made yet.
func TestRunStatusCountsAttempts(t *testing.T) {
	for status, want := range map[state.TicketStatus]string{
		state.StatusRunning:  "▸ working, attempt 2",
		state.StatusClaimed:  "▸ working, attempt 2",
		state.StatusProposed: "▸ being checked, attempt 2",
		state.StatusReady:    "· waiting after 2 attempts",
		state.StatusMerged:   "✓ landed after 2 attempts",
		state.StatusFailed:   "✗ did not land after 2 attempts",
	} {
		out := func(attempts int) string {
			return renderRun(api.StatusView{Settled: true, Goals: []api.GoalView{{ID: "g-1", Tickets: []api.TicketView{
				{ID: "g-1/1", Title: "fix the parser", Status: string(status), Attempts: attempts},
			}}}}, workspace{})
		}
		require.Contains(t, out(2), want+"\n")
		require.NotContains(t, out(1), "attempt")
	}
}
