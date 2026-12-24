package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/proc"
)

// subtaskFence is the fenced-block tag the agent uses to return a decomposition
// instead of editing code. The block body is a JSON array of subtasks.
const subtaskFence = "aoa:subtasks"

// usageFence is an optional fenced block the agent may emit to report token
// usage, e.g. ```aoa:usage {"tokens": 1234} ```. Best-effort: absent or
// unparseable usage simply yields 0, keeping cost accounting opt-in.
const usageFence = "aoa:usage"

// maxFailureChars bounds how much prior-attempt Gate output is fed back into a
// retry prompt, keeping token cost predictable. The tail is kept because build
// and test failures report the actual error at the end of their output.
const maxFailureChars = 2000

// defaultClaudeArgs let the headless agent actually apply its edits. Without a
// permission mode, `claude -p` runs but declines to write files, so every Task
// would fail with "agent produced no changes". acceptEdits auto-approves file
// edits within the worktree (the worktree is the agent's sandbox; the Gate, not
// the agent, decides what merges).
//
// `--output-format json` is what makes cost accounting real on this backend.
// The CLI reports its own true token counts, cost and model id; without it
// stdout is prose and the only fallback is asking the model to self-report,
// which produces a confident invented number. A fabricated cost is worse than
// a missing one.
var defaultClaudeArgs = []string{"--permission-mode", "acceptEdits", "--output-format", "json", "-p"}

// defaultGrokArgs let the headless grok agent apply its edits, mirroring
// claudecode: without a permission mode the CLI runs but declines to write
// files, so every Task would fail with "agent produced no changes". The worktree
// is the agent's sandbox; the Gate, not the agent, decides what merges.
//
// `--output-format json` is what makes cost accounting real on this backend.
// The CLI reports its own true token counts and model id in that envelope.
var defaultGrokArgs = []string{"--permission-mode", "bypassPermissions", "--output-format", "json", "-p"}

// defaultCodexArgs drive `codex exec`, OpenAI's headless mode.
//
// Two traps, both verified against `codex exec --help` (v0.139.0):
//
//   - There is no "-p" here, and that is deliberate. For codex `-p` is
//     `--profile`; borrowing claude's pattern would pass the entire prompt as a
//     config-profile name. codex takes the prompt as a positional, which the
//     append-last rule already gives us.
//   - `codex exec` defaults to a *read-only* sandbox, so without
//     `--sandbox workspace-write` the agent runs, changes nothing, and every
//     Task fails with "agent produced no changes".
//
// `--json` emits the JSONL event stream parseJSONLStream reads.
var defaultCodexArgs = []string{"exec", "--json", "--sandbox", "workspace-write"}

// defaultCursorArgs drive `cursor-agent` in headless mode.
//
// `-p` here is `--print`, a *boolean* — unlike claude's `-p`, it takes no value.
// The prompt is a positional, which is why `cursor-agent -p "<prompt>"` appears
// to work: the prompt lands as the positional, not as -p's argument.
//
// `--force` allows commands that are not explicitly denied, and `--trust`
// accepts the workspace without prompting: aoa hands the agent a git worktree
// it has never seen, which cursor would otherwise stop to ask about.
//
// Deliberately absent: `-w/--worktree`. cursor would create its own worktree
// under ~/.cursor/worktrees and aoa would find no changes in the one it made.
//
// cursor's JSON envelope carries no token or cost fields at all, so this backend
// reports zero tokens unless the agent emits an aoa:usage fence.
//
// PARTIALLY VERIFIED: every flag above was read off `cursor-agent --help`
// (2026.05.01), but no end-to-end run has been done — the machine this was
// written on has the binary without a logged-in account, and cursor exits with
// "Authentication required" before it reaches the prompt.
var defaultCursorArgs = []string{"-p", "--force", "--trust", "--output-format", "json"}

// defaultGeminiArgs drive Google's `gemini` CLI headless.
//
// UNVERIFIED: gemini is not installed on the machine this was written on, so
// these flags come from the vendor's published reference rather than a live run.
// `-y/--yolo` is deprecated upstream in favour of `--approval-mode yolo`. The
// JSON envelope puts the agent's prose in `response`; its `stats` block is
// documented only as "token usage and API latency metrics", so no token field is
// claimed here — reporting zero beats inventing a field name.
var defaultGeminiArgs = []string{"--approval-mode", "yolo", "--output-format", "json", "-p"}

