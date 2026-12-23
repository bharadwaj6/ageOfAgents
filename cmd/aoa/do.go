package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
	"github.com/bharadwaj6/ageOfAgents/internal/config"
	"github.com/bharadwaj6/ageOfAgents/internal/ledger"
	"github.com/bharadwaj6/ageOfAgents/internal/orchestrator"
	"github.com/bharadwaj6/ageOfAgents/internal/state"
	"github.com/bharadwaj6/ageOfAgents/internal/worktree"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

// A run is what one `aoa do` starts: a workspace of its own at
// <repo>/.aoa/runs/<goal-id>, holding the settings it used (aoa.toml), its Event
// Log, and the git worktrees its agents and its Gate work in (ADR 023). It is an
// ordinary workspace, so every other command works on it, and two runs in one
// repository share nothing but git.
//
// It sits inside the checkout, under a directory that ignores itself, so that a
// tool which looks for its dependencies in parent directories (Node does) finds
// the ones already installed there.
const (
	runsDir = ".aoa/runs"
	treeDir = "tree" // the worktree changes are combined and tested in
)

// exitInterrupted is `aoa do`'s status when a signal stopped it before its tasks
// were done: 128 + SIGINT, as a shell reports it.
const exitInterrupted = 130

// doOptions are `aoa do`'s flags.
type doOptions struct {
	repo, check, agents string
	noCheck, asJSON     bool
	parallel            int
	maxUSD              float64 // see budget
	maxTokens           int
	usdSet, tokensSet   bool
}

func cmdDo(args []string) error {
	fs := flag.NewFlagSet("do", flag.ExitOnError)
	describe(fs, "aoa do — hand coding tasks to agents and get back one tested branch.\n\n"+
		"Run it inside any git repository. Each quoted task gets its own agent, in its\n"+
		"own git worktree. A finished task is added to one new branch only if your tests\n"+
		"pass with it and everything added before it. Your checkout is never touched:\n"+
		"agents start from your last commit, and the branch is yours to merge.\n\n"+
		"It uses the Claude Code or Codex you are signed in to, and finds your test\n"+
		"command by itself. Settings in an aoa.toml at the root of the repository are\n"+
		"respected. Exits 0 when every task landed and 1 when any did not.",
		`aoa do "add a --json flag to list" "fix the date parser for leap years"`)
	var o doOptions
	fs.StringVar(&o.repo, "repo", ".", "the git repository, or any directory inside it")
	fs.StringVar(&o.check, "check", "", "shell command that must pass before a task lands (default: found from the project's files)")
	fs.BoolVar(&o.noCheck, "no-check", false, "land tasks without testing them")
	fs.StringVar(&o.agents, "agent", "", "agent to use, or several in order of preference: claude,codex (default: those you are signed in to)")
	fs.IntVar(&o.parallel, "parallel", 0, "how many agents work at once (default 4)")
	fs.Float64Var(&o.maxUSD, "max-usd", 0, "stop starting work once this run has cost this many dollars; 0 = no limit (default 5 for each task)")
	fs.IntVar(&o.maxTokens, "max-tokens", 0, "stop starting work once this run has used this many tokens; 0 = no limit (default 2 million for each dollar)")
	fs.BoolVar(&o.asJSON, "json", false, "print only the result, as one JSON line (pkg/api DoResult)")
	resume := fs.Bool("resume", false, "carry on with an interrupted run instead: aoa do --resume [run-id]")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := rejectStrayFlags(fs.Args()); err != nil {
		return &exitError{code: 2, err: err}
	}

	fs.Visit(func(f *flag.Flag) {
		o.usdSet = o.usdSet || f.Name == "max-usd"
		o.tokensSet = o.tokensSet || f.Name == "max-tokens"
	})
	if os.Getenv(agent.InsideEnv) != "" {
		return &exitError{code: 2, err: errors.New("this is already an agent that aoa started for one task: do the task yourself, here")}
	}

	ctx, stop := untilStopped()
	defer stop()

	top, err := repoRoot(ctx, o.repo)
	if err != nil {
		return err
	}
	out := io.Writer(os.Stdout)
	if o.asJSON {
		out = io.Discard
	}
	if *resume {
		if fs.NArg() > 1 {
			return &exitError{code: 2, err: fmt.Errorf("--resume takes at most one run id")}
		}
		ws, err := findRun(top, fs.Arg(0))
		if err != nil {
			return &exitError{code: 2, err: err}
		}
		return driveRun(ctx, ws, o, out)
	}

	tasks, err := doTasks(fs.Args())
	if err != nil {
		return &exitError{code: 2, err: err}
	}
	ws, err := startRun(ctx, top, tasks, o, out)
	if err != nil {
		return err
	}
	return driveRun(ctx, ws, o, out)
}

