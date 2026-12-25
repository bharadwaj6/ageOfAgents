# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.6.2] — 2026-12-25

`aoa` works in projects with strict commit rules, and says what a project's hooks refused.

### Changed

- **Merge commits read `Merge branch '…'`**, as git writes them, instead of `merge: …`.

### Fixed

- **Tasks land in projects with strict commit rules.** A hook that wants a type on every commit message, such as `fix:`,
  refused the commits with which `aoa` merges, so nothing could land there.
- **A task whose commit message is refused stops there.** The message is the first line of the task, so another attempt
  cost as much again and was refused again. Changes that a hook refuses, such as badly formatted code, still go back to
  the agent.
- **You see what the hook said** when a project refuses a commit or a merge. `aoa do` showed only the `git` command, or
  called a refused merge a conflict.

## [0.6.1] — 2026-12-25

Better commits from `aoa do`, and a plug-in that starts it without asking twice.

### Added

- **Homebrew:** `brew install bharadwaj6/tap/aoa` on macOS.

### Changed

- **Commits say what was done, not what the agent was told.** The first line of a task is the commit subject as it was
  written. `aoa` no longer puts `feat:` in front of one that has no type, and no longer copies the rest of the task into
  the commit. The plug-in tells your agent to start every task with a title in your project's style.
- **The docs site no longer publishes working notes.** The results of testing with real agents are one short page, the
  roadmap is what is next, open or set aside, and plans, reviews and test protocols are in `docs/notes/`.

### Fixed

- **Starting `aoa` from the plug-in no longer needs an extra permission.** It told the agent to pass long tasks in a way that
  Claude Code refuses, or asks about, even where `aoa` commands are allowed.
- **`aoa status` counts the attempt that is still going as such**: "working, attempt 2", not "working after 2 attempts".

## [0.6.0] — 2026-12-24

Give `aoa` a list of coding tasks in any git repository, with nothing to set up, and get back one new branch
with what passed your tests. `aoa do` is the new way in. When an agent hits its usage limit, crashes or loses
the network, the work carries on, with the other agent if you have both Claude Code and Codex, and the task
loses no attempt. `aoa combine` does the same check for branches that agents have already finished. What was tried on
real agents, and what is not shown yet, is in [live evaluation](docs/design/live_eval.md).

**Before you upgrade a workspace**, four defaults are stricter:

- Every Goal has a spending limit, $25 or 50 million tokens, also where `max_usd_per_goal` and
  `max_tokens_per_goal` are not set or `0`, which used to mean none. For no limit, use a negative number.
- Claude Code agents no longer get your personal `CLAUDE.md`, hooks or allowed commands. Put what they need in
  the project.
- A Gate that takes longer than 30 minutes is rejected. Raise `verify_timeout` if yours does.
- A `conventions_file` that cannot be read now stops `aoa run`.

### Added

- **`aoa do "task" "task"`: work in any git repository, with nothing to set up.** Each task gets its own
  agent in its own worktree. What passes your tests, together with everything that landed before it, goes
  onto one new local branch; your checkout is never touched and nothing is pushed. It finds the agent you
  are signed in to (Claude Code, then Codex) and the project's test command, checks that the tests pass
  before any agent starts, and says **unchecked** wherever there were none. An interrupted run carries on
  with `aoa do --resume`. `aoa status` shows the latest run in a repository, and commands that take a goal
  id find its run. ([ADR 023](docs/design/adr/023-do-needs-no-workspace.md))
- **A usage limit, an outage or a crash no longer costs a task anything.** When Claude Code reaches its limit
  half way, Codex carries on in the same directory with what was done, and the other way round. With every
  agent at its limit, `aoa` waits for the first to come back. After a crash or Ctrl-C the next run stops any
  agent that was left running and carries on from the unfinished work. An agent whose process is killed carries
  on as well. None of these uses up an attempt;
  they are recorded as `WorkInterrupted`. `status --json` reports the `agent` of every task and, in
  `agents_held`, who cannot be used and until when.
  ([ADR 024](docs/design/adr/024-an-interruption-is-not-a-failure.md))
- **A plug-in for Claude Code and Codex**, installable from this repository. Your agent writes the tasks, runs
  `aoa do` in the background and reports what came back, and tests its own subagents' branches together with
  `aoa combine`. See [docs/plugin.md](docs/plugin.md). It replaces the `delegating-work-to-aoa` skill.
- **`aoa combine <branches>` tests finished branches together.** For work any agent has already done, such as
  the branches Claude Code's subagents leave. They are merged in a throwaway copy and your tests run once. If
  that fails, it finds the branch that breaks, says whether it is broken by itself or only together with the
  others, and puts the rest on a new branch.
- **`[delivery] mode = "branch"`** lands each Goal on a local branch of its own without fetching or pushing.
- **`status --json` reports `unchecked` and `cost_usd` for every task**, and a Goal that merged with no Gate
  configured is `Verified: Unknown` (`NoChecks`) instead of `True`.
- **`aoa ui`: watch a goal execute in the browser, and act on it.** `aoa status --watch` redraws a
  summary, and `aoa events --follow` prints raw lines. Neither shows one goal's whole run in one place.
  `aoa ui` serves a live local web page with every goal's outcome and conditions. Each goal gets its own
  page with its tasks (indented by decomposition depth), the Gate output behind each failure, and its
  event timeline. From the page you can submit, amend and cancel goals and approve or reject parked
  proposals, using the same verbs as the CLI. It never runs the Scheduler. It ships inside the binary
  with no build step and no dependency. It listens on loopback only unless `--read-only` is set, and it
  refuses cross-origin and DNS-rebinding requests.
  ([ADR 021](docs/design/adr/021-a-local-web-view-is-the-cli-in-a-browser.md))