var ensureGrokLeader sync.Once

// EnsureGrokLeader checks whether the grok leader is reachable and spawns it if
// not: headless grok requires authorization from a leader. It must run only
// after the $PATH check — it starts a daemon that outlives this process, and the
// hermetic suite builds this backend with an empty PATH.
func EnsureGrokLeader() {
	ensureGrokLeader.Do(func() {
		cmd := exec.Command("grok", "leader", "list")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "(Reachable)") {
			// Spawn a detached leader daemon. It outlives this process by design
			// (the CLI needs a persistent leader); surface a spawn failure rather
			// than swallow it, so a missing/broken `grok` binary is visible.
			if startErr := exec.Command("grok", "agent", "leader").Start(); startErr != nil {
				fmt.Fprintf(os.Stderr, "grok: could not start leader daemon: %v\n", startErr)
			}
		}
	})
}

// CLI drives a coding-agent CLI as a subprocess inside the task's worktree.
// Every CLI-based harness aoa supports is an instance of this one type; the
// differences between them are data, not code (see cliPresets).
//
// The prompt is always appended as the *final* argv element. That one rule
// covers every harness checked: those that take it as a flag value put the flag
// last in Args ("-p"), and those that take it as a positional simply do not.
// Because it is one element of a []string handed to exec.Command — never a
// shell string — a prompt containing backticks, $(...) or newlines is passed
// through literally. TestCLIPromptIsOneArgvElement locks that in.
type CLI struct {
	name string   // Backend name; the Model fallback, and so the [pricing] key when the harness names no model
	Bin  string   // binary to invoke
	Args []string // args inserted verbatim before the prompt
	// run executes the command and returns its stdout and stderr apart;
	// injectable for tests. dir is the working directory. nil is runCLI.
	run func(ctx context.Context, dir, name string, args ...string) (stdout, stderr string, err error)
	// setup returns arguments that go before Args, and environment variables, for
	// one task. nil when the harness needs none.
	setup func(Task) (args, env []string, err error)
}

// InsideEnv is set for every agent CLI aoa starts, and with it for what that
// starts. It is how `aoa do` knows it was called by one of aoa's own agents,
// which would hand its task on to more agents, and those to more again.
const InsideEnv = "AOA_INSIDE"

// childEnv is the environment of what an agent runs for task: aoa's own, extra,
// and what aoa sets for all of them, which wins.
func childEnv(task Task, extra ...string) []string {
	return slices.Concat(os.Environ(), extra, task.Env, []string{InsideEnv + "=1"})
}