// doTasks is the tasks named on the command line, one per argument.
func doTasks(args []string) ([]string, error) {
	var tasks []string
	for _, a := range args {
		if a = strings.TrimSpace(a); a != "" {
			tasks = append(tasks, a)
		}
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("say what to do, one quoted task each: aoa do \"fix the login redirect\" \"add a --json flag\"")
	}
	return tasks, nil
}

// repoRoot is the top of the working tree dir is in.
func repoRoot(ctx context.Context, dir string) (string, error) {
	top, err := worktree.OpenRepo(dir).TopLevel(ctx)
	if err != nil {
		return "", fmt.Errorf("%s is not inside a git repository — run `aoa do` in the project you want changed", dir)
	}
	return top, nil
}

// startRun sets a run up to the point where agents can start: settings chosen,
// worktree cut, the project's own checks shown to pass on the code as it is, and
// the tasks on the run's Event Log. Whatever goes wrong before the tasks are on
// the log leaves nothing behind.
func startRun(ctx context.Context, top string, tasks []string, o doOptions, out io.Writer) (ws workspace, err error) {
	repo := worktree.OpenRepo(top)
	base, err := repo.RevParse(ctx, "HEAD^{commit}")
	if err != nil {
		return ws, fmt.Errorf("%s has no commit yet — agents start from your last commit, so make one first", top)
	}
	cfg, err := runConfig(top, base, o)
	if err != nil {
		return ws, err
	}

	// Before anything is created: a mistyped agent must not leave a run behind.
	for _, name := range append([]string{cfg.Backend}, cfg.FallbackBackends...) {
		if _, err := buildBackendSingle(name, cfg); err != nil {
			return ws, err
		}
	}

	id := newGoalID()
	if ws, err = workspaceAt(filepath.Join(top, filepath.FromSlash(runsDir), id)); err != nil {
		return ws, err
	}
	if err := os.MkdirAll(ws.root, 0o755); err != nil {
		return ws, fmt.Errorf("create the run's directory: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, discardRun(repo, ws))
		}
	}()
	if err := makeAoaDir(top); err != nil {
		return ws, err
	}
	if err := cfg.Save(ws.configPath); err != nil {
		return ws, err
	}
	if err := ensureTree(ctx, repo, ws, base); err != nil {
		return ws, err
	}

	fmt.Fprintf(out, "%s · %s\n", plural(len(tasks), "task"), agentLine(cfg))
	fmt.Fprintf(out, "from %s\n", baseLine(ctx, repo, base))
	if err := checkBase(ctx, cfg, filepath.Join(ws.root, treeDir), "no agent was started", out); err != nil {
		return ws, err
	}

	led, err := ledger.Open(ws.ledgerPath)
	if err != nil {
		return ws, err
	}
	return ws, submitTasks(led, id, tasks)
}

