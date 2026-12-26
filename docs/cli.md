# CLI reference

Every command, every flag. `aoa --help` prints a shorter version of this; `aoa <command> --help` prints
one command's synopsis, example and flags.

## Conventions

**Flags come before positional text.** Go's `flag` package stops at the first non-flag argument, so a
flag written after the text is silently swallowed into it:

```bash
aoa goal --path ./ws "fix the parser"     # correct
aoa goal "fix the parser" --path ./ws     # rejected, with an explanation
```

**`--path DIR` selects the workspace** and defaults to `.` — except `aoa quickstart`, which defaults to
`./workspace` because it creates one. Four commands take no `--path` at all, because they don't read a
workspace: `bench`, `eval`, `version` and `completion`. `sessions` takes `--repo DIR` instead: it
reads a git repository, not a workspace.

## Doing work in your own repository

### `aoa do`

Hand coding tasks to agents and get back one tested branch. Run it inside any git repository; there is
nothing to set up first.

```bash
aoa do "add a --json flag to list" "fix the date parser for leap years"
```

Each quoted argument is one task with its own agent, in its own git worktree. The first line of a task becomes its
commit message, so a longer one is best written as a title, an empty line and the details. If your project checks
commit messages, write the title the way it wants, such as `fix: …`: its hooks run on these commits too. A finished
task is added to a new branch, `aoa/<run-id>`, only if your tests pass with it **and** everything added before it, so
two changes that each work alone and break together do not both land. Agents start from your last commit. Your
checked-out files, your branch and your uncommitted changes are not touched, and nothing is pushed: you look at the
branch and merge it.

| Flag | Default | |
|---|---|---|
| `--check CMD` | found from the project's files | shell command that must pass before a task lands |
| `--no-check` | `false` | land tasks without testing them |
| `--agent LIST` | those you are signed in to | agent to use, or several in order of preference, such as `claude,codex`; any configured backend name works |
| `--parallel N` | `4` | how many agents work at once |
| `--max-usd N` | `5` for each open task | stop starting work once this run has cost this many dollars; `0` is no limit |
| `--max-tokens N` | 2 million for each dollar | the same in tokens, for agents that report no cost, such as Codex |
| `--resume` | `false` | carry on with an interrupted run: the latest unfinished one, or the id given |
| `--repo DIR` | `.` | the repository, or any directory inside it |
| `--json` | `false` | print only the result, as one JSON line (`DoResult` in `pkg/api/contract.go`) |

**The agent.** Claude Code if you are signed in to it, then Codex. With both, the second takes over when the
first cannot go on, and gets a task that the first has failed twice.

**What agents may not do.** They follow the project's instructions and not your personal ones, and `git push`
leads nowhere for them. They still run as you: see [Security](security.md).

**The check.** The first of these that the root of the repository has:

| Found | Check |
|---|---|
| `go.mod` | `go build ./... && go test ./...` |
| `Cargo.toml` | `cargo test` |
| `package.json` with a real `test` script | the `test` script, with npm, pnpm, yarn or bun, going by the lock file; a monorepo installs its packages first |
| `pyproject.toml`, `setup.py` or `requirements.txt` | `pytest`, through `uv` or the project's `.venv` when there is one |
| a `Makefile` with a `test` or `check` target | that target |

It runs once on your last commit before any agent starts. If it already fails, no agent is started, because
no change could pass it. When nothing is found the tasks still land, and every line about them says
**unchecked**: nothing has shown that they work.

**Settings.** An `aoa.toml` at the root of the repository is respected ([reference](config-reference.md)),
except for `repo` and `[delivery]`, which `aoa do` decides.

**When something goes wrong.** Only a wrong change uses up one of a task's attempts.