// runCLI is the real runner. It keeps stdout and stderr apart, so the envelope
// on stdout is parsed without whatever the harness warned about on stderr, and
// calls started, when there is one, with the process it launched.
func runCLI(ctx context.Context, started func(pid int), env []string, dir, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	proc.Group(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Start()
	if err == nil {
		if started != nil {
			started(cmd.Process.Pid)
		}
		err = cmd.Wait()
		if killed(err) && ctx.Err() == nil {
			// What it had started may live on, and would go on changing a directory
			// that another agent carries on in.
			if kerr := proc.KillGroup(cmd.Process.Pid); kerr != nil {
				err = fmt.Errorf("%v, and what it started goes on: %w", err, kerr)
			}
		}
	}
	return stdout.String(), stderr.String(), err
}

// NewCLI builds a backend for any CLI harness. This is what `[backends.<name>]
// type = "cli"` in aoa.toml reaches: the same type the built-in presets use, so
// a harness aoa has never heard of is not a second-class citizen.
func NewCLI(name, bin string, args []string) *CLI {
	return &CLI{name: name, Bin: bin, Args: args}
}

// Name implements Backend.
func (c *CLI) Name() string { return c.name }

// Run implements Backend: it builds a prompt and invokes the agent in the
// worktree. The agent is expected to edit files in place.
func (c *CLI) Run(ctx context.Context, task Task) (Result, error) {
	var before, env []string
	if c.setup != nil {
		var err error
		if before, env, err = c.setup(task); err != nil {
			return Result{}, fmt.Errorf("%s: %w", c.name, err)
		}
	}
	runner := c.run
	if runner == nil {
		runner = func(ctx context.Context, dir, name string, args ...string) (string, string, error) {
			return runCLI(ctx, task.Started, childEnv(task, env...), dir, name, args...)
		}
	}
	args := slices.Concat(before, c.Args, []string{BuildPrompt(task)})

	// The output is read even on a non-zero exit: a harness that errored part
	// way through still reports what it spent, and that spend is charged.
	stdout, stderr, err := runner(ctx, task.Worktree, c.Bin, args...)
	text, tokens, model, cost := parseCLIOutput(stdout, stderr)
	if model == "" {
		model = c.name
	}
	detail, cause, reported := failureDetail(stdout, stderr)
	if err == nil && reported {
		err = errReported // claude has said "is_error" with an exit status of 0
	}
	if err != nil {
		// A harness that was stopped by its caller has not failed at anything,
		// whatever it last printed. One that ran out of time has, when the last
		// thing it reported was an error: codex waits for a lost network for as
		// long as it is let.
		var u *Unavailable
		if ctx.Err() == nil || reported && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// One that was killed had no chance to say why it ended, and what it said
			// before is about something else.
			if dead := ctx.Err() == nil && killed(err); reported || !dead {
				if u = classify(cause, time.Now()); u != nil {
					u.Err = err
				}
			}
			if u == nil && ctx.Err() == nil {
				u = killedBy(err, cause)
			}
		}
		if u != nil {
			return Result{Tokens: tokens, Model: model, CostUSD: cost}, fmt.Errorf("%s: %w", c.name, u)
		}
		// Say what the harness said: "exit status 1" alone gave a human nothing
		// to act on, and cost two retries on a harness that was merely signed
		// out.
		if detail != "" {
			return Result{Tokens: tokens, Model: model, CostUSD: cost}, fmt.Errorf("%s: %w: %s", c.name, err, detail)
		}
		return Result{Tokens: tokens, Model: model, CostUSD: cost}, fmt.Errorf("%s: %w", c.name, err)
	}
	return Result{
		Trace:    strings.TrimSpace(text),
		Summary:  task.Title,
		Subtasks: parseSubtasks(text),
		Tokens:   tokens,
		Model:    model,
		CostUSD:  cost,
	}, nil
}

// cliPreset is one supported harness, expressed as data.
type cliPreset struct {
	bin  string
	args []string
	// reportsUsage records whether the CLI tells us its own token counts. When
	// it does not, the spend governors cannot work and aoa says so out loud
	// rather than silently reporting $0 (see UsageIsReported).
	reportsUsage bool
	// preflight runs once before the first dispatch, after the $PATH check.
	preflight func()
	setup     func(Task) (args, env []string, err error) // see CLI.setup
	// login is the argv, after bin, of a command that exits 0 only when the
	// harness is signed in and makes no model call. Empty when it has none.
	login []string
	// signIn is the command a person runs to sign in, for messages.
	signIn string
	// auto ranks the harnesses `aoa do` picks on its own, lowest first; 0 means
	// it is used only when asked for by name. A row earns a rank by having been
	// run end to end by this project.
	auto int
}

// cliPresets is the list of harnesses aoa drives out of the box. Adding one is
// a row here plus, if it has its own output envelope, a case in parseCLIOutput.
//
// Verification status per row is recorded in docs/harnesses/. Rows marked
// unverified below were built from the vendor's published flags but have not
// been run end to end by this project; `[backends.<name>]` in aoa.toml shadows
// a preset, so a wrong flag can be corrected without waiting for a release.
var cliPresets = map[string]cliPreset{
	"claudecode": {bin: "claude", args: defaultClaudeArgs, setup: claudeSetup, reportsUsage: true, login: []string{"auth", "status"}, signIn: "claude auth login", auto: 1},
	"grok":       {bin: "grok", args: defaultGrokArgs, reportsUsage: true, preflight: EnsureGrokLeader},
	"codex":      {bin: "codex", args: defaultCodexArgs, reportsUsage: true, login: []string{"login", "status"}, signIn: "codex login", auto: 2},
	"cursor":     {bin: "cursor-agent", args: defaultCursorArgs},
	"gemini":     {bin: "gemini", args: defaultGeminiArgs},
}