// runConfig is the settings a run uses: the repository's own aoa.toml when it
// has one, then what aoa finds out for itself, then the flags.
func runConfig(top, base string, o doOptions) (config.Config, error) {
	cfg, own, err := ownConfig(top)
	if err != nil {
		return cfg, err
	}
	if own {
		if cfg.ConventionsFile != "" {
			cfg.ConventionsFile = resolve(top, cfg.ConventionsFile)
		}
		if cfg.Backend == "mock" {
			cfg.Backend = "" // what `aoa init` writes before anyone has chosen
		}
	}
	// A run is one Goal, and its budget is what the flags say (doOptions.budget).
	if cfg.MaxUsdPerGoal == config.DefaultMaxUsdPerGoal {
		cfg.MaxUsdPerGoal = -1
	}
	if cfg.MaxTokensPerGoal == config.DefaultMaxTokensPerGoal {
		cfg.MaxTokensPerGoal = -1
	}
	cfg.Repo = treeDir
	cfg.Delivery = config.DeliveryConfig{Mode: "branch", Base: base}

	switch {
	case o.agents != "":
		names, err := agentNames(o.agents)
		if err != nil {
			return cfg, err
		}
		cfg.Backend, cfg.FallbackBackends = names[0], names[1:]
	case cfg.Backend == "":
		ready, signedOut := detectAgents()
		if len(ready) == 0 {
			return cfg, noAgentError(signedOut)
		}
		cfg.Backend, cfg.FallbackBackends = ready[0], ready[1:]
	}

	if err := chooseCheck(&cfg, top, o); err != nil {
		return cfg, err
	}
	if o.parallel > 0 {
		cfg.Concurrency = o.parallel
	}
	// An agent hands a task on after failing it twice, so with one standing by
	// two attempts would never reach it.
	if !own && len(cfg.FallbackBackends) > 0 {
		cfg.MaxAttempts = 3
	}
	return cfg, nil
}

// chooseCheck settles what has to pass before a change is accepted: what the
// flags say, else the repository's own aoa.toml, else what its files tell.
func chooseCheck(cfg *config.Config, top string, o doOptions) error {
	switch {
	case o.noCheck && o.check != "":
		return &exitError{code: 2, err: fmt.Errorf("--check and --no-check contradict each other")}
	case o.noCheck:
		cfg.Verify = nil
	case o.check != "":
		cfg.Verify = [][]string{shellCommand(o.check)}
	case cfg.Verify == nil:
		cfg.Verify, _ = detectGate(top)
	}
	if cfg.Verify == nil {
		cfg.Verify = [][]string{} // "nothing to run", where nil means "use the default"
	}
	return nil
}

// ownConfig is the settings in top's aoa.toml, or the defaults when it has none,
// with the agent and the check left empty where nobody has chosen them.
func ownConfig(top string) (cfg config.Config, own bool, err error) {
	path := filepath.Join(top, config.FileName)
	if !fileExists(path) {
		cfg = config.Default()
		cfg.Backend, cfg.Verify = "", nil
		return cfg, false, nil
	}
	if cfg, err = config.Load(path); err != nil {
		return cfg, true, err
	}
	if reflect.DeepEqual(cfg.Verify, config.Default().Verify) {
		cfg.Verify = nil // not set in the file, or the same as is found for Go
	}
	return cfg, true, nil
}

// explainSandbox says what is behind git not being allowed to write to .git: an
// agent's shell, which may change the project's files and not its history.
func explainSandbox(err error) error {
	for _, sign := range []string{"Operation not permitted", "Read-only file system"} {
		if err != nil && strings.Contains(err.Error(), sign) {
			return fmt.Errorf("aoa is running in a sandbox that keeps it from writing to .git, and probably its agents from the network.\n"+
				"Run this command outside the sandbox: from an agent, ask the user to allow that. Nothing was started.\n\n%w", err)
		}
	}
	return err
}

// What a run may spend for each of its tasks when nobody has said. Most tasks
// take a fraction of it; it is there for the one that goes in circles. Tokens
// stand in for dollars with an agent that does not report those, such as Codex.
const (
	usdPerTask   = 5.0
	tokensPerUSD = 2_000_000
)

// budget is what one start of a run with that many open tasks may spend. Naming
// one of the two limits moves the other along with it.
func (o doOptions) budget(open int) state.Budget {
	b := state.Budget{USD: float64(open) * usdPerTask}
	if o.usdSet {
		b.USD = o.maxUSD
	} else if o.tokensSet {
		b.USD = float64(o.maxTokens) / tokensPerUSD
	}
	b.Tokens = int(b.USD * tokensPerUSD)
	if o.tokensSet {
		b.Tokens = o.maxTokens
	}
	return b
}

// budgetLine says what b allows.
func budgetLine(b state.Budget) string {
	var parts []string
	if b.USD > 0 {
		parts = append(parts, fmt.Sprintf("$%.2f", b.USD))
	}
	if b.Tokens > 0 {
		n := strconv.Itoa(b.Tokens)
		if b.Tokens >= 1_000_000 {
			n = fmt.Sprintf("%.4gM", float64(b.Tokens)/1e6)
		}
		parts = append(parts, n+" tokens")
	}
	return strings.Join(parts, " or ")
}