| What happens | What `aoa do` does |
|---|---|
| an agent reaches its usage limit | the other agent carries on with the unfinished work, in the same directory |
| every agent is at its limit | waits until the first one is back, if that is within six hours; otherwise stops and says when |
| the connection or the model's service fails | the other agent carries on; with none, tries again after 15 seconds, then less and less often |
| an agent is signed out | the other agent carries on; with none, stops and names the command to sign in |
| an agent's process is killed or crashes | the same agent carries on with the unfinished work; from the third time in a row it counts as a failed attempt |
| the tests fail | the agent tries once more, knowing why; then the other agent gets one try |
| you press Ctrl-C, or `aoa` or the machine dies | nothing is lost: `aoa do --resume` stops any agent left over and carries on from what was done |

The design is [ADR 024](design/adr/024-an-interruption-is-not-a-failure.md).

**Where things are.** Everything about a run is in `.aoa/runs/<run-id>/`, which git ignores. It is an
ordinary workspace, so every command below works on it. `aoa status` shows the latest run, and
`aoa status <run-id>` any other; `wait`, `cancel`, `amend` and `approve` find a run by its id. The work of
a task that failed is kept there and `aoa status` says where.

**Forgetting a run.** A finished run takes up some tens of kilobytes, so there is no need to clean up after each one. A run
with a failed task, or one that was stopped, also keeps a copy of your project for each unfinished task, and that
task's branch. To delete a run that is no longer going, and that work with it:

```bash
rm -r .aoa/runs/<run-id>
git worktree prune
git branch -D $(git branch --list --format='%(refname:short)' 'aoa/<run-id>-*')   # only if a task did not land
```

The branch with the tasks that landed, `aoa/<run-id>`, stays.

Exits `0` if every task landed, `1` if any did not, `2` for a usage error, `75` if that run is already
going in another process, and `130` if it was interrupted. The design is
[ADR 023](design/adr/023-do-needs-no-workspace.md).

### `aoa combine`

Test branches together and get back one that has those that work. This is for work that is already done, by you
or by any agent: Claude Code's own subagents, for example, each leave a branch, and nothing has shown that the
branches work together. No agent runs.

```bash
aoa combine feat/search feat/export feat/rename
```

The branches are merged, in the order given, in a throwaway copy of your last commit, and your tests run on the
result. If they pass, that was the only run needed. If they fail, the branches are added one at a time, and for
each one left out it says why:

- it **conflicts**, in which files, and with which of the other branches;
- it **fails the check by itself**;
- it **passes alone and fails together** with the ones before it.

What works ends up on a new branch, `aoa/combined-<id>`, which is yours to merge. Your checkout and the branches
themselves are not touched. Changes that are not committed are not included, and it says so when a branch's
worktree has any.

