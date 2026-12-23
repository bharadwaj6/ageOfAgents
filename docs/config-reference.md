# Configuration reference — `aoa.toml`

One TOML file per workspace (next to the `.aoa/` Event Log). `aoa init` writes a sensible default; every
field below is optional and falls back to the default shown. Unset governors are **off**, so a fresh
config behaves exactly like the hermetic suite until you opt in.

## Core

| Field | Type | Default | What it does |
|-------|------|---------|--------------|
| `repo` | string | `./repo` | Path to the integration git repo (relative to the workspace root, or absolute). `aoa init --adopt` sets this to your existing repo. |
| `backend` | string | `"mock"` | Which coding agent to drive: `mock` (offline fixture) · `claudecode` · `codex` · `cursor` · `gemini` · `grok` (CLI harnesses) · `openai` · `anthropic` (direct APIs) · a plugin named in `[backends]`. See [harnesses](harnesses/README.md). |
| `concurrency` | int | `4` | Max Workers in flight (the Concurrency Limit). |
| `max_attempts` | int | `2` | How many times a Task is retried before it fails. |
| `best_of_n` | int | `1` | Concurrent attempts dispatched per Task (parallel generation). Each attempt consumes a concurrency slot, and the Gate — never a vote — picks the winner (ADR 002). |
| `conventions_file` | string | — | A file whose contents are injected into every agent prompt as shared coding rules. When set, must be readable; a missing file fails doctor and run. |
| `sandbox` | string | `""` (host) | How the Gate's commands are isolated. `"docker"` runs each verify command in a container; `""` runs them on the host. |
| `sandbox_image` | string | `"golang:1.26"` | Container image used when `sandbox = "docker"`. The default carries only a Go toolchain — set a prepared image when the Gate needs another language's dependencies. |

## Backends

| Field | Type | Default | What it does |
|-------|------|---------|--------------|
| `fallback_backends` | list of string | `[]` | Who takes a Task over from `backend`, in order: when it cannot be used (usage limit, outage, signed out), when it breaks down, and when the Gate has rejected its work twice. An agent that cannot be used costs the Task no attempt, and the next one carries on in the same worktree. With none left, `aoa` waits up to six hours for the first to come back ([ADR 024](design/adr/024-an-interruption-is-not-a-failure.md)). To reach a fallback after two rejections, `max_attempts` must be at least 3. |
| `[backends.<name>]` | table | — | Defines a backend plugin usable as `backend = "<name>"`. A block here **shadows a built-in of the same name**, which is how a preset's flags get corrected without waiting for a release. |
| `[backends.<name>].type` | string | — | `"openai_compatible"` for an OpenAI-shaped HTTP endpoint, or `"cli"` to drive any coding-agent CLI ([BYOHarness](harnesses/byo-cli.md)). |
| `[backends.<name>].base_url` · `.model` · `.api_key_env` | string | — | For `type = "openai_compatible"`. |
| `[backends.<name>].bin` | string | — | For `type = "cli"`: the binary to invoke. Required. |
| `[backends.<name>].args` | list of string | `[]` | For `type = "cli"`: passed verbatim, then the prompt is appended as the final argument, as a single argv element (no shell). |

Drive a CLI aoa has no preset for:

```toml
backend = "mycoder"

[backends.mycoder]
type = "cli"
bin  = "mycoder"
args = ["run", "--yes"]     # -> mycoder run --yes "<prompt>"
```

```toml
backend           = "openrouter"
fallback_backends = ["anthropic"]

[backends.openrouter]
type        = "openai_compatible"
base_url    = "https://openrouter.ai/api/v1"
model       = "anthropic/claude-opus-4.1"
api_key_env = "OPENROUTER_API_KEY"
```

Because `base_url` is per-backend, pointing `aoa` at an LLM proxy or gateway needs no code — set it to the
gateway's endpoint and the gateway's own budgets stack on top of the in-process governors below.

## The Gate