// openTasks counts the tasks on a run's log that have not ended.
func openTasks(events []api.Event) (n int, err error) {
	s, err := state.Fold(events)
	if err != nil {
		return 0, err
	}
	for _, t := range s.Tickets {
		if !t.Status.IsTerminal() {
			n++
		}
	}
	return n, nil
}

// makeAoaDir makes sure top has the directory aoa keeps its own things in. It
// ignores itself, so git shows nothing new in the checkout and no file of the
// user's is edited to make it so.
func makeAoaDir(top string) error {
	dir := filepath.Join(top, ".aoa")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o644); err != nil {
		return fmt.Errorf("ignore .aoa: %w", err)
	}
	return nil
}

// agentNames turns "claude,codex" into backend names. "claude" is what the
// command is called, so it is accepted for the backend named claudecode.
func agentNames(list string) ([]string, error) {
	var names []string
	for _, n := range strings.Split(list, ",") {
		n = strings.TrimSpace(n)
		if n == "claude" {
			n = "claudecode"
		}
		if n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, &exitError{code: 2, err: fmt.Errorf("--agent names no agent: want claude, codex or another from `aoa doctor`")}
	}
	return names, nil
}

// noAgentError says what to sign in to, or what to install.
func noAgentError(signedOut []string) error {
	if len(signedOut) > 0 {
		how := make([]string, len(signedOut))
		for i, n := range signedOut {
			how[i] = "`" + agent.CLIPresetSignIn(n) + "`"
		}
		return fmt.Errorf("%s installed but not signed in — run %s first", agentList(signedOut, " and "), strings.Join(how, " or "))
	}
	return errors.New("no coding agent found — install Claude Code (https://claude.com/claude-code) or Codex (https://developers.openai.com/codex) and sign in, or name another with --agent")
}

// asTyped is a check's command the way the user gave it, without the shell that
// shellCommand put around it.
func asTyped(line string) string { return strings.TrimPrefix(line, "sh -c ") }

// shellCommand runs a command line the way the user would type it.
func shellCommand(line string) []string {
	if runtime.GOOS == "windows" {
		return []string{"cmd", "/C", line}
	}
	return []string{"sh", "-c", line}
}

// submitTasks puts the run's one Goal and its tasks on the log, in one append: a
// Goal without its tasks would be given a single one covering all of them.
func submitTasks(led *ledger.Ledger, id string, tasks []string) error {
	text := tasks[0]
	if len(tasks) > 1 {
		var b strings.Builder
		fmt.Fprintf(&b, "%d separate tasks, each done by a different agent:", len(tasks))
		for i, t := range tasks {
			fmt.Fprintf(&b, "\n%d. %s", i+1, t)
		}
		text = b.String()
	}
	_, err := led.Update(func([]api.Event) ([]api.Event, error) {
		goal, err := api.NewEvent(api.GoalSubmitted, "do", api.GoalSubmittedPayload{GoalID: id, Text: text, Source: "do"})
		if err != nil {
			return nil, err
		}
		events := []api.Event{goal}
		for i, t := range tasks {
			tid := fmt.Sprintf("%s/%d", id, i+1)
			ev, err := api.NewEvent(api.TicketCreated, "do", api.TicketCreatedPayload{TicketID: tid, GoalID: id, Title: t, IdempotencyKey: tid})
			if err != nil {
				return nil, err
			}
			events = append(events, ev)
		}
		return events, nil
	})
	if err != nil {
		return fmt.Errorf("record the tasks: %w", err)
	}
	return nil
}

// ensureTree makes sure the run's combining worktree exists, detached at ref. A
// finished run gives its tree back, so a resumed one may need it again.
func ensureTree(ctx context.Context, repo *worktree.Repo, ws workspace, ref string) error {
	tree := filepath.Join(ws.root, treeDir)
	if fileExists(filepath.Join(tree, ".git")) {
		return nil
	}
	if err := repo.AddDetached(ctx, tree, ref); err != nil {
		return fmt.Errorf("create the run's worktree: %w", explainSandbox(err))
	}
	return nil
}