| Flag | Default | |
|---|---|---|
| `--check CMD` | found as for [`aoa do`](#aoa-do) | shell command that must pass |
| `--no-check` | `false` | combine without testing: only leave out what does not merge |
| `--repo DIR` | `.` | the repository, or any directory inside it |
| `--json` | `false` | print only the result, as one JSON line (`CombineResult` in `pkg/api/contract.go`) |

Exits `0` if every branch is in, `1` if any was left out or the check already fails on your last commit, `2` for
a usage error and `130` if it was interrupted.

## Setting up a workspace

A workspace is for work that outlives one command: goals submitted over time, by a script or an issue
tracker, and merged onto one branch or delivered as pull requests.

### `aoa quickstart`

Scaffold a workspace, submit a goal and run it — `init` → `goal` → `run` → `status` in one command,
offline on the `mock` backend. Each step is printed as it runs. Refuses to run over a workspace that
already exists.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `./workspace` | workspace root to create |
| `--goal TEXT` | `add a greeting function` | the goal to submit |

### `aoa init`

Scaffold a new workspace, or adopt a repo you already have.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--repo PATH` | `./repo` | integration repo to scaffold (demo mode) |
| `--adopt PATH` | — | adopt an existing git repo at this path, on its current branch, and auto-detect its Gate |
| `--force` | `false` | overwrite an existing `aoa.toml` |

`--adopt` writes nothing into the target repo. Gate detection: `go.mod` → `go build`/`go test`,
and the others [`aoa do`](#aoa-do) lists.

### `aoa doctor`

Check that a workspace can actually run, before a run proves it can't. Verifies git, the workspace,
`aoa.toml`, the repo, `conventions_file` when set, the configured backend **and every fallback** (including, for Claude Code and Codex, that it is signed in), each
Gate command's binary, docker when `sandbox = "docker"`, what the agent is confined to, and that the
Event Log replays. Every failure prints the one action that fixes it. **Exits non-zero**, so CI can gate on it.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |

Two checks report rather than gate, and warn instead of failing:

- **`repo`** — a dirty integration repo. Workers branch from `HEAD` and will not see uncommitted changes.
- **`confinement`** — what the configured backend can reach. On anything but `mock` it names the backend
  and says it runs as your user, with your files, credentials and network; with `sandbox = "docker"` it
  adds that the sandbox covers the Gate's commands, not the agent. This is the documented design
  ([Security](security.md), [ADR 018](design/adr/018-the-agent-is-not-confined.md)), so it never changes
  the exit code.

## Running work

### `aoa goal`

Submit a Goal. Takes the objective as positional text.

```bash
aoa goal --path ./ws "add table-driven tests for parseUsage"
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--json` | `false` | print the result as one JSON line (see [Machine-readable output](#machine-readable-output)) |
| `--key K` | — | idempotency key: submitting the same key again appends nothing and returns the Goal it already names |
| `--source S` | `human` | the entry point submitting it — a front door's name, `ci`, … |
| `--ref R` | — | where the Goal came from: a URL or a tracker reference such as `linear:ENG-123` |
| `--by B` | — | who asked for it, recorded as given |

`--key` is what makes a front door safe to retry. A board poller can re-submit the same issue every cycle
with `--key linear:ENG-123`: the first call creates the Goal, every later one prints
`goal g-… already submitted (key "linear:ENG-123")` and writes nothing. Concurrent submitters of one key —
separate processes included — agree on a single Goal. `--source`, `--ref` and `--by` are stored on the
Goal so whoever reports back on it knows where to.

### `aoa run`

Run the Scheduler. By default it reconciles until all work settles, then exits `0`. Safe to re-run at
any time — a settled workspace does no work. See [Scheduling](scheduling.md).

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--once` | `false` | a single reconcile pass instead of looping |
| `--interval D` | `0` | keep reconciling every `D` until interrupted (`0` = run until settled, then exit) |
| `--max-usd F` | `0` | budget for this run in dollars; past it no new attempt or Goal starts |
| `--max-tokens N` | `0` | budget for this run in tokens |
| `--max-goals N` | `0` | how many Goals this run may start |
| `--otel` | `false` | after the run, replay the Event Log to OTLP |
| `--otel-live` | `false` | stream spans to OTLP live, as events happen |

Both OTel flags need `OTEL_EXPORTER_OTLP_ENDPOINT` — see [Observability](integrations/README.md).

In a workspace that sets `[budget] require_run_budget = true`, `aoa run` exits 2 unless it has
`--max-usd` or `--max-tokens`; `--max-goals` alone is not a spend budget. See
[Configuration](config-reference.md).

**One Scheduler per workspace, and per repository.** A run holds an OS lock on `.aoa/scheduler.lock`
while it reconciles, and a second `aoa run` on the same workspace refuses rather than racing it. Goals
already on the log are not lost: the run holding the lock reconciles them before it finishes (a `--once`
run leaves them to the next run). With `--interval`, a pass that finds the workspace busy is skipped and
the loop carries on.

Two workspaces can adopt one repository, so a run also locks the repository it reconciles
(`<repo>/.git/aoa.lock`). A run refused there is refused for a different reason: the Scheduler holding
the repository replays its own Event Log and never sees this workspace's goals, so they wait for the
next `aoa run` here rather than being picked up. Both refusals exit `75`.

| Exit status | Meaning |
|---|---|
| `0` | all work settled and nothing failed during this run |
| `1` | a task failed during this run (not counting cancelled goals), a pull request could not be delivered (pr mode), or the run hit an error |
| `2` | a flag could not be parsed |
| `75` | another `aoa run` holds the workspace, or the repository it adopted (`EX_TEMPFAIL`); nothing was done |

**The status covers this run, not the workspace.** A workspace outlives the runs in it, so `aoa run`
counts only what failed after it started: a run that delivers cleanly exits `0` even where earlier runs
left failures on the log. `aoa status` still reports every failure the workspace has ever had — that is
the history, and this is the alert.

A `SIGINT` or `SIGTERM` cancels the running agents as well: both the agent process and any subprocesses it started are stopped before `aoa` exits.

### `aoa amend`

Append steering guidance to a Goal mid-run. Future dispatches pick it up; the attempt already in flight
does not.

```bash
aoa amend --path ./ws g-45973ca0 "keep the public API unchanged"
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--json` | `false` | print the result as one JSON line |

An unknown goal id is an error, and appends nothing.

### `aoa approve` · `aoa reject`

Decide a proposal parked by the approval gate (`require_approval = true`). Takes a ticket id.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--json` | `false` | print the result as one JSON line |
| `--by B` | — | who decided, recorded as given |
| `--reason R` | — (`reject`: `rejected by operator`) | why, recorded with the decision |

Repeating a decision already made — approving an approved ticket, rejecting a rejected one — succeeds,
says `already approved`/`already rejected`, and appends nothing, so a retry is safe. Contradicting one
(rejecting an approved ticket) is an error, as is deciding a ticket that is not awaiting approval.

### `aoa cancel`

Withdraw a Goal so none of its work lands — for a front door whose issue was closed. Takes a goal id.

```bash
aoa cancel --path ./ws --by linear-bot --reason "issue closed" g-45973ca0
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--json` | `false` | print the result as one JSON line |
| `--by B` | — | who cancelled, recorded as given |
| `--reason R` | — | why, recorded with the cancel |

It appends a `GoalCancelled` event; the next `aoa run` acts on it. The Scheduler creates no task for the
Goal and dispatches nothing more for it — no new attempt, no retry — and fails every task of it that is
not in flight with the reason `goal cancelled`: queued tasks, proposals waiting for the merge queue, and
proposals parked for `aoa approve`. An attempt already running is left to finish, and its proposal is
failed instead of merged. The Goal's `outcome` in `aoa status` is `cancelled` from the moment it is
cancelled. Its failed tasks do not make `aoa run` exit `1`: a cancel is a decision, not a failure.

The one thing a cancel cannot stop is a merge already executing when it lands: the merge queue checks
for a cancel immediately before each merge, not during one. Work that merged before the cancel stays
merged.

Cancelling a Goal already cancelled succeeds, says `goal g-… already cancelled`, and appends nothing, so a
retry is safe. An unknown goal id is an error, as is a Goal that has already settled as `merged`,
`delivered` or `failed` (`goal "g-…" already settled as merged; nothing to cancel`). Neither appends anything.

### Machine-readable output

With `--json`, `goal`, `amend`, `approve`, `reject` and `cancel` print exactly one line of JSON to
stdout, and nothing else. The shapes are the result types in
[`pkg/api/contract.go`](https://github.com/bharadwaj6/ageOfAgents/blob/main/pkg/api/contract.go):

```json
{"schema":1,"goal_id":"g-1a2b3c4d","duplicate":false,"seq":7}
{"schema":1,"goal_id":"g-1a2b3c4d","seq":12}
{"schema":1,"ticket_id":"g-1a2b3c4d-impl","decision":"approved","seq":20,"already_decided":false}
{"schema":1,"goal_id":"g-1a2b3c4d","seq":30,"already_cancelled":false}
```

`seq` is the sequence number of the event written — or, for a duplicate submit (`"duplicate":true`), a
repeated decision (`"already_decided":true`) or a repeated cancel (`"already_cancelled":true`), of the
original event, since nothing new was written.
`schema` is the contract version: within a version fields are only ever added, so ignore any you do not
know; renaming or removing one bumps it. Errors still go to stderr with a non-zero exit.

## Inspecting

### `aoa status`

Goals, task states, attempts, per-ticket tokens, run cost, and a "needs human" handoff naming the
preserved worktree for each failure. In a repository where you use [`aoa do`](#aoa-do) it shows the latest
run, or the one named: `aoa status g-45973ca0`.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--watch` | `false` | re-render until all work settles |
| `--interval D` | `2s` | refresh interval for `--watch` |
| `--json` | `false` | print one snapshot as a single JSON line; cannot be combined with `--watch` |

`--json` prints a `StatusView` (`pkg/api/contract.go`). It has every goal with its origin (`source`,
`ref`, `by`), its tasks, tokens, cost and merged `commits`, plus an `outcome`:

| `outcome` | Meaning |
|---|---|
| `queued` | submitted; the Scheduler has not created a task for it yet |
| `running` | some task is still in flight, or, in pr delivery mode, its pull request is not open yet |
| `awaiting_approval` | a verified task is parked for `aoa approve` / `aoa reject` |
| `merged` | every task landed |
| `delivered` | `[delivery] mode = "pr"`: every task landed on the Goal branch, which was pushed and its pull request opened (`pr_url`) |
| `failed` | nothing is in flight and some work can never land: the Gate, a rejection or the budget |
| `cancelled` | withdrawn with `aoa cancel`; none of its work lands from then on, even while an attempt finishes |

Partial success counts as `failed`: some tasks of a decomposed goal merged and others did not. The ones
that merged are still listed in `commits`. In pr delivery mode a goal whose work has all landed stays
`running` until it is delivered; `delivery_error` says why when a push or the opener failed, and the text
output prints it as `delivery pending: …` (and the pull request as `pr: …` once delivered). `last_seq` is the log position the snapshot reflects, so
`aoa events --json --since <last_seq> --follow` continues from exactly there.

Each goal also carries `conditions` — `Accepted`, `Verified`, `Delivered` and `Complete`, each with a
`status`, a `reason` and the time its status last changed. They say what `outcome` cannot, such as
whether a `running` goal is mid-attempt or only waiting for its push. Every type and reason is listed in
[Is it done?](backend.md#is-it-done).

### `aoa wait`

Block until each named goal is complete, then exit with how it ended — for a script or CI step that
submitted work and needs the answer. Takes one or more goal ids.

```bash
aoa wait --path ./ws --timeout 1h g-45973ca0
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--timeout D` | `0` | give up after this long and exit `4`; `0` waits indefinitely |
| `--poll D` | `500ms` | how often to re-read the Event Log |
| `--json` | `false` | print each goal's final view (`GoalView`) as one JSON line, in the order named |

A goal is complete when its `Complete` condition is `True`: merged, delivered, failed, or cancelled with
no attempt still finishing. `aoa wait` exits `0` if every goal named merged or was delivered, `1` if any
failed or was cancelled, and `4` if `--timeout` expired first, naming what each goal was still waiting
on. No goal, or an id the Event Log does not hold, is a usage error (`2`) reported at once.

It waits for the goals it names and nothing else, so an old failure elsewhere in the workspace does not
change its answer. It only reads the log: something must be running `aoa run` for a goal to move, and a
goal parked for `aoa approve` waits until someone decides.

### `aoa sessions`

What every agent session in a repository has done — including sessions `aoa` did not start
([ADR 022](design/adr/022-record-sessions-aoa-did-not-start.md)). Each linked git worktree is one
session, so the four Claude Code or Codex terminals you already have open are four sessions. It needs
no workspace and no `aoa.toml`, and it reads git only.

```
$ aoa sessions --repo ~/Projects/myrepo
Sessions in /Users/me/Projects/myrepo — changes measured against main

SESSION     BRANCH          FILES  TESTS  GATE          LAST CHANGE
s-4cddb586  agent/flaky     1*     1 !    not run       3m ago
s-df26979e  agent/login     1      —      pass          12m ago
s-3b057c93  agent/refactor  6      —      FAIL (stale)  2h ago

* uncommitted changes

Test files touched — the Gate cannot vouch for a tree that rewrote its own tests:
  s-4cddb586  auth_test.go
```

| Flag | Default | |
|---|---|---|
| `--repo DIR` | `.` | the repository to read; any of its worktrees will do |
| `--base REF` | the main worktree's branch | what changes are measured against |
| `--all` | `false` | also list sessions whose worktree has been removed |

`FILES` counts what differs from the base, committed and not; `*` marks a tree with uncommitted or
untracked changes. `TESTS` counts the files among them that look like tests, fixtures or test-runner
config — a session that rewrote the tests it is judged by. `GATE` is the last `aoa sessions check`
verdict, and `(stale)` means the tree has changed since that verdict was recorded. A session whose
worktree has been removed stays on the log with what it last showed; `--all` lists it as
`worktree gone`, and otherwise a footer counts the hidden ones. A worktree removed and re-created at
the same path is a new session.

Worktrees on `aoa/*` branches are `aoa`'s own attempts and Goal branches. They are already on the
workspace's Event Log (see `aoa status`), so they are not listed or recorded here; a note counts them.

Observations are appended to an Event Log at `<git-common-dir>/aoa/events.jsonl` — inside `.git`, so
nothing is written into a working tree, and every worktree of the repo shares one log. Running the
command twice over an unchanged repository appends nothing.

### `aoa sessions check`

Run the Gate on one session's working tree and record the verdict. Name the session by ID, by a unique
prefix of it, by branch, or by path.

```
$ aoa sessions check --gate "go test ./..." agent/login
s-df26979e  agent/login
  gate: go test ./...

Gate passed.
```

| Flag | Default | |
|---|---|---|
| `--repo DIR` | `.` | the repository to read |
| `--base REF` | the main worktree's branch | what changes are measured against |
| `--gate CMD` | detected from the project | a Gate command, split on spaces (no shell); repeat for several |

Without `--gate` the command is sniffed from the project the same way `aoa init --adopt` sniffs it
(`go build ./... && go test ./...` for a Go module, and so on). The exit status is non-zero when the
Gate fails, so a script can use it.

This is a report, not a merge. It says whether that tree is green now; it says nothing about the
integration branch, which only the merge queue may change. The verdict is recorded against a
fingerprint of the tree, so the next `aoa sessions` marks it stale once the session edits anything
else. Files the Gate itself leaves behind, untracked — a coverage profile, build output — do not count
as an edit: the command names them (`note: the Gate left untracked files: cover.out`) and the verdict
stays current. If a tracked file changes while the Gate runs, the verdict covers only what it saw and
shows as stale.

### `aoa events`

Inspect the Event Log — the append-only record every other number is derived from. It is also how a
program driving `aoa` follows what happened ([the backend contract](backend.md) shows the whole loop): `--json`, `--since` and `--follow` read the log as a
resumable JSONL stream.

```bash
aoa events --path ./ws tail --count 20
aoa events --path ./ws replay --type Merged
aoa events --path ./ws --json --since 41    # every event after seq 41, one JSON object per line
aoa events --path ./ws --json --since 41 --follow    # ...then each new event as it is appended
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--count N` | `20` | events to show for `tail` (`0` = all); cannot be combined with `--since` |
| `--type T` | — | print only events of type `T` |
| `--json` | `false` | print each event as its Event Log line, byte for byte |
| `--since N` | — | print every event with a seq greater than `N` |
| `--follow` | `false` | then keep printing events as they are appended, until interrupted |
| `--poll D` | `500ms` | how often `--follow` checks the log |

Subcommands: `tail` (default) and `replay`, which adds each event's payload. `aoa feed` is a deprecated
alias for `events tail`.

#### Reading the log from a program

`--json` prints the log's own lines, unmodified: one JSON object per line, the event envelope
(`seq`, `type`, `ts`, `actor`, `payload` — see
[`pkg/api/events.go`](https://github.com/bharadwaj6/ageOfAgents/blob/main/pkg/api/events.go)). The
bytes are copied, not re-encoded, so a field a newer `aoa` adds to the envelope reaches you even through
an older binary.

`--since N` is the cursor. It prints *every* event whose seq is greater than `N`, which is why it refuses
an explicit `--count` — a tail would silently drop events you have not seen. `tail` and `replay` select
the same events under `--since`; in text mode `replay` still adds the payload. To consume the log
incrementally:

1. Read once with `--since 0`.
2. Keep the `seq` of the last line you received.
3. Next time, pass that seq to `--since`. You get exactly the events appended since, none of them twice.

`--type T` filters what is printed, not the cursor, so filtered output skips the seqs of other events.
Resume from the last seq you *received*: every event you skipped was of another type.

`--follow` turns the read into a stream: after printing its selection, it checks the log every `--poll`
and prints each event appended since, in order, until interrupted (SIGINT or SIGTERM). It prints only
complete lines, never one a writer is part-way through, and polls without taking the log's lock, so
it never holds up `aoa run`. If it exits, restart it with `--since` set to the last seq you received and nothing is lost
or repeated. Should the log be truncated or replaced under it, `--follow` reads it again from the start
and skips every seq it has already passed.

### `aoa diagnose`

A MAST-style failure-mode histogram for a run — where attempts died, grouped by cause.

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--json` | `false` | emit JSON instead of a markdown table |

### `aoa otel export`

Replay a finished Event Log to OTLP traces and metrics, post hoc. Off by default; observability is a
replay projection, never hot-path instrumentation ([ADR 012](design/adr/012-observability-as-replay-projection.md)).

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |

## Evaluation and benchmarking

### `aoa eval`

Run end-to-end tasks against real repos and report per-task success, tokens and `$`. **No `--path`** —
it reads a task file instead of a workspace.

| Flag | Default | |
|---|---|---|
| `--tasks F` | — | TOML task file (required) |
| `--backend B` | `mock` | `mock`, `claudecode`, `codex`, `cursor`, `gemini`, `grok`, `openai`, `anthropic`, or a configured plugin |
| `--json` | `false` | emit JSON instead of a markdown table |
| `--price P` | `0` | flat USD per million tokens (`0` = unpriced) |
| `--price-file F` | — | TOML `[pricing]` file, model → USD/Mtok, for per-model cost |
| `--max-cost $` | `0` | stop launching tasks once cumulative `$` crosses this ceiling (`0` = no cap) |
| `--otel` | `false` | export each task's Event Log to OTLP |

See [results with real agents](design/live_eval.md).

### `aoa bench`

The hermetic coordination benchmark. Offline, no workspace, no `--path`.

| Flag | Default | |
|---|---|---|
| `--json` | `false` | emit JSON instead of a markdown table |

## Serving

### `aoa serve`

A GitHub webhook server: an `@aoa <goal>` issue comment queues a Goal — if the commenter is trusted.
The Goal records the issue's URL as its ref and the commenter's login as who asked. It is keyed on the
delivery id, so a redelivery appends nothing.

| Flag | Default | |
|---|---|---|
| `--port N` | `8080` | port to listen on |
| `--path DIR` | `.` | workspace root |
| `--secret S` | — | GitHub webhook secret |
| `--allow LIST` | `OWNER,MEMBER,COLLABORATOR` | comma-separated `author_association` values that may queue work; case-insensitive |

`--allow` accepts GitHub's `author_association` values: `OWNER`, `MEMBER`, `COLLABORATOR`, `CONTRIBUTOR`,
`FIRST_TIMER`, `FIRST_TIME_CONTRIBUTOR`, `MANNEQUIN`, `NONE`. An unknown or empty value stops the server
at startup. An `@aoa` comment from anyone outside the list is answered `200 ignored` — not an error
status, which GitHub would redeliver — queues nothing, and logs one line naming the commenter.

!!! warning "Always set `--secret`, and keep `--allow` narrow"
    Without `--secret`, anyone who can reach the port can queue work that runs an agent on your machine,
    and can forge the `author_association` that `--allow` checks. With it, `--allow` decides who may queue
    work: adding `CONTRIBUTOR` or `NONE` lets strangers on a public repository run agents on your machine.
    See [Scheduling](scheduling.md) and [`SECURITY.md`](https://github.com/bharadwaj6/ageOfAgents/blob/main/SECURITY.md).

`serve` only takes work in: it never comments back, and nothing else in `aoa` does either
([ADR 019](design/adr/019-reporting-back-belongs-to-the-front-door.md)). Telling the issue what
happened is the front door's job — see [reporting back](backend.md#reporting-back).

No public endpoint? The reference front door in [`examples/github-issues`](https://github.com/bharadwaj6/ageOfAgents/tree/main/examples/github-issues) polls issues labelled `aoa` instead of receiving webhooks, and reports each outcome back to its issue.

### `aoa ui`

A web view of the workspace, updated live as the Event Log grows. The overview lists every Goal with its
outcome and its four conditions, plus the workspace totals, the day budget and the merge queue. A Goal's
page shows how it is executing:

- where the Goal came from, and its conditions, each with its reason and the time it last changed;
- its tasks, indented by decomposition depth, with attempts, tokens, the merged commit, and why a failed
  task failed, including the Gate's output and the preserved worktree;
- its event timeline, one row per event, each with its raw payload.

![aoa ui: three goals, two merged and one failed](assets/readme/ui-overview-light.png#only-light)
![aoa ui: three goals, two merged and one failed](assets/readme/ui-overview-dark.png#only-dark)

The page can also act, through the same verbs as the CLI and with the same checks. It can submit a goal,
amend or cancel one, and approve or reject a proposal parked by `require_approval`.

```bash
aoa ui  --path ./ws --by alice            # http://127.0.0.1:7070/
aoa run --path ./ws --interval 5s         # in another terminal: the view never runs the Scheduler
```

| Flag | Default | |
|---|---|---|
| `--path DIR` | `.` | workspace root |
| `--addr HOST:PORT` | `127.0.0.1:7070` | address to listen on |
| `--by B` | — | who is acting, recorded on every goal, cancel and decision the page makes, as given |
| `--read-only` | `false` | serve the view only; every write is refused |

Goals submitted from the page record `ui` as their source. **`aoa ui` never runs the Scheduler.** A
goal submitted here waits, queued, until an `aoa run` picks it up, and the page says so.

!!! warning "It has the CLI's authority, so it stays on this machine"
    There is no login: whoever can reach the page can do what `aoa goal`, `cancel` and `approve` can.
    It listens on loopback and answers only requests addressed to a loopback hostname. Writes must be
    same-origin JSON requests, so a page on another site cannot drive it. A non-loopback `--addr` is
    refused unless `--read-only` is set. To use it from another machine, tunnel the port instead:
    `ssh -L 7070:127.0.0.1:7070 host`. See [ADR 021](design/adr/021-a-local-web-view-is-the-cli-in-a-browser.md).

Its JSON endpoints are the CLI's contract under other names. `/api/status` is `aoa status --json`, and
`/api/events?since=N` is `aoa events --json --since N --follow` delivered as Server-Sent Events. A
front door should drive the CLI, which is the supported contract; these endpoints serve the page.

## Shell integration

### `aoa version`

Print the version, commit and build date, plus Go version and OS/arch. No flags.

### `aoa completion`

Print a shell completion script. Takes one positional argument: `bash`, `zsh` or `fish`.

```bash
aoa completion zsh  > "${fpath[1]}/_aoa"   # then: compinit
aoa completion bash > /etc/bash_completion.d/aoa
aoa completion fish > ~/.config/fish/completions/aoa.fish
```
