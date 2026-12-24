# Get started

You need `aoa` ([install it](install.md)), git, and [Claude Code](harnesses/claude-code.md) or
[Codex](harnesses/codex.md), signed in.

## Your first tasks

Go to a git repository of yours, commit what you want the agents to build on, and name one or more tasks:

```bash
aoa do "add a --json flag to list" "fix the date parser for leap years"
```

It first says what it is going to do: which agents, from which commit, and with which test command. It runs that command
once before any agent starts, because if your tests fail already, no change could pass them. If it picked the wrong one,
name it with `--check "make test"`.

Write a task the way you would tell a colleague who cannot ask you anything back: what should be different, and how one
can see that it is. Tasks run at the same time, so one that needs another's result belongs in the same task or in a
later run.

To try it without an agent and without cost, add `--agent mock`. It writes one small file for each task.

## What comes back

```
2 of 2 tasks landed on aoa/g-86e5de21

  see it    git diff HEAD...aoa/g-86e5de21
  take it   git merge aoa/g-86e5de21
```

The work is on a new branch. Your files, your branch and your uncommitted changes are as they were, and nothing was
pushed. To drop it, delete the branch.

If a task failed, the others still landed. `aoa status` says why it failed and where its unfinished work is.

## When it stops

Press Ctrl-C at any time, close the laptop, or run out of usage on every agent you have. Later:

```bash
aoa do --resume
```

It carries on from what was done. [`aoa do`](cli.md#aoa-do) lists what it does by itself for each kind of trouble.

## What it may do

!!! warning "The agents run as you"

    They can read your files, use your credentials and reach the network, as when you run them yourself. Codex runs
    in its own sandbox, and Claude Code does not. [Security](security.md) has the detail.

A run stops starting new work at $5 for each task, or the same in tokens. `--max-usd` changes that.

## Next

- [Use it from your agent](plugin.md), so that you can ask for a run where you already work.
- [`aoa combine`](cli.md#aoa-combine) tests branches you already have together.
- [An `aoa.toml`](config-reference.md) in the repository sets the test command, the agents and the limits for everyone.

## A workspace, step by step

`aoa do` is one run. A **workspace** is for work that keeps coming: goals submitted over time, by you, a script or an
issue tracker, and merged onto one branch or delivered as pull requests. The rest of this page goes through one with the
offline `mock` backend and shows the parts that `aoa do` uses too. `aoa quickstart` runs the same steps in one go.

### Step 1: Create a Workspace

A **workspace** is a directory where `aoa` keeps everything: your project's git repo, the Event Log, configuration, and worker sandboxes.

```bash
aoa init --path ./workspace --repo ./demo
```

**What just happened?**
- `./workspace/.aoa/` — the Event Log and worktree storage
- `./workspace/aoa.toml` — configuration file (Backend, Gate commands, concurrency)
- `./workspace/CONVENTIONS.md` — coding rules injected into every agent prompt
- `./workspace/demo/` — a minimal Go module (your target repo)

#### Or: adopt your own repo

To point `aoa` at an **existing** repository instead of a scaffolded demo, use
`--adopt`. It works on whatever branch the repo is currently checked out on
(`main`, `master`, a feature branch — `aoa` cuts worker branches from `HEAD`),
writes nothing into your tree, and auto-detects a sensible Gate:

```bash
aoa init --path . --adopt /path/to/my-repo
```

`aoa` sniffs the project and writes a starting `verify` Gate into `aoa.toml` —
`go build`/`go test` for a `go.mod`, `npm test` for a `package.json`,
`python -m pytest` for a Python project, or `make test` for a `Makefile`. Review
and adjust it (provisioning the test environment is your job — see
[ADR 009](design/adr/009-live-evaluation-out-of-hermetic-suite.md)). `init` never
overwrites an existing `aoa.toml`; pass `--force` to replace one.

### Step 2: Submit a Goal

A **Goal** is what you want done, in plain English. The Scheduler will break it into Tasks automatically.

```bash
aoa goal --path ./workspace "Add a greeting function to the main package"
```

Check the current state:

```bash
aoa status --path ./workspace
```

You should see your Goal listed with a pending Task.

### Step 3: Run the Scheduler

The **Scheduler** reads the Event Log, finds ready Tasks, dispatches Workers (AI agents) to execute them, and merges verified results into `main`.

```bash
aoa run --path ./workspace
```

**What just happened?**
1. The Scheduler created a Task from your Goal
2. A Worker claimed the Task and worked in an isolated git worktree
3. The **Gate** ran your verification commands (`go build`, `go test`)
4. The **Merge Queue** merged the passing change into `main`

By default, `aoa.toml` uses the `mock` Backend — a deterministic, offline simulator. No API keys or network access needed. This is exactly how the test suite works too.

### Step 4: Inspect the Results

See what happened:

```bash
# Goal and Task states
aoa status --path ./workspace

# Event-by-event audit trail
aoa events --path ./workspace tail

# Full event stream (filterable by type)
aoa events --path ./workspace tail --count 20
```

Every action is recorded in the Event Log. You can replay it to reconstruct any past state.

### Step 5: Use a Real AI Agent

Ready to run a real coding agent? Edit `aoa.toml`:

```toml
backend = "grok"
```

Then submit a new goal and run again:

```bash
aoa goal --path ./workspace "Add unit tests for the greeting function"
aoa run  --path ./workspace
```

The Scheduler invokes the `grok` Backend, which drives a real coding agent as a subprocess in the Task's isolated worktree. Its changes are merged only if they pass your Gate. `grok` authenticates from your local grok.com login — no API key — and reports its own true token counts, which is why it is the backend the loop was verified end to end on. `claudecode` works the same way with the `claude` CLI.

!!! warning "Before you point a real backend at a repo you care about"

    **`aoa` does not confine the agent.** It runs commands the model chooses, as your user, with your
    files, your credentials and your network. The worktree is a working directory, not a boundary, and
    `sandbox = "docker"` isolates the *Gate*, not the agent. Run real backends where you would run
    untrusted code — [Security](security.md) has the detail, per backend.

### Step 6: Customize the Gate

The **Gate** is the set of commands that every code change must pass before it can merge. Customize it in `aoa.toml`:

```toml
verify = [
  ["go", "build", "./..."],
  ["go", "test", "./..."],
  ["golangci-lint", "run"]
]
```

This is how `aoa` guarantees that `main` is always green — no change lands without passing your build, tests, and linter.

### Concepts Recap

| Concept | What it is |
|---|---|
| **Goal** | What you want done |
| **Task** | A piece of work, auto-created from a Goal |
| **Worker** | An AI agent executing one Task in isolation |
| **Proposal** | What a Worker returns — a candidate change plus a reasoning trace. The Merge Queue, not the Worker, decides its fate |
| **Event Log** | Append-only record of everything — the single source of truth |
| **Scheduler** | Deterministic loop: reads log → dispatches workers → drives merges |
| **Gate** | Your build/test commands that every change must pass |
| **Merge Queue** | Serializes merges to `main` — only Gate-passing code lands |
| **Backend** | The AI engine (`mock` offline fixture; `grok` / `claudecode` for real work) |

### Next Steps

- **[Architecture](design/architecture.md)** — how the Scheduler, Event Log, and Merge Queue fit together
- **[Architecture Decision Records](design/adr/README.md)** — the design decisions and the research behind them
- **[Success Metrics](design/metrics.md)** — how we measure whether the design works