// CLIPreset returns the built-in backend for name, if there is one.
func CLIPreset(name string) (*CLI, bool) {
	p, ok := cliPresets[name]
	if !ok {
		return nil, false
	}
	return &CLI{name: name, Bin: p.bin, Args: p.args, setup: p.setup}, true
}

// CLIPresetBin reports the binary a preset needs on $PATH, so callers can check
// for it before running any preflight.
func CLIPresetBin(name string) (string, bool) {
	p, ok := cliPresets[name]
	return p.bin, ok
}

// CLIPresetPreflight returns the preset's one-time setup hook, if any. It must
// only be called after the $PATH check: grok's spawns a detached daemon.
func CLIPresetPreflight(name string) func() {
	return cliPresets[name].preflight
}

// CLIPresetLogin returns the arguments of the preset's own "am I signed in?"
// command, or nil when it has none that costs nothing to ask.
func CLIPresetLogin(name string) []string { return cliPresets[name].login }

// CLIPresetSignIn returns the command a person runs to sign in to the preset's
// harness, or "" when aoa does not know it.
func CLIPresetSignIn(name string) string { return cliPresets[name].signIn }

// CLIAutoDetected lists the presets `aoa do` may pick without being told, in
// order of preference.
func CLIAutoDetected() []string {
	var out []string
	for name, p := range cliPresets {
		if p.auto > 0 {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool { return cliPresets[out[i]].auto < cliPresets[out[j]].auto })
	return out
}

// CLINames lists the built-in CLI backends, sorted, for help and error text.
func CLINames() []string {
	out := make([]string, 0, len(cliPresets))
	for name := range cliPresets {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// UsageIsReported says whether a backend tells aoa its own token counts. A
// backend that does not makes max_usd_per_goal and max_tokens_per_goal inert,
// which is worth warning about: a governor that silently does nothing is worse
// than no governor.
func UsageIsReported(name string) bool {
	return cliPresets[name].reportsUsage
}

// CLIOverrideReportsUsage says whether a [backends.<name>] cli block that
// shadows a preset still reports token usage. Usage is read off the harness's
// output envelope, not off the preset table (ADR 014), so an override that
// corrects a preset's flags while still running the preset's binary emits the
// same envelope and the governors do run. A block that shadows the name but
// runs some other binary is a different harness, and is not trusted.
func CLIOverrideReportsUsage(name, bin string) bool {
	p, ok := cliPresets[name]
	if !ok || !p.reportsUsage {
		return false
	}
	return filepath.Base(bin) == p.bin
}

// cliEnvelope is the union of the single-JSON-object envelopes the supported
// harnesses emit. They report the same concepts under different names — the
// agent's prose is `result` for claude and cursor, `text` for grok, `response`
// for gemini — so one struct with every key, taking the first non-empty, is
// smaller and less brittle than one struct per harness. Assuming the shapes
// matched would have produced silent zeros; naming every key means a harness
// that changes shape degrades to prose rather than lying.
type cliEnvelope struct {
	Result   string `json:"result"`   // claude, cursor
	Text     string `json:"text"`     // grok
	Response string `json:"response"` // gemini
	// TotalCostUSD is what the run cost by the harness's own reckoning (claude).
	// It is charged in preference to [pricing] × tokens (ADR 017).
	TotalCostUSD float64 `json:"total_cost_usd"`
	Usage        struct {
		TotalTokens              int `json:"total_tokens"` // grok reports a total directly
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
	ModelUsage map[string]struct {
		InputTokens  int `json:"inputTokens"`
		OutputTokens int `json:"outputTokens"`
		ModelCalls   int `json:"modelCalls"`
	} `json:"modelUsage"`
}

func (e cliEnvelope) text() string {
	for _, v := range []string{e.Result, e.Text, e.Response} {
		if v != "" {
			return v
		}
	}
	return ""
}

// total prefers the CLI's own total when it reports one. Otherwise it sums every
// category the vendor bills for — cache reads and cache creation are real
// spend — so the two paths stay comparable.
func (e cliEnvelope) total() int {
	if e.Usage.TotalTokens > 0 {
		return e.Usage.TotalTokens
	}
	u := e.Usage
	return u.InputTokens + u.OutputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

// model returns the busiest model id from modelUsage. One key is the norm; with
// several, the busiest is the one the cost should land against.
func (e cliEnvelope) model() string {
	best, id := -1, ""
	for k, u := range e.ModelUsage {
		n := u.ModelCalls
		if n == 0 {
			n = u.InputTokens + u.OutputTokens
		}
		if n > best {
			best, id = n, k
		}
	}
	return id
}

// reported says whether the envelope carries anything a harness reports: prose,
// or spend. An errored run can end with an empty `result` and still report
// what it spent, and that spend must not be lost to the prose fallback.
func (e cliEnvelope) reported() bool {
	return e.text() != "" || e.total() > 0 || e.TotalCostUSD > 0 || len(e.ModelUsage) > 0
}

// parseCLIOutput pulls the agent's prose, its true token count, the model id
// and the cost the harness reported out of whatever a harness printed, trying
// three shapes in order:
//
//  1. one JSON envelope for the whole run (claude, grok, cursor, gemini);
//  2. a JSONL event stream (codex);
//  3. prose, with the optional aoa:usage fence for self-reported counts.
//
// The structured tiers read stdout alone: the envelope is on stdout, and a
// warning, banner or deprecation notice on stderr would make it invalid JSON
// and silently charge the run nothing. stderr joins stdout only for the prose
// tier, where it is the agent's words a human reads.
//
// It degrades rather than fails: an older CLI, or a future format change, lands
// in tier 3 and reports zero tokens. Reporting zero is honest — inventing a
// number is not — and callers render an unknown cost as unknown. Only claude's
// envelope reports a cost (total_cost_usd); codex's stream reports tokens but
// no cost, so its cost is priced from [pricing].
func parseCLIOutput(stdout, stderr string) (text string, tokens int, model string, costUSD float64) {
	var env cliEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err == nil && env.reported() {
		return env.text(), env.total(), env.model(), env.TotalCostUSD
	}
	if text, tokens, ok := parseJSONLStream(stdout); ok {
		return text, tokens, "", 0
	}
	out := joinOutput(stdout, stderr)
	tokens, model = parseUsage(out)
	return out, tokens, model, 0
}

// joinOutput puts stderr after stdout: a harness prints the cause of a failure
// last, and the tail is what failureDetail keeps.
func joinOutput(stdout, stderr string) string {
	switch {
	case stderr == "":
		return stdout
	case stdout == "":
		return stderr
	case strings.HasSuffix(stdout, "\n"):
		return stdout + stderr
	default:
		return stdout + "\n" + stderr
	}
}

// parseJSONLStream reads codex's `--json` event stream. It scans line by line
// and ignores anything that is not a JSON object, so a stray non-JSON line on
// stdout does not defeat it.
func parseJSONLStream(out string) (text string, tokens int, ok bool) {
	var prose strings.Builder
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Item struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Usage struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.completed":
			if ev.Item.Type == "agent_message" && ev.Item.Text != "" {
				if prose.Len() > 0 {
					prose.WriteString("\n")
				}
				prose.WriteString(ev.Item.Text)
				ok = true
			}
		case "turn.completed":
			// cached_input_tokens is a subset of input_tokens and
			// reasoning_output_tokens of output_tokens, so summing every field
			// the event carries would double-count. These two are the total.
			tokens = ev.Usage.InputTokens + ev.Usage.OutputTokens
			ok = true
		}
	}
	return prose.String(), tokens, ok
}

// parseUsage extracts token usage from an optional "aoa:usage" fenced block
// whose body is JSON like {"tokens": 1234, "model": "..."}. Returns (0, "")
// when absent or unparseable, keeping cost accounting opt-in. The model is
// optional; callers fall back to the backend name when it is empty.
func parseUsage(out string) (int, string) {
	body, ok := fencedBlock(out, usageFence)
	if !ok {
		return 0, ""
	}
	var u struct {
		Tokens int    `json:"tokens"`
		Model  string `json:"model"`
	}
	if err := json.Unmarshal([]byte(body), &u); err != nil {
		return 0, ""
	}
	return u.Tokens, u.Model
}

// parseSubtasks extracts an emergent decomposition from agent output: a fenced
// block tagged "aoa:subtasks" whose body is a JSON array. Returns nil when the
// agent edited code instead (no block, or an unparseable/empty one).
func parseSubtasks(out string) []Subtask {
	body, ok := fencedBlock(out, subtaskFence)
	if !ok {
		return nil
	}
	var raw []struct {
		LocalID        string   `json:"local_id"`
		Title          string   `json:"title"`
		DependsOn      []string `json:"depends_on"`
		IdempotencyKey string   `json:"idempotency_key"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil || len(raw) == 0 {
		return nil
	}
	subs := make([]Subtask, 0, len(raw))
	for _, r := range raw {
		subs = append(subs, Subtask{
			LocalID:        r.LocalID,
			Title:          r.Title,
			DependsOn:      r.DependsOn,
			IdempotencyKey: r.IdempotencyKey,
		})
	}
	return subs
}

// fencedBlock returns the body of the first ```<tag> ... ``` fenced block in s.
func fencedBlock(s, tag string) (string, bool) {
	open := "```" + tag
	i := strings.Index(s, open)
	if i < 0 {
		return "", false
	}
	rest := s[i+len(open):]
	// Skip to the end of the opening fence line.
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[nl+1:]
	}
	j := strings.Index(rest, "```")
	if j < 0 {
		return "", false
	}
	return rest[:j], true
}

// BuildPrompt assembles the instruction handed to the agent. Conventions are
// included up front as shared coding rules to cut inter-agent
// misalignment (docs/design/adr/006-emergent-task-graph-blackboard.md).
func BuildPrompt(task Task) string {
	var b strings.Builder
	if task.Conventions != "" {
		b.WriteString("Project conventions (follow exactly):\n")
		b.WriteString(task.Conventions)
		b.WriteString("\n\n")
	}
	// Only when there is more to the goal than this task. Codex has read a list of
	// the tasks "each done by a different agent" as one to hand out, and did them all.
	if task.Goal != "" && !strings.Contains(task.Title, task.Goal) {
		fmt.Fprintf(&b, "For context, the goal that your task is a part of. Other agents are already doing the rest of it: "+
			"do only your own task, and do not start agents for the others.\n\n%s\n\n", task.Goal)
	}
	if task.DepContext != "" {
		b.WriteString("Completed dependencies you can build on:\n")
		b.WriteString(task.DepContext)
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "Task: %s\n\n", task.Title)
	if task.Unfinished != "" {
		fmt.Fprintf(&b, "This task was already begun, then interrupted: %s. What was done so far is in this directory, "+
			"most likely uncommitted. Look at `git status`, `git diff` and `git log -3` first, then carry on from there: "+
			"keep what is right, finish what is missing, and do not start over.\n\n", task.Unfinished)
	}
	switch {
	case task.Attempt <= 1 || task.LastFailure == "":
	case task.NoResult:
		fmt.Fprintf(&b, "This is attempt %d. The previous attempt ended without a change to verify, for the reason below. "+
			"It may have nothing to do with the task; if it is something you can avoid, avoid it.\n\n%s\n\n",
			task.Attempt, tailLines(task.LastFailure, maxFailureChars))
	default:
		fmt.Fprintf(&b, "This is attempt %d. The previous attempt failed the verification Gate "+
			"with the output below. Diagnose the cause and fix it; do not repeat the same mistake.\n\n",
			task.Attempt)
		b.WriteString("Previous Gate output:\n")
		b.WriteString(tailLines(task.LastFailure, maxFailureChars))
		b.WriteString("\n\n")
	}
	// Name the worktree: a harness with its own notion of a workspace may
	// otherwise edit somewhere other than the directory it was launched in.
	if task.Worktree != "" {
		fmt.Fprintf(&b, "Make the necessary code changes in this working directory (`%s`) and nowhere else. ",
			task.Worktree)
	} else {
		b.WriteString("Make the necessary code changes in this working directory. ")
	}
	b.WriteString("Keep changes minimal and ensure the project still builds and its tests pass. ")
	if lines := checkLines(task.Checks); len(lines) > 0 {
		fmt.Fprintf(&b, "Your result is accepted only if this passes, so run it yourself before you finish: `%s`. ", strings.Join(lines, " && "))
	}
	b.WriteString("Your result is taken from this directory and tested, so do not push, open a pull request, merge, or change " +
		"another branch. Follow the repository's own instruction files; instructions from the home directory of the " +
		"user, which are meant for sessions with them, do not apply here.\n\n")
	b.WriteString("If this task is too large to implement in one focused change, do NOT edit any " +
		"files. Instead, decompose it: output a single fenced block exactly like\n\n")
	b.WriteString("```" + subtaskFence + "\n" +
		`[{"local_id":"types","title":"define shared types","depends_on":[],"idempotency_key":"<goal>:types"},` +
		`{"local_id":"api","title":"implement the API","depends_on":["types"],"idempotency_key":"<goal>:api"}]` +
		"\n```\n\n")
	b.WriteString("Use local_id to reference sibling subtasks in depends_on. Decompose OR implement, " +
		"never both.")
	return b.String()
}

const maxFailureDetail = 400

// errReported stands in for an exit status when a harness exits 0 and says in
// its own output that the run failed.
var errReported = errors.New("the agent reported an error")

// failureDetail explains a failed run from what the harness printed. reported is
// true when the harness itself says that the run ended in an error, in one of the
// shapes the supported ones use:
//
//   - claude's envelope, with is_error and the message in result;
//   - codex's stream, whose last event is an error or a failed turn.
//
// Otherwise the detail is the tail of the output, stderr last, since the cause is
// printed last. A JSON {"type":"error"} line earlier in it still wins.
//
// cause is the part of it that may say why the run ended, which is what classify
// is to read. The rest of an output does not: events are the agent's own words,
// and a log warns of things that the run survived.
func failureDetail(stdout, stderr string) (detail, cause string, reported bool) {
	msg := ""
	var said []string
	for _, line := range strings.Split(strings.TrimSpace(joinOutput(stdout, stderr)), "\n") {
		var ev struct {
			Type    string `json:"type"`
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
		}
		if !strings.HasPrefix(strings.TrimSpace(line), "{") || json.Unmarshal([]byte(line), &ev) != nil {
			if !asideRE.MatchString(line) && !mcpRE.MatchString(line) {
				said = append(said, line)
			}
			continue // not an event: a banner, or a log line on stderr
		}
		reported = true
		switch {
		case ev.Type == "error" && ev.Message != "":
			msg = ev.Message
		case ev.Type == "turn.failed" && ev.Error.Message != "":
			msg = ev.Error.Message
		case ev.IsError:
			if ev.Result != "" {
				msg = ev.Result
			}
		default:
			reported = false // it went on after whatever error came before
		}
	}
	if msg == "" {
		cause = tailLines(strings.TrimSpace(strings.Join(said, "\n")), maxFailureDetail)
		return strings.TrimSpace(tailLines(strings.TrimSpace(joinOutput(stdout, stderr)), maxFailureDetail)), cause, reported
	}
	msg = strings.TrimSpace(msg)
	if len(msg) > maxFailureDetail {
		msg = strings.ToValidUTF8(msg[:maxFailureDetail], "") + "…"
	}
	return msg, msg, reported
}

// tailLines returns at most max trailing bytes of s, trimmed to a line boundary
// and prefixed with a truncation marker when content was dropped. Build/test
// output puts the actual failure last, so the tail is the useful part.
func tailLines(s string, max int) string {
	if len(s) <= max {
		return s
	}
	tail := s[len(s)-max:]
	if nl := strings.IndexByte(tail, '\n'); nl >= 0 && nl+1 < len(tail) {
		tail = tail[nl+1:]
	}
	return "[...truncated...]\n" + tail
}