| Field | Type | Default | What it does |
|-------|------|---------|--------------|
| `verify` | list of argv | `go build` + `go test` | **The Gate.** Ordered commands every proposal must pass before it can merge. Nothing merges unless this is green (ADR 002). |
| `regression_verify` | list of argv | `[]` (off) | A broader test set run against post-merge `main` after a proposal passes the Gate. **Never blocks a merge** — it measures the regression-escape rate (the Gate's blind spot; see [metrics](design/metrics.md)). |
| `require_approval` | bool | `false` | Park every Gate-verified proposal for a human decision (`aoa approve` / `aoa reject`) before it merges (ADR 008). |

## Delivery

Where a verified change goes, set in a `[delivery]` table. The default, `mode = "local"`, merges onto
whatever branch the adopted repository has checked out and pushes nothing.

With `mode = "branch"`, each Goal's verified tasks land on a local branch of their own, `aoa/<goal-id>`,
cut from `base`. The checked-out branch is never moved and nothing is fetched or pushed. This is what
[`aoa do`](cli.md#aoa-do) uses.

With `mode = "pr"`, each Goal becomes one pull request
([ADR 016](design/adr/016-deliver-a-goal-as-a-pull-request.md)):

- Before the Goal's first task runs, aoa fetches `<remote>/<base>` and cuts the branch `aoa/<goal-id>` from it.
- Every task of the Goal works from that branch, so a task that depends on another sees its merged work.
- The Gate runs on that branch, and only a pass moves it. Neither the remote base nor the repository's
  checked-out branch is ever written.
- Once every task of the Goal is complete, aoa pushes the branch (never with force) and runs `open_pr`.
- A failed or partial Goal is never pushed.

| Field | Type | Default | What it does |
|-------|------|---------|--------------|
| `mode` | string | `"local"` | `"local"`, `"branch"` or `"pr"`. Any other value is an error. |
| `remote` | string | `"origin"` in pr mode | The remote the base is fetched from and Goal branches are pushed to. `aoa run` checks it exists before starting. |
| `base` | string | `"main"` in branch and pr mode | The branch each Goal branch is cut from and, in pr mode, its pull request targets. In branch mode any local branch or commit. |
| `open_pr` | list of string | the `gh` opener below, in pr mode | The command that opens the pull request, run in the repository without a shell. `{branch}`, `{base}`, `{title}` and `{body}` are replaced inside each element, so each stays one argument. The last line it prints that starts with `http` is recorded as the pull request's URL. `open_pr = []` means push only. |

The default opener shows an existing pull request for the branch, or creates one, so re-running after a
crash still yields exactly one:

```toml
[delivery]
mode    = "pr"
remote  = "origin"
base    = "main"
open_pr = ["sh", "-c", "gh pr view \"$1\" --json url --jq .url 2>/dev/null || gh pr create --head \"$1\" --base \"$2\" --title \"$3\" --body \"$4\"", "aoa-open-pr", "{branch}", "{base}", "{title}", "{body}"]
```

The title is the first line of the Goal's text. The body is the whole text, then `Closes <ref>` when the
Goal's `--ref` is a URL. Another forge only needs a different `open_pr` (`glab mr create …`, `tea pr create
…`). A push or opener failure is recorded as `DeliveryFailed` and retried by the next `aoa run`, at most
once per run. A remote branch holding a commit aoa did not make is refused, never overwritten. Disjoint-file
batching in the merge queue is off in pr mode.

## Cost & safety governors

The spending limits are always on ([ADR 025](design/adr/025-safe-without-being-told.md)). The other two are off, or
without effect, until set.

| Field | Type | Default | What it does | Set it when |
|-------|------|---------|--------------|-------------|
| `max_tokens_per_goal` | int | `50000000` | Per-Goal token budget; the spend governor stops dispatching a Goal's remaining work once it's crossed (circuit breaker). Tokens read from a cache count. `0` means the default, a negative number no limit. | Pointing a real backend at an open-ended Goal and you want a hard ceiling. |
| `max_usd_per_goal` | float | `25.0` | As above, `0` for the default and negative for none. Per-Goal **dollar** budget, counted from the cost the harness reports (claude's `total_cost_usd`), else from `[pricing]` — on a backend that reports no cost and no price for its models the spend is `$0` and this never trips. | You'd rather reason in money than tokens. |
| `retry_backoff` | duration string | `"0s"` (instant) | Base wait before re-dispatching a failed Task; grows exponentially per attempt. | A flaky Gate/agent is hammering retries. |
| `crash_loop_threshold` | int | `3` | Give up on a Task after N **identical-reason** failures in a row, even under `max_attempts`. Inert while `≤ max_attempts`. | Distinguishing a flaky failure from a fundamentally-stuck one. |

### `[budget]`: the workspace's day, and the run's

Per-Goal budgets bound one Goal. These bound the workspace and the run
([ADR 017](design/adr/017-spend-is-bounded-before-it-happens.md)), which is what an unattended or
front-door-driven workspace needs. Dollars are counted the same way: the cost the harness reports, else
`[pricing]`.

```toml
[budget]
usd_per_day        = 10.0   # 0 = no limit
tokens_per_day     = 0
goals_per_day      = 3      # a Goal counts when its first task is created
require_run_budget = true   # `aoa run` refuses to start without --max-usd or --max-tokens
```

A run's own budget is on the command line: `aoa run --max-usd 3 --max-tokens 0 --max-goals 1`.
`require_run_budget` is satisfied by either a dollar or a token run budget — a backend that reports
tokens but no cost is bounded only by `--max-tokens`. `--max-goals` alone does not count: it limits how
many Goals start, not what they spend.

**When a limit is reached**, the Scheduler starts no new Goal and dispatches no new attempt, and appends
one `BudgetExhausted`. Attempts already running finish, so a window can end over its limit by at most
**one attempt per worker**:

> worst case = limit + `concurrency` × the most one attempt can cost

Keep that bound small by giving the harness its own per-attempt cap — for claude,
`--max-budget-usd` in `[backends.claudecode].args` — and by running `concurrency = 1` when the budget
is tight. A run that stops on its budget exits `0`: unaffordable work is not failed work, and the next
run picks it up. `aoa status` shows the day's spend against its limits.

Both budgets count **every** attempt, including ones that errored, produced no changes, or were rejected
by the Gate, and decompositions that were rejected — the failure spiral is exactly where an unattended run
burns money without shipping anything, so it is what the breaker is there to bound. An attempt that errors
is charged what its harness reported before exiting. Two things cannot be charged: an attempt killed by
`agent_timeout` before its harness printed anything, and one whose process died and was restarted by the
Stall Detector.

## Termination gates

The bounds that stop an unattended run from going forever. Each is already enforced with the default
shown; setting it here only changes the value. Leave them alone unless a real run hits one.

| Field | Type | Default | What it does | Set it when |
|-------|------|---------|--------------|-------------|
| `poll_interval` | duration string | `"100ms"` | How long `aoa run` waits between reconcile passes while workers are still busy. Dispatch is asynchronous (ADR 013), so the loop polls; this trades responsiveness against wakeups. Rarely worth changing. | You are running very many short tasks and want tighter merge latency. |
| `agent_timeout` | duration string | `"30m"` | Hard ceiling on a **single agent attempt**. Distinct from `stall_timeout`: a running Worker heartbeats, so that setting bounds *silence* while this bounds *runtime*. It is what stops a wedged agent CLI hanging the run forever, so keep it comfortably above how long a real task takes. | Your tasks are much larger or much smaller than the 30m default. |
| `verify_timeout` | duration string | `"30m"` | How long the Gate may take for one change, all commands together. Past it the change is rejected with that as the reason, so a test that never ends does not hold up everything else. | Your test suite takes longer than 30 minutes. |
| `stall_timeout` | duration string | `"2m"` | How long a Worker may go without progress before the Stall Detector restarts it. Workers emit a `Heartbeat` while running, so this bounds *dead* work, not merely slow work. | Your agent legitimately runs long and a crashed process should still be reaped promptly. |
| `max_passes` | int | `1000` | Hard cap on reconcile passes in one `aoa run`. | A pathological graph is churning and you want it to give up sooner. |
| `max_graph_depth` | int | `5` | How deep emergent decomposition may nest (graph governor, ADR 007). | Agents are over-decomposing instead of writing code. |
| `max_tickets_per_goal` | int | `64` | Total Tasks one Goal may spawn. | Bounding blast radius on a vague Goal. |
| `max_fan_out` | int | `8` | New children a single decomposition may emit. | One agent keeps proposing sprawling task lists. |

## Pricing

```toml
[pricing]            # USD per *million* tokens, keyed by the model id the backend reports
"claude-sonnet-5" = 3.0
"grok-4.6-build"  = 2.0
codex             = 10.0   # codex reports no model id; its tokens land under the backend's name
```

Keys are **model ids**, as the backend reports them (`modelUsage` in claude's envelope, for example) —
not backend names. A backend that reports no model id is keyed by its name (`codex`, a `[backends.<name>]`
plugin). Quote a key that contains a dot.

**The harness's own cost comes first.** Where a harness reports what an attempt cost (claude's
`total_cost_usd`), that is what is charged. `[pricing]` × tokens is only the fallback, for the attempts
of a harness that reports no cost (grok, codex, cursor, gemini, the HTTP backends). Tokens are always
recorded too. On a subscription the dollars are notional, but accurate and comparable across runs.
Absent `[pricing]` and a reported cost ⇒ `$0`. The same figures drive `max_usd_per_goal`, `aoa status`
and the OTel `aoa.cost_usd` metric. `aoa eval` (per-task `$` + `--max-cost`) still prices tokens only,
and `aoa eval --price-file` accepts the same `[pricing]` table as a standalone file.

## Example

A worked config is in [`examples/`](https://github.com/bharadwaj6/ageOfAgents/blob/main/examples/). To regenerate the default, run `aoa init`.