// discardRun removes a run that never started: its worktree and its directory.
func discardRun(repo *worktree.Repo, ws workspace) error {
	ctx := context.Background() // also when it was a signal that stopped the setup
	var errs []error
	if tree := filepath.Join(ws.root, treeDir); fileExists(tree) {
		errs = append(errs, repo.RemoveDetached(ctx, tree))
	}
	errs = append(errs, os.RemoveAll(ws.root))
	return errors.Join(errs...)
}

// baseOutputLines is how much of a failing check `aoa do` shows.
const baseOutputLines = 25

// checkBase runs the checks on the code as it is, in tree, before anything else
// starts. A check that already fails would reject every change, whatever was in
// it, after all of them had been paid for. nothing says what therefore did not
// happen.
func checkBase(ctx context.Context, cfg config.Config, tree, nothing string, out io.Writer) error {
	if len(cfg.Verify) == 0 {
		fmt.Fprintf(out, "UNCHECKED: no test command to run, so nothing is tested (name one with --check \"...\")\n\n")
		return nil
	}
	line := asTyped(gateString(cfg.Verify))
	fmt.Fprintf(out, "checking that `%s` passes before any change ... ", line)
	v, err := gateFor(cfg, cfg.Verify)
	if err != nil {
		return err
	}
	res := v.Run(ctx, tree)
	if ctx.Err() != nil {
		fmt.Fprintln(out, "stopped")
		return &exitError{code: exitInterrupted, err: errors.New("stopped before any agent started")}
	}
	if res.Passed {
		fmt.Fprintf(out, "yes\n\n")
		return nil
	}
	fmt.Fprintf(out, "no\n\n")
	return fmt.Errorf("%s: `%s` fails on your last commit, so no change could pass it.\n\n%s\n\n"+
		"It ran in a fresh checkout of that commit, without your uncommitted or ignored files. Fix it, name another\n"+
		"command with --check \"...\", or go without testing with --no-check",
		nothing, asTyped(res.Failed), indent(strings.TrimSpace(lastLines(res.Output, baseOutputLines))))
}

// findRun is the run to carry on with: the one named, or the latest one that is
// not finished.
func findRun(top, id string) (workspace, error) {
	if id != "" {
		ws, err := workspaceAt(filepath.Join(top, filepath.FromSlash(runsDir), id))
		if err != nil {
			return ws, err
		}
		if !fileExists(ws.ledgerPath) {
			return ws, fmt.Errorf("no run %q in %s", id, top)
		}
		return ws, nil
	}
	runs, err := listRuns(top)
	if err != nil {
		return workspace{}, err
	}
	for _, ws := range runs {
		v, err := runView(ws)
		if err != nil {
			return ws, err
		}
		if !v.Settled {
			return ws, nil
		}
	}
	return workspace{}, fmt.Errorf("nothing to resume in %s: every run is finished", top)
}

// listRuns lists a repository's runs, the most recently active first.
func listRuns(top string) ([]workspace, error) {
	paths, err := filepath.Glob(filepath.Join(top, filepath.FromSlash(runsDir), "*", ".aoa", "events.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	type run struct {
		ws   workspace
		last int64
	}
	var runs []run
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue // removed since the listing
		}
		ws, err := workspaceAt(filepath.Dir(filepath.Dir(p)))
		if err != nil {
			return nil, err
		}
		runs = append(runs, run{ws, fi.ModTime().UnixNano()})
	}
	slices.SortFunc(runs, func(a, b run) int { return cmp.Or(cmp.Compare(b.last, a.last), cmp.Compare(a.ws.root, b.ws.root)) })
	out := make([]workspace, len(runs))
	for i, r := range runs {
		out[i] = r.ws
	}
	return out, nil
}

// runView is a run's status, as `aoa status --json` reports it.
func runView(ws workspace) (api.StatusView, error) {
	cfg, err := config.Load(ws.configPath)
	if err != nil {
		return api.StatusView{}, err
	}
	led, err := ledger.Open(ws.ledgerPath)
	if err != nil {
		return api.StatusView{}, err
	}
	events, err := led.Read()
	if err != nil {
		return api.StatusView{}, err
	}
	v, _, err := statusView(events, cfg.Pricing, state.Budget{})
	return v, err
}