- **`aoa sessions`: a ledger of every agent session in a repository, including the ones `aoa` did not
  start** ([ADR 022](docs/design/adr/022-record-sessions-aoa-did-not-start.md)). Each linked git
  worktree is a session. The command reads git only — files changed against the base branch, which of
  them are tests, whether the tree is dirty, when it last changed — and folds it into an Event Log at
  `<git-common-dir>/aoa/events.jsonl`. No workspace, no `aoa.toml`, nothing written into a working
  tree, and an observation is appended only when it says something new. `aoa sessions check <session>`
  runs the Gate on one session's tree and records the verdict against a fingerprint of that tree, so a
  later edit shows the verdict as stale; untracked files the Gate writes itself do not. Test files
  touched by a session are named in the output: an agent that rewrites the tests it is judged by is the
  thing worth seeing first. `aoa`'s own `aoa/*` worktrees are left to the workspace's log, removed
  sessions are listed only with `--all`, and a worktree re-created at the same path is a new session.

- **The Gate-precision measurement is pre-registered.** Before any instance runs, the protocol for
  [#103](https://github.com/bharadwaj6/ageOfAgents/issues/103) fixes the question, the two pinned arms
  (`agy` on `gemini-3.8-flash-high`, `grok` on `grok-4.7`, never pooled), the seeded sample, what counts
  as a scored rejection, the stopping rule and what gets published, including a null result. A resumable
  per-instance runner (`scripts/gate_precision_run.sh`) and a summary with a Wilson interval
  (`scripts/precision_summary.py`) carry it out. ([Live evaluation](docs/notes/swebench.md#protocol-for-103-pre-registered-2026-09-23-before-any-run))
- **Goals report their lifecycle as conditions, and `aoa wait` blocks until one is done.** A front door
  could only poll `status --json` and write its own list of which outcomes are final — and `running`
  meant both "a worker is mid-attempt" and "everything merged, only the push is left". Every goal now
  carries four conditions in the shape Kubernetes-style runtimes already parse: `Accepted`, `Verified`,
  `Delivered` and `Complete`, each with a reason and the time its status last changed, computed by
  replaying the log. `aoa wait <goal-id>...` returns when each is `Complete`, exiting `0` if they landed,
  `1` if any failed or was cancelled, and `4` on `--timeout`. Additive to the JSON contract; `outcome`
  is unchanged. ([ADR 020](docs/design/adr/020-task-lifecycle-is-a-projection.md))
- **`aoa diagnose` detects a flaky Gate.** With `max_attempts > 1`, a nondeterministic Gate can pass on a
  lucky run and merge a patch it rejected before. A new `flaky_gate` failure mode flags content that drew
  both a pass and a failure. It keys on the content, not the task, because a task that fails and then
  passes is what a healthy retry looks like. To make that possible, Gate verdicts now record the git tree
  they ran on (additive fields; older logs carry none). ([#104](https://github.com/bharadwaj6/ageOfAgents/issues/104))
- **A harness page for Antigravity (`agy`)**, run as a bring-your-own CLI harness under operator-side
  confinement: the flags that work headless, why it must be confined, a macOS `sandbox-exec` recipe,
  and the headless waiting trap. It is not a preset. ([#188](https://github.com/bharadwaj6/ageOfAgents/issues/188))
- **`aoa doctor` says what the agent can reach.** A `confinement` check names the backend and warns that
  it runs as you, with your files, credentials and network. The worktree is not a boundary, and
  `sandbox = "docker"` covers the Gate only. It warns rather than fails, because this is the documented
  design. ([ADR 018](docs/design/adr/018-the-agent-is-not-confined.md), [#101](https://github.com/bharadwaj6/ageOfAgents/issues/101))

### Changed

- **A spending limit is always on.** `aoa do` stops at $5 for each task unless `--max-usd` says otherwise, and a Goal in
  a workspace at $25. Both have the same limit in tokens, for agents such as Codex that report no cost. `0` in
  `max_usd_per_goal` and `max_tokens_per_goal` used to mean no limit and now means the default; a negative number
  means none.
- **Agents no longer follow your personal instructions.** Claude Code agents get the project's settings, `CLAUDE.md`
  and hooks, and not yours. How you sign in, your model and what you have denied still count. They may run your Gate's
  commands, and every agent is told what these are.
- **Agents cannot push by accident.** `git push` to the repository's remotes fails for them. Fetching works.
- **The Gate has a time limit**, `verify_timeout`, 30 minutes by default. See
  [ADR 025](docs/design/adr/025-safe-without-being-told.md) for all four.
- `aoa do` refuses to start inside an agent that `aoa` started, so tasks cannot be passed on without end. Agents
  find `AOA_INSIDE=1` in their environment. In a sandbox that protects `.git`, it says that this is the reason.
- **`aoa run` waits for a usage limit to end** when every agent is at one and the first is back within six
  hours. It used to fail the tasks. It says on stderr what it is waiting for.
- **`fallback_backends` is decided for each attempt, and recorded.** The next agent takes over at a limit, an
  outage or a breakdown, as before, and now also after the Gate has rejected a task's change twice. `aoa eval`
  names the chain as `a -> b` instead of `fallback(a -> b)`.
- **Closing the terminal stops `aoa` like Ctrl-C does**, agents included, unless it was started with `nohup`.
- **Gate detection reads the project instead of guessing from a file name.** `aoa init --adopt` used to set
  `npm test` for any `package.json` and `make test` for any `Makefile`, so a project without that script or
  target got a Gate nothing could pass. It now needs a real one, uses the package manager the lock file
  names, and knows Rust, `uv` and a project's own `.venv`.
- **An unreadable `conventions_file` is now an error.** It used to be silently dropped, so every agent ran
  without the workspace's standing instructions and nothing said so. `aoa run` now fails before
  dispatching and names the path, and `aoa doctor` reports it. An unset `conventions_file` is still fine.
  ([#196](https://github.com/bharadwaj6/ageOfAgents/issues/196))
- **The agent prompt names the worktree.** It says "in this working directory (`<path>`) and nowhere
  else". A harness that keeps its own idea of a workspace was editing somewhere other than the directory
  it was launched in. ([#197](https://github.com/bharadwaj6/ageOfAgents/issues/197))
- **`require_run_budget` accepts a token budget.** `aoa run --max-tokens N` now satisfies it, as
  `--max-usd` does. A backend that reports tokens but no cost can only be bounded that way. `--max-goals`
  alone still does not count, because it limits how many Goals start, not what they spend. ([#192](https://github.com/bharadwaj6/ageOfAgents/issues/192))
- **The reference GitHub front door reads finality from the `Complete` condition** instead of its own
  list of final outcomes. A Goal cancelled while an attempt is still finishing is now reported once it is
  `Complete`, when nothing more will land, rather than the moment the cancel is asked for.
  ([#187](https://github.com/bharadwaj6/ageOfAgents/issues/187))

### Fixed

- Starting several tasks at once could cost one of them an attempt: git gives up when it meets a worktree that
  another process is just creating. Such commands are now run again.
- **Ctrl-C while a change was being tested** used up one of the task's attempts and, in local delivery mode,
  could leave the untested merge on the checked-out branch. The change now waits for the next run.
- **Stopping `aoa` stops what the Gate's commands started**, not only the commands themselves.
- **An agent that commits its own work** is no longer reported as having made no changes.
- **An agent that reports an error and exits 0** is no longer taken to have succeeded.
- **A worktree left by an earlier process** is removed, or handed over, when its task ends.
- **A Goal over its budget no longer starts another attempt.** The per-Goal spend governor read the log
  early in a pass and the Scheduler read it again before dispatching, so a charge that landed in between
  was missed and the Goal's next task ran, and could merge, past `max_tokens_per_goal` or
  `max_usd_per_goal`. The budget is now checked again on the state that is dispatched from. A
  decomposition's children are also appended in one write with the event that charges for them, so a
  child is never visible before its cost.
- **A precision-runner arm no longer ignores a failure inside it.** The image pull and each arm ran as a
  subshell on the left of `||`, which disables `set -e` for every command in that subshell, so a failed
  reset or a crashed `aoa eval` continued and wrote a status line anyway. Each now runs outside that
  context, and a non-zero status is recorded as `error`. The reset also prunes worktree registrations
  whose directory is already gone; `aoa eval` deletes those directories and leaves the registration
  behind, which made the next reset exit 1.
  ([#223](https://github.com/bharadwaj6/ageOfAgents/issues/223))
- **Stopping `aoa run` stops its agents.** Only `--interval` runs listened for signals, so a `SIGTERM`
  to a plain `aoa run` ended it at once. The agent it had launched kept working, unsupervised, until it
  finished on its own. Every run path now cancels on `SIGINT` or `SIGTERM`. On unix the agent runs in
  its own process group, and the whole group is signalled, children included. A cancelled agent that
  exits cleanly still reads as cancelled, never as a finished attempt.
  ([#217](https://github.com/bharadwaj6/ageOfAgents/issues/217))
- **`make check` no longer fails in a shell that exports `OTEL_*`.** Three `internal/otel` tests assumed
  no OTLP settings were in the environment, so a developer with telemetry configured got a red suite on
  a clean checkout. So did an `aoa` Gate launched from that shell. The package's tests now clear
  `OTEL_*` first. ([#215](https://github.com/bharadwaj6/ageOfAgents/issues/215))
- **Each precision-runner eval starts from the same pristine commit.** `aoa eval` merges into the
  instance repository, so the next arm — and the Gate-validity `mock` run — was starting from that
  merge instead of the prepared base. The runner records the base once and resets `main` to it before
  every eval. A resumed instance with tasks but no recorded base is an `error`.
  ([#220](https://github.com/bharadwaj6/ageOfAgents/issues/220))
- **`aoa doctor` and `aoa run` no longer claim a bring-your-own CLI harness reports no token usage.**
  That was a guess from the preset table, and it was wrong for any harness whose output `aoa` can parse.
  Both now say the same thing: usage is read from the harness's output if it prints an envelope `aoa`
  recognises or an `aoa:usage` fence, and `aoa status` after the first run shows whether it was charged.
  ([#198](https://github.com/bharadwaj6/ageOfAgents/issues/198))
- **`aoa run`'s exit status describes that run, not the workspace's whole history.** It counted every
  failed task on the Event Log, so in a long-lived workspace one old failure exited every later run `1`
  forever — even runs that delivered perfectly — which made the status useless for the cron, launchd and
  Actions alerting `docs/scheduling.md` recommends it for. A run now counts only what failed after it
  started; `aoa status` still reports every failure the workspace has ever had.
  ([#156](https://github.com/bharadwaj6/ageOfAgents/issues/156))
- **A harness that wrote anything to stderr was charged nothing.** Its stdout and stderr were read as
  one buffer, so a single warning line made its JSON envelope unparseable. The attempt was charged
  0 tokens and $0, and token and cost budgets were silently inert for it. The envelope is now read from
  stdout alone. ([#189](https://github.com/bharadwaj6/ageOfAgents/issues/189))
- **A run budget could be overshot by more than ADR 017 allows.** A pass read spend before it counted
  free worker slots, so it could see the slot a finished attempt freed without the charge that freed it,
  and start work the budget had already paid for. This was seen in CI: $1.60 spent against a $1.00 limit
  with one worker. Spend is now read where the dispatch decision is made. ([#166](https://github.com/bharadwaj6/ageOfAgents/issues/166))
- **Two workspaces could run Schedulers over one repository.** A verification failure in one would roll
  back a merge the other had already recorded as `Merged`, so the Event Log claimed commits that were no
  longer on the branch. `aoa run` now also locks the repository, and exits `75` when another workspace
  holds it. That workspace's goals then wait for its own next run. ([#131](https://github.com/bharadwaj6/ageOfAgents/issues/131))
- **In local mode, a task could start from an unverified merge.** Its worktree was cut from a `HEAD`
  that was carrying a candidate merge while the Gate was still judging it. Worktrees are now cut from the
  last Gate-verified commit, as pull-request mode already was. ([#157](https://github.com/bharadwaj6/ageOfAgents/issues/157))
- **`aoa run` and `aoa doctor` wrongly said a preset override reported no token usage.** A `cli` block
  that shadows a preset and keeps its binary emits the same envelope, so its budgets were live all along.
  ([#154](https://github.com/bharadwaj6/ageOfAgents/issues/154))

## [0.5.0] — 2026-09-20

`aoa` can now take work from a task board and hand back a reviewed pull request, inside a budget it
enforces before it spends. Parts of this release were written by `aoa` itself: #143, #158 and #132 were
labelled on the tracker, and the pull requests that fixed them (#160, #167, #168) were built by an agent
in a throwaway worktree, gated by `make check`, and reviewed and merged by a human. The two metered ones
cost $0.31 and $0.25.

### Added

- **The reference front door runs on a budget, or not at all.** `examples/github-issues/aoa-github.sh
  cycle` refuses to start without `AOA_RUN_MAX_USD` and passes it to `aoa run`; `AOA_MAX_GOALS_PER_CYCLE`
  (default 1) caps how many Goals one cycle submits; intake stops when the workspace's day budget is
  spent; and `AOA_MIN_QUOTA_PCT` skips a cycle when the subscription windows `quota-axi` reports are
  low, so a fleet does not eat the quota the person at the keyboard is using. Issue comments now report
  what a Goal cost.

- **Budgets that bound a run and a day, not just a Goal** ([ADR 017](docs/design/adr/017-spend-is-bounded-before-it-happens.md)).
  `aoa run --max-usd/--max-tokens/--max-goals` bounds one run; `[budget] usd_per_day`, `tokens_per_day`
  and `goals_per_day` bound the workspace's UTC day, counted from event timestamps, so they hold across
  runs. When a limit is reached the Scheduler starts no new Goal and dispatches no new attempt, and
  records one new `BudgetExhausted` event; attempts already running finish, so a window can exceed its
  limit by at most one attempt per worker — give the harness its own per-attempt cap (claude's
  `--max-budget-usd`) and keep `concurrency` small when that matters. A run stopped by its budget exits
  `0`, because unaffordable work is not failed work. `[budget] require_run_budget` makes `aoa run`
  refuse to start without `--max-usd`, so a workspace can enforce "nothing runs here unbudgeted", and
  `aoa status` reports the day's spend against its limits. **A log containing `BudgetExhausted` cannot
  be read by an older `aoa` binary.**

- **`[delivery] mode = "pr"`: one pull request per Goal** ([ADR 016](docs/design/adr/016-deliver-a-goal-as-a-pull-request.md)).
  For a repository whose `main` is protected, aoa can now hand back a change a team can merge. Before a
  Goal's first task runs, aoa fetches `<remote>/<base>` and cuts `aoa/<goal-id>` from it. Every task of
  the Goal is cut from that branch, so a dependent task sees its siblings' merged work. The merge queue
  runs the unchanged Gate there, and only a pass moves the branch, by compare-and-swap. Once every task is
  complete, aoa pushes the branch (never with force) and runs a configurable opener, by default `gh pr
  view || gh pr create`, so a re-run after a crash still yields one pull request. It then records a new
  `Delivered` event. `aoa status` reports the Goal's `branch`, `pr_url` and the new outcome `delivered`.
  A failed push or opener is recorded as `DeliveryFailed` with the reason, shown as `delivery_error`,
  and retried by the next `aoa run`, at most once per run. `aoa run` exits `1` until it succeeds. A
  remote branch holding a commit aoa did not make is refused, never overwritten. A failed, partial or
  cancelled Goal is never pushed. Neither the remote base nor the adopted repository's checked-out branch
  is written, though the repository is left checked out, detached, at the last Goal branch it merged
  onto. Disjoint-file batching is off in pr mode. A new invariant, `DeliveredOnceAndVerified`, checks
  that each Goal is delivered at most once, only after every task is complete, and only as its branch's
  last verified commit. The default `mode = "local"` behaves as before. **A log containing `Delivered` or
  `DeliveryFailed` cannot be read by an older `aoa` binary.**
- **A reference GitHub Issues front door** ([`examples/github-issues`](examples/github-issues/README.md)).
  One bash script turns labelled issues into Goals and reports each outcome back to the issue as one
  comment. It uses only the CLI's JSON contract, `gh` and `jq`. An issue is taken only when both its
  author and whoever last applied the label are on an allowlist. The script keeps no state: a hidden
  marker in each of its own comments makes reporting idempotent and numbers the attempts, and markers in
  anyone else's comments are ignored. A final outcome removes the label, so a retry takes a person adding
  it back. Removing the label or closing the issue cancels the Goal. A conformance test,
  `cmd/aoa/frontdoor_test.go`, runs the script against the real CLI and a stand-in `gh` in `make check`.

### Changed

- **The harness's own cost is what is charged** ([ADR 017](https://bharadwaj6.github.io/ageOfAgents/design/adr/017-spend-is-bounded-before-it-happens/)).
  Where a harness reports what an attempt cost (claude's `total_cost_usd`), that figure is charged, and
  `[pricing]` × tokens is only the fallback for attempts that report none. Tokens are still recorded. The
  events that carry spend (`ProposalSubmitted`, `TicketDecomposed`, `TicketFailed`, `WorkerRestarted`)
  gain an additive `cost_usd`. `max_usd_per_goal`, `aoa status` and the OTel `aoa.cost_usd` metric all
  use it; `aoa eval` still prices tokens only.
- **`[pricing]` is documented by model id.** Its keys were always the model id the backend reports, but
  the docs and the sample config keyed it by backend name (`claudecode = 15.0`), which matched no real
  run. They now read `"claude-sonnet-5" = 3.0`; a backend that reports no model id, like codex, is still
  keyed by its name.

### Fixed

- **The live OTel projection dedupes redelivered Goals too.** #132 named the post-hoc projection, which
  aoa fixed in #168; `internal/otel/live.go` had the same gap, so a redelivered keyed submit opened a
  second, empty goal span while streaming.

- **A failing harness now says why.** A CLI backend that exited non-zero was recorded as
  `agent: grok: exit status 1`, so a task that failed because the harness was signed out looked exactly
  like one that failed for any other reason — and it cost two retries before a human saw a reason they
  could act on. The message of a JSON `{"type":"error"}` envelope, or the tail of the output, is now
  carried into the failure, bounded to 400 bytes.

- **An attempt that errored is charged what it spent.** A CLI harness that exits non-zero has its output
  read anyway, so the usage and cost it reported are charged; before, every errored attempt charged
  nothing, and a goal whose attempts all errored never tripped its budget. An envelope with an empty
  `result` is read too. The HTTP backends return the turns they had already spent with the error, and a
  fallback chain keeps what a failed backend spent. A decomposition the Scheduler rejects is charged.
- **The spend governor and `aoa status` keep one set of books.** They were two accounting paths that
  disagreed: a losing Best-of-N proposal was counted by `status` but not by the governor. Both now read
  replay's per-ticket, per-Goal and whole-log spend, and `TestGovernorAndStatusAgree` holds them
  together.

## [0.4.0] — 2026-09-19

`aoa` becomes a backend that front doors (task boards, bots, orchestrators, CI) drive through a stable JSON
contract ([ADR 015](docs/design/adr/015-aoa-is-a-backend.md)).

### Added

- **Write verbs a front door can drive.** `aoa goal`, `amend`, `approve` and `reject` take `--json` and
  print exactly one line of JSON — the Goal or ticket id, the `seq` of the event written, and whether the
  call was a duplicate — in shapes defined in `pkg/api/contract.go` and versioned by a `schema` field.
  Before, a caller had to scrape prose to learn which Goal it had just created.
- **Goals record where they came from.** `aoa goal --source S --ref R --by B` stores the entry point, an
  origin reference (a URL or `linear:ENG-123`) and who asked on the Goal; `aoa serve` fills them from the
  issue URL and the commenter's login. `approve`/`reject` take `--by` and `--reason`.
- **Retrying a decision is safe.** Approving an approved ticket, or rejecting a rejected one, succeeds
  with `already_decided` and appends nothing; contradicting a decision is still an error.
- `aoa goal --key K` passes an idempotency key: submitting it again returns the Goal it already names.
- **`aoa status --json`: one snapshot a program can read.** It prints one line of JSON (`StatusView` in
  `pkg/api/contract.go`) with every goal, where it came from, its tasks, tokens, cost and merged commits,
  and an `outcome` of `queued`, `running`, `awaiting_approval`, `merged` or `failed`. The text `status`
  is now rendered from the same projection, so the two cannot disagree. A golden-file test pins the text
  output unchanged. Per-goal cost is priced by model, like the run total.
- **The Event Log as a resumable stream: `aoa events --json --since N --follow`.** A program driving
  `aoa` can now consume the log without parsing human text. `--json` prints each event's Event Log line
  byte for byte — copied, not re-encoded, so an envelope field a newer `aoa` adds survives an older
  binary. `--since N` prints every event with a seq greater than `N`; resume with the last seq you
  received and you get exactly the events appended since. It refuses an explicit `--count`, which would
  silently drop some. `--type` filters the output, not the cursor. `--follow` then keeps printing events
  as they are appended, checking every `--poll` (default 500ms), until interrupted. Underneath,
  `ledger.ReadFrom(offset)` returns only complete lines and takes no lock, so a reader never sees a
  writer's half-written line and never holds a writer up.
- **`aoa cancel`: withdraw a Goal so none of its work lands.** When the issue behind a Goal is closed,
  a front door runs `aoa cancel [--by B] [--reason R] [--json] <goal-id>`, which appends a new
  `GoalCancelled` event. The Scheduler then creates no task for the Goal, dispatches nothing more for it,
  and fails every task of it not in flight with `goal cancelled` — parked proposals included, which the
  spend governor would have let merge. An attempt already running finishes and its proposal is failed;
  the merge queue re-reads the log immediately before each merge, so only a cancel landing while a merge
  is already executing is too late. `aoa status` reports the Goal as `cancelled`. Cancelling twice
  succeeds with `already_cancelled` and appends nothing; cancelling an unknown or already merged or
  failed Goal is an error. A new invariant, `CancelHonored`, checks that nothing proposed or approved
  after a cancel merges. **A log containing `GoalCancelled` cannot be read by an older `aoa` binary**,
  which stops with `unknown event type "GoalCancelled"`; upgrade every binary that reads a workspace
  before cancelling anything in it. The TLA+ model in `docs/design/formal/` does not cover cancellation.
- **A leaner agent brief, with the recipes as skills.** `CLAUDE.md` is now a pointer and `AGENTS.md` keeps
  only what every session needs — vocabulary, the golden rules, the repo map, conventions. The per-job
  detail moved into project skills that cost nothing until they fire: `change-architecture`,
  `add-agent-backend`, `add-event-or-metric` and `publish-docs-site`. Always-loaded context went from 183
  lines to 84.
- **A one-line installer** (`scripts/install.sh`): detects OS and architecture, verifies the release
  checksum before unpacking, and installs to `~/.local/bin`. `go install` remains the path on Windows.
- **`aoa quickstart`** — scaffold a workspace, submit a goal and run it in one command, offline on the
  mock backend. It is a wrapper over the four real commands, each printed as it runs, so what you have
  just watched is a script you can retype.
- **`aoa doctor`** — check that a workspace can actually run before a run proves it can't: git present,
  `aoa.toml` parses, `repo` is a git repository, the configured backend (and every fallback) is usable
  on this machine, each Gate command's binary resolves, docker is present when `sandbox = "docker"`,
  and the Event Log replays. Every failure prints the one action that fixes it. Exits non-zero, so CI
  can gate on it.
- **`aoa completion bash|zsh|fish`** — static completion scripts, no CLI framework. A test scans the
  dispatch switch in `main()` and fails if a subcommand is added without being completed.

- **Four more harnesses, and a door for the rest.** `codex`, `cursor` and `gemini` join `claudecode` and
  `grok` as built-in backends, and `[backends.<name>] type = "cli"` drives any coding-agent CLI with no
  Go code ([ADR 014](docs/design/adr/014-cli-backends-as-data.md), [docs/harnesses/](docs/harnesses/README.md)).
  DeepSeek needs no backend at all — it is an OpenAI-compatible endpoint, which already worked.
  A CLI backend is now a table row rather than a file: `claudecode.go` and `grok.go` were line-for-line
  copies, and three more would have been three more copies.
- **A skill for driving `aoa` from an agent harness** (`.claude/skills/delegating-work-to-aoa/SKILL.md`), pointed at from
  `AGENTS.md`. `aoa` is a CLI, so any harness that can run commands can already drive it — what was
  missing was the contract for *when* to reach for it and what to report back. One file; Claude Code
  loads it automatically, Codex and Cursor read it via `AGENTS.md`. No MCP server.
- **A documentation site** at [bharadwaj6.github.io/ageOfAgents](https://bharadwaj6.github.io/ageOfAgents/),
  built from `docs/` with MkDocs Material and published on every push to `main`. CI builds it with
  `--strict`, so a broken cross-reference fails the build rather than rotting quietly.
- `aoa` warns at startup when `max_tokens_per_goal`/`max_usd_per_goal` are set on a backend that reports
  no token usage. The governors were silently inert on such backends.

### Changed

- **Duplicate keyed submits are no longer appended.** A Goal whose idempotency key is already on the log
  used to be appended anyway and collapsed on replay. A board poller re-submits every open issue each
  cycle — at a 30-second poll, 2,880 identical events per issue per day. The key is now checked under
  the ledger lock and a duplicate writes nothing, so concurrent submitters of one key, in separate
  processes too, agree on one Goal. Replay still dedupes keys, for logs written before this.
- **The design docs stop citing raw LLM transcripts as research.** `docs/research/` holds five unedited
  chat outputs from the exploratory phase; the design docs were citing them as evidence — one called a
  Gemini chat window "an independent critique [that] validated these decisions". All 16 such citations
  are gone, replaced by the paper where one exists or dropped where none does.
- **Numbers now match their sources.** The MAST category split was quoted from a transcript and
  disagreed with the paper (44.2/32.3/23.5 → the paper's 41.8/36.9/21.3). A "+15.6% success" figure and
  a "~80% coordination overhead" figure had no source and are gone. SWE-bench "70–78% vs 17–19%" could
  not be sourced and is now a qualitative statement with a link. MAST is an arXiv preprint, not NeurIPS.
- **The research corpus is deleted, not archived.** `docs/research/` (five raw LLM transcripts, 2,488
  lines) and `docs/history/` (origin prompt, Gas Town snapshot) are gone from the repo and the docs
  site. They recorded how the design was arrived at, but they are not evidence, and keeping them behind
  a disclaimer still made a reader work out which pages were load-bearing. Recoverable from git —
  `git show 30fcc28 -- docs/research/` and `git show cac011b -- docs/history/`. The curated bibliography
  survives as `docs/design/reading-list.md`.
- **`docs/design/roadmap.md`: 332 lines → 59.** It was an agent resume-anchor — ~50 checkboxes, ~51
  PR/issue numbers, Track A–D / Phase E–F, and "a fresh agent should start here" — published as
  documentation. It is now a roadmap: what is settled, the one open question that matters, what is
  deferred and what would reopen it.
- **The README is rewritten around what a prompt cannot do.** 325 lines to 185. The old lede — "runs
  your build and tests and merges only if they pass" — described something you get by typing "run the
  tests first" into any harness, and buried the actual problem: several agents at once, nobody watching,
  and `main` still green. It now leads on that, and answers the obvious objection head-on in a section
  that concedes the case where a prompt is the right tool. Config, commands, concepts, layout and
  roadmap moved to the docs site, which is where detail belongs now that it exists.
- **One Scheduler per workspace, enforced.** ADR 003 allows exactly one Scheduler, but only the docs
  said so: two `aoa run`s on one workspace — overlapping cron ticks, a timer and a manual run, `aoa serve`
  and a timer — raced each other over the worktrees and the Merge Queue. `aoa run` now holds an OS lock
  on `.aoa/scheduler.lock` while it reconciles, and a second run exits `75` (`EX_TEMPFAIL`) without
  touching anything, so a front door can tell "busy" from "failed". No goal is stranded: a submitter
  appends before it tries the lock, and a run to settled checks the log again after letting go and
  reconciles whatever arrived. `--interval` takes the lock per pass and skips a busy one. Wrapping
  `aoa run` in `flock` is no longer needed; a GitHub Actions `concurrency:` group still is, since
  separate runners share no disk. The OS drops the lock when its holder exits, so none can go stale.

### Fixed

- **A stopped Docker daemon is no longer recorded as a failing Gate.** Docker 29 exits `1`, not `125`,
  when its daemon is unreachable, so with `sandbox = "docker"` every proposal was rejected as though its
  tests had failed, and retries were spent on code that was never tested. The Gate now asks the daemon
  first (`docker version`) and reports an unreachable one as infrastructure. `make check` now passes on a
  machine that has the docker CLI but a stopped daemon.
- **A new Goal id never collides with an existing one.** Ids are 32 random bits; on the rare collision
  the second Goal was silently dropped on replay. A colliding id is now regenerated.
- **The Event Log is safe to append from several processes.** `aoa goal`, `approve`, `reject` and
  `amend` run during a live `aoa run` or `aoa serve` each numbered events from their own stale view of
  the log, so two processes could write the same sequence number — breaking the gapless 1..N invariant
  replay checks. And every `Open`, even a reader's (`aoa status`, `aoa events`), repaired a torn last
  line by truncating it, which could cut off a line another process was mid-way through writing. `Open`
  and every append now hold an exclusive lock on a sidecar file, `.aoa/events.jsonl.lock` (flock on
  Unix, `LockFileEx` on Windows), and an append first catches up on whatever other writers added. Reads
  take no lock. Local filesystems only: flock is unreliable on NFS and some container bind mounts.
- **Design docs that contradicted the code.** ADR 004 named `claudecode.go`, deleted by ADR 014, and
  called two backends "the implementations". ADR 012 said observability was "post-hoc, not live" while
  `--otel-live` shipped. ADR 006 credited idempotency keys to ADR 001 instead of ADR 010. ADR 002 listed
  disjoint-file batching as future work after it shipped. `metrics.md` claimed a <30s recovery target
  against a 2m `stall_timeout` default, and both `metrics.md` and `comparison.md` claimed "1 dependency"
  against 11 direct requires. `architecture.md` described dispatch as a synchronous wave (superseded by
  ADR 013), listed a CLI missing `doctor`/`quickstart`/`completion`/`version`, and pointed at the
  deprecated `aoa feed`.
- **`cross_repo.md` now says it is unimplemented.** Nothing on the page did, so its illustrative
  `[workspace]` config read as real schema.
- **`docs/cli.md`** — a command reference existed nowhere. The README's table was the closest thing and
  it was wrong: it omitted `quickstart`, `doctor` and `completion` entirely, missed several flags, and
  claimed "every subcommand takes `--path`" when `bench`, `eval`, `version` and `completion` reject it.
  The new page is written from the flagsets in `cmd/aoa`, not from the old table.
- Stale `internal/agent` descriptions in `AGENTS.md` and `docs/design/architecture.md`: they still named
  `claudecode.go` and `grok.go`, which ADR 014 collapsed into preset rows in `cli.go`, and none of them
  mentioned codex, cursor or gemini.
- `docs/index.md` pointed at the README for the honest evaluation story, which the README no longer
  carries; it now points at `design/live_eval.md`, where that story is more complete anyway.
- **`max_passes` was an accidental wall-clock timeout.** A reconcile pass spent purely *waiting* on an
  in-flight worker consumed the pass budget, so the defaults (1000 passes x 100ms `poll_interval`)
  capped a run at roughly 100 seconds of agent time. Every real backend exceeds that: a live `codex`
  run took 183s and died with "orchestrator exceeded 1000 passes" while holding a perfectly good
  proposal, which merged on a second `aoa run`. Waiting no longer counts as a pass; the bound still
  stops a run that keeps emitting events without converging.
- `aoa help` documented neither `init --adopt`/`--force`, `status --interval`, `eval --price`/`--json`,
  nor `serve --secret` — the last of which `docs/scheduling.md` says you must always set or anyone who
  can reach the port can queue work.

### Security

- **`aoa serve` only takes work from trusted commenters.** It now ignores `@aoa` comments from anyone
  whose GitHub `author_association` is outside `--allow` (default `OWNER`, `MEMBER`, `COLLABORATOR`),
  answering `200 ignored` and logging who was turned away. Previously any commenter could queue agent
  work: `--secret` proves a delivery came from GitHub, not who wrote the comment, so on a public
  repository anyone could make the host run an agent.

## [0.3.0] — 2026-08-24

### Changed

- **Dispatch is a worker pool, not a wave** ([ADR 013](docs/design/adr/013-worker-pool-not-dispatch-wave.md)).
  `ReconcileOnce` used to launch up to `concurrency` workers, block on `wg.Wait()`, and only then drain
  the merge queue. Three consequences, all gone:
  - `concurrency` was a **batch size**, not a steady-state pool — a worker that finished early left its
    slot idle until every sibling finished.
  - **The slowest agent in a batch blocked every merge in it**, bounded only by `agent_timeout` (30m).
    A proposal ready in one minute could wait half an hour for the queue to look at it.
  - The Stall Detector could never observe a running worker, because it ran after the barrier.

  Dispatch is now asynchronous across reconcile passes; `Run` tops the pool up each pass, drains the merge
  queue every pass, and joins its workers before returning on every path including errors. **The merge
  queue is unchanged and still the single serialized writer to `main` — ADR 002 is untouched.**

  Pinned by a test asserting a fast ticket merges while a slow sibling is still running: it passes in
  0.26s, and hangs into its 30s guard when the barrier is restored.

### Added

- `poll_interval` (default `100ms`) — how long `aoa run` waits between passes while workers are busy.

### Fixed

- Two races the change exposed and the existing suites caught immediately: `Run` reporting a stall while a
  worker was still starting, and the same ticket being dispatched twice because the log did not yet show
  it claimed. Both came from `Ticket.ActiveWorkers` lagging a launched goroutine; dispatch is now
  reconciled against the goroutines actually running, taking the larger of the two counts so a worker
  orphaned by an earlier crash still counts.
- Dependencies: OpenTelemetry family to 1.45.0, `actions/setup-go` to v7.

## [0.2.0] — 2026-08-24

The release where the claims and the code were made to agree.

`v0.1.0` shipped roughly fifteen features in a single day and claimed a SWE-bench result it could not
support. This release retracts that claim, fixes the defects that a real run exposed, and makes the
repository usable by someone who has never seen it. **No new features.**

### Verified

- **The loop closes end to end on a real repository.** Two runs on 2026-08-23 with the `grok` backend
  against a real Go repo: one merged a correct change on the first attempt (105s); one merged on the
  second attempt with the full `go build && go vet && go test ./...` suite as the Gate (344s, 606,669
  tokens). `main` green after both; the full suite passed post-merge; re-running a settled workspace does
  no work and exits `0`. **Two tasks are not a solve-rate** — this is evidence the loop closes, and no
  more than that.

### Removed

- **The "50% pass@1 on a verified 20-instance SWE-bench Lite subset" claim.** No such run existed — the
  largest on disk was 11 instances — and every recorded run had the **Gate disabled** (`--inference-mode`
  set the Gate to a no-op), so those numbers measured the backend agent, not the verifier-gated merge
  queue the project is about. The README also contradicted itself about this on the same page.
- **`aoa compact` and `Ledger.Compact`.** Compaction rewrote the log to a single `StateSnapshot` that
  `metrics`, `diagnose` and `otel` all read as **zeros** and the invariant checker read as a violation —
  silently. It is not a fixable bug: a snapshot carries no attempt history, so replay-derived metrics and
  a compacted log are mutually exclusive by construction. The event type remains, so existing logs stay
  readable.
- **`internal/chatops`** — 65 lines of Slack/Teams stubs that only logged, with zero importers.
- **Orphaned gVisor scripts** the README advertised but no code path ever used.

### Fixed

- **`main` could be left mid-merge while the queue reported a clean rejection.** `worktree.Merge` ran
  `git merge --abort` inside an empty `if` that discarded the error, and the merge queue trusted it
  without verifying. The queue now restores the pre-merge HEAD itself and reports a failure to do so as an
  error. This was the one path that could break the invariant the whole product rests on.
- **Nothing in the codebase had a timeout.** A wedged agent CLI hung the run forever, and the Stall
  Detector could not help because it runs after the dispatch wave joins. New `agent_timeout` (default
  30m) bounds every attempt.
- **Cost accounting was fiction, twice.** `parseUsage` looked for a fence that `BuildPrompt` never
  requested, so `grok` and `claudecode` reported **0 tokens** on every real run and the spend governor,
  `--max-cost` and every `$` column were inert. Both now read their CLI's `--output-format json` for true
  counts. Then, once real numbers appeared, `aoa status` reported **289,946 tokens against 606,669 spent**
  — the governor charged failed attempts and the display did not.
- **A sandbox crash was recorded as a verdict against the patch.** Both Gate rejections in the first
  precision sweep were spurious; one patch was byte-identical to one that had already resolved. Docker's
  reserved exit codes now mark `Result.Infra`.
- **`aoa run` exited `0` when every task failed**, making every scheduling recipe unalertable.
- **Dispatch discarded its own failures** — including a completed diff thrown away over a bookkeeping
  append, and `decompose` leaving a ticket claimed-and-running forever after a state-load error.
- **An abandoned attempt recorded no reason**, so retries re-ran an identical prompt and crash-loop
  detection could never fire on anything but a Gate rejection.
- **`aoa eval` had no in-run spend ceiling** and silently ignored the configured backend, evaluating
  `mock` while reporting a clean run.
- **`aoa init` inherited the user's global git hooks**, so a failing `pre-commit` hook would reject every
  commit `aoa` makes, surfacing only as "agent produced no changes".
- **The Docker sandbox defaulted to `golang:1.22`** against a `go 1.26.4` module.
- CLI traps: `aoa events tail --count N` ignored `--count`; `aoa goal "text" --path X` silently submitted
  the flag as part of the goal; a mistyped `--path` created the directory; a missing backend CLI was
  discovered only after the retry budget was spent; four `config.Load` errors were discarded.

### Added

- **`aoa version`**, stamped at release time — published binaries could not previously identify themselves.
- **MIT `LICENSE`**, `CONTRIBUTING.md`, `SECURITY.md`, issue and PR templates, `.editorconfig`,
  Dependabot — none of which existed.
- **`make install`**, and per-subcommand `--help` that describes the command with an example instead of
  dumping bare flag names.
- **CI**: race-detector job and macOS/Windows builds (GoReleaser ships both; nothing compiled them).
- `agent_timeout` and `sandbox_image` config fields; `--gate=none|f2p|repo` in the SWE-bench adapter, so
  the merge Gate can be varied independently of the oracle.

### Changed

- **README restructured** so the first runnable command is line 35 rather than line 141, with
  prerequisites, a diagram, and the thesis moved below the practical content.
- Raw LLM research transcripts (172 KB) moved to `docs/research/` behind a disclaimer. `docs/claude.md`
  was renamed — on a case-insensitive filesystem it shadowed `CLAUDE.md`, so Claude Code silently loaded
  it as project instructions.
- Commits written by agents now have readable subjects; previously the first line was the entire goal
  text plus a ticket id.

### Known limitations

- The **agent is not sandboxed**. `sandbox = "docker"` isolates the Gate, not the agent. See
  [`SECURITY.md`](SECURITY.md) and [#101](https://github.com/bharadwaj6/ageOfAgents/issues/101).
- **Gate precision is unmeasured** — [#103](https://github.com/bharadwaj6/ageOfAgents/issues/103).
- The `openai` and `anthropic` backends have **never been run against the live APIs**.

## [0.1.0] — 2026-06-16

First tagged release: event-sourced ledger, verifier-gated merge queue, deterministic scheduler, git
worktree isolation, `mock`/`claudecode`/`grok`/`openai`/`anthropic` backends, OpenTelemetry export,
Docker sandboxing for the Gate, GitHub Actions integration, and a TLA+ model of the merge invariants.

**Its release notes claim a SWE-bench result that this project cannot support.** See the 0.2.0 entry.

[0.6.2]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/bharadwaj6/ageOfAgents/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/bharadwaj6/ageOfAgents/releases/tag/v0.1.0