// driveRun runs the Scheduler over a run until its tasks are done, showing
// progress as it goes, then reports the result.
func driveRun(ctx context.Context, ws workspace, o doOptions, out io.Writer) error {
	id := filepath.Base(ws.root)
	cfg, err := config.Load(ws.configPath)
	if err != nil {
		return err
	}
	repo := worktree.OpenRepo(ws.checkout())
	if err := ensureTree(ctx, repo, ws, cfg.Delivery.Base); err != nil {
		return err
	}
	led, err := ledger.Open(ws.ledgerPath)
	if err != nil {
		return err
	}
	before, err := led.Read()
	if err != nil {
		return err
	}

	open, err := openTasks(before)
	if err != nil {
		return err
	}
	budget := o.budget(open)
	if !budget.IsZero() {
		fmt.Fprintf(out, "stops starting work at %s (--max-usd)\n", budgetLine(budget))
	}
	show := newProgress(out, before, cfg.Pricing)
	led.SetAppendHook(show.observe)
	err = withSchedulerLock(ws, led, true, func() error {
		orch, err := buildOrchestrator(ws, led, budget, show.waiting)
		if err != nil {
			return err
		}
		return orch.Run(ctx)
	})
	led.SetAppendHook(nil)
	show.close()
	if errors.Is(err, errSchedulerBusy) {
		return &exitError{code: exitSchedulerBusy, err: fmt.Errorf("run %s is already going in another process — follow it with `aoa status %s --watch`", id, id)}
	}
	interrupted := ctx.Err() != nil
	reason := "the run reached its spending limit" // the one way Run ends early without an error
	var gone *orchestrator.UnavailableError
	switch {
	case interrupted:
		reason = "it was stopped"
	case errors.As(err, &gone):
		reason = gone.Error()
	case err != nil:
		return fmt.Errorf("%w\n\nNothing that landed is lost. Carry on with: aoa do --resume %s", err, id)
	}

	v, err := runView(ws)
	if err != nil {
		return err
	}
	views, err := namedGoals(v, []string{id})
	if err != nil {
		return err
	}
	res := api.DoResult{
		Schema: api.ContractVersion, RunID: id, Path: ws.root, Base: cfg.Delivery.Base,
		Check: gateString(cfg.Verify), Interrupted: !v.Settled, Goal: views[0],
	}
	if res.Interrupted {
		res.Reason = reason
	} else {
		if err := tidyRun(repo, ws, res.Goal); err != nil {
			fmt.Fprintf(os.Stderr, "aoa: could not tidy up after the run: %v\n", err)
		}
	}
	if o.asJSON {
		if err := printJSON(res); err != nil {
			return err
		}
	} else {
		printResult(out, res, ws, time.Since(show.begin))
	}
	return doOutcome(res, interrupted)
}

// tidyRun gives back what a finished run no longer needs: its combining
// worktree, and its branch when nothing landed on it. What a failed task left is
// kept, for someone to look at.
func tidyRun(repo *worktree.Repo, ws workspace, g api.GoalView) error {
	ctx := context.Background()
	var errs []error
	if tree := filepath.Join(ws.root, treeDir); fileExists(tree) {
		errs = append(errs, repo.RemoveDetached(ctx, tree))
	}
	if len(g.Commits) == 0 {
		errs = append(errs, repo.DeleteBranch(ctx, "aoa/"+worktree.SanitizeBranch(g.ID)))
	}
	return errors.Join(errs...)
}

// doOutcome is the error `aoa do` exits with: nil when every task landed.
func doOutcome(res api.DoResult, interrupted bool) error {
	landed, total := landedTasks(res.Goal)
	switch {
	case landed == total && !res.Interrupted:
		return nil
	case res.Interrupted:
		err := fmt.Errorf("stopped with %d of %s landed: %s\nCarry on with: aoa do --resume %s", landed, plural(total, "task"), res.Reason, res.RunID)
		if interrupted {
			return &exitError{code: exitInterrupted, err: err}
		}
		return err
	default:
		return fmt.Errorf("%d of %s did not land", total-landed, plural(total, "task"))
	}
}
