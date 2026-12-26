# Why aoa, and what has been measured

The README is the first five minutes. This page holds the argument behind `aoa` and the evidence for it,
denominators included. The goal-and-run Scheduler described here is what `aoa do` runs underneath.

## Why it exists

**If you're supervising one agent on one change, you don't need this. Just tell it to run the tests.**
`aoa` is for the other case: several agents at once, or none of them watched. That case needs three
things a prompt can't give you.

| | The problem | What `aoa` does |
|---|---|---|
| 1 | **The agent grades its own homework.** "Only commit if the tests pass" is a *request*. The agent decides whether it ran them, which ones, and what passing meant. | Runs your Gate itself, in its own process, against the tree on disk. What the agent claims isn't an input to the decision. |
| 2 | **Two agents that each pass alone can still break together.** A is green, B is green, A+B is red. Neither could see the other. | Hears the parts together: merges first, runs the Gate on the **merged** state, and reverts if it's red. |
| 3 | **Nobody is watching.** A context window survives no crash, no budget and no retry loop. | State is a replay of an append-only log, so a killed run resumes. It stops before a budget you set, and gives up on a task that fails the same way three times. |

The bet underneath: **verification, not intelligence, is the scaling constraint.** Better models
make better players; the conductor doesn't change.

## How it works

| In the orchestra | In `aoa` | In the code |
|---|---|---|
| The players | Coding agents: Claude Code, Codex, Grok, any CLI | `agent.Backend` |
| Each player's desk | A throwaway git worktree per task | `internal/worktree` |
| The score | The Event Log: append-only JSONL, the only source of truth | `internal/ledger` |
| Adding a part | An agent extends the task graph by returning new tasks, which the Scheduler writes into the log; agents never message each other | `TicketCreated` |
| The conductor | The Scheduler: one deterministic control loop, no LLM | `internal/orchestrator` |
| Hearing the parts together | The Gate: your build and tests, run on the combined result | `internal/verify` |
| The audience | `main` | |

**Where the analogy stops.** A real conductor has taste. This one has none, on purpose: it doesn't judge
the music, it enforces what you wrote down as tests. Correctness comes from your Gate, never from an
agent's opinion, and that includes an agent acting as coordinator.

```mermaid
flowchart LR
    Goal(["Goal"]) --> Log[("Event Log<br/>(append-only JSONL)")]
    Log -.->|replay| Sched{"Scheduler<br/>(deterministic Go)"}
    Sched -->|append| Log
    Sched ==>|dispatch| W[["Worker<br/>(agent in an isolated worktree)"]]
    W -->|candidate diff| Log
    Sched ==>|drive| G[/"Gate<br/>merge → your build + tests → keep or roll back"\]
    G -->|only if green| Main(["main, always green"])
```

A Goal becomes a Task, dispatched to a Worker in its own worktree. The Worker emits a *candidate diff*.
Mechanically, the Gate sits inside a serial merge queue: it merges the diff, runs your build and tests
on the result, and keeps it only if they pass.
Everything is an event and all state is a replay of the log, so crash recovery, audit trails and every
metric come for free.

Each guarantee has a mechanism behind it, and each is checked by the test suite:
[what is guaranteed, and what checks it](design/architecture.md#9-what-is-guaranteed-and-what-checks-it).

Coordination is plain deterministic Go: no LLM in the control plane, no agents messaging each other,
no voting. Those are [deliberate refusals](#what-it-deliberately-does-not-do), each with a decision
record saying why.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="../assets/readme/ui-goal-dark.png" />
    <img src="../assets/readme/ui-goal-light.png" alt="aoa ui goal page: the failed goal's conditions, its task with the go test output that failed the Gate, the worktree kept for a human, and the event timeline" width="100%" />
  </picture>
  <br />
  <sub>The goal that failed. The Gate's own <code>go test</code> output, the worktree kept for you to take over, and the events it was replayed from.</sub>
</p>

## How it compares

`aoa` keeps the load-bearing primitives of agent orchestration (one shared log, isolated players,
Gate-verified merges, idempotency) and removes everything that puts an LLM on the conductor's podium.

| | **aoa** | Gastown | Spec Kit + plan mode | opencode ultraworker |
|---|---|---|---|---|
| LLM-free coordination | ✅ deterministic Scheduler | ❌ Mayor/Witness/Deacon are LLM agents | ✅ single agent | ~ policy varies |
| `main` never red | ✅ Gate on the merged tree | ~ Bors-style Refinery, but failing tests reported merged | ❌ no enforced gate | ~ depends on configured checks |
| Crash recovery by replay | ✅ | ~ ledger, but state also in tmux/process trees | ❌ | ❌ session-scoped |
| Idempotency keys | ✅ | ~ supervision, not keys | ❌ | ❌ |
| Parallel agents | ✅ worktrees + serial merge | ✅ | ❌ | ✅ its core feature |
| Footprint | one binary, JSONL, git | Dolt, tmux, OTel, sidecars | a workflow | part of the opencode app |

This is a **design-level** comparison from each system's documented architecture, not a live
head-to-head benchmark. Those systems change, and so may the cells. The long form, with the reasoning
per system: [Comparison](design/comparison.md).

Two neighbours are **other layers**, not competitors. **Harnesses** such as OpenHands and SWE-agent arm one
agent run and sit *below* `aoa` as an `agent.Backend`. **Front doors** such as firstmate, OpenAI Symphony
and the Copilot coding agent pick the work and sit *above* it, driving the JSON contract.

## Evidence

Claims should come with their denominators. Here is what has been measured, and how large each sample is.

**`aoa do` with real agents, 24 and 26 December 2026.**

| What was tried | Result |
|---|---|
| Six open issues of four projects | Claude Code 6 of 6, Codex 6 of 6, all on the first attempt |
| `aoa` killed, the agent killed, a usage limit, a broken test, no network | Claude Code recovered in 10 of 10 runs, Codex in 8 of 10. Both failures were bugs in `aoa`, fixed in v0.6.0, and passed when repeated |
| Finished work lost or repeated | none |

Six more runs did not go as planned. They are not counted, and were repeated.

**Against one Claude Code session with its own subagents, 26 December 2026: a draw.** On four sets of three small related
tasks, each done twice in each way with Claude Haiku 5.5, the combined result passed the project's tests 8 of 8 times in both,
and `aoa` cost a third more. On a list of six tasks with everything killed twice on the way, both finished 24 of 24 for about
the same money, once someone told them to carry on. What `aoa` adds is that it gets past a usage limit, a lost connection or a
dead agent by itself. A single session has not been tested on those.
[All results](design/live_eval.md).

**Coordination correctness: proven hermetically, on every `make check`.** The invariants I1–I6
are asserted across **40 seeded fault-and-crash histories** (`internal/invariant`,
`internal/orchestrator/chaos_test.go`). The serial merge path is also
[model-checked in TLA+](design/formal/README.md). The controlled
benchmark records **0 coordination LLM sessions** and **100% merge correctness** for every strategy.
The emergent strategy unlocks parallelism that the single-agent and plan-first baselines can't:

| task | strategy | merged | max parallel workers | critical path | coordination LLM calls | merge-correct |
|---|---|---:|---:|---:|---:|---:|
| chat-app | single | 1 | 1 | 1 | 0 | 100% |
| chat-app | planfirst | 2 | 1 | 2 | 0 | 100% |
| chat-app | emergent | 4 | 2 | 3 | 0 | 100% |

**The loop closes on real repositories, with real backends, on real money.**

| Run | Backend | Gate | Result | Attempts | Tokens |
|---|---|---|---|---:|---:|
| Seeded failing test (`scripts/live_smoke.sh`) | `claudecode` | `go build` + `go test` | merged, correct | 1 | — |
| Missing unit test, existing Go repo | `grok` | build + vet + **full suite** | merged, correct | 2 | 606,669 |
| A change to an existing repo, 2026-08-24 | `codex` | the repo's Gate | merged, correct | 2 | 590,623 |
| SWE-bench `astropy-14365`, Gate on | `grok` | the repo's own tests | Gate rejected a regression; retry resolved | 2 | — |

**Whether the Gate improves results at scale is not known.** In a pilot on 10 SWE-bench problems with two
agents, it rejected none of 20 proposals, which is too few to measure how often it is right. The method and
the numbers are in the [SWE-bench notes](https://github.com/bharadwaj6/ageOfAgents/blob/main/docs/notes/swebench.md).

<details>
<summary><b>Reproduce it</b></summary>

```bash
make check            # build + vet + the hermetic suite, invariants included; no API keys
make chaos COUNT=20   # a longer fault-injection soak
make bench            # the coordination benchmark above
make formal           # TLA+ model check (needs java + TLA2TOOLS)
make smoke            # one live run through a real agent (needs an authenticated `claude` CLI)
```

The SWE-bench and Gate-precision harnesses are in [`scripts/`](https://github.com/bharadwaj6/ageOfAgents/blob/main/scripts/README.md).
</details>

## Honest limits

- **The agent is not confined.** It runs as you, with your files, credentials and network. See
  [Security](security.md).
- **The Gate is only as good as your tests.** A weak suite lets a bad change merge green. `aoa` makes
  your checks non-negotiable; it can't make them sufficient. A nondeterministic Gate can pass a patch it
  rejected before. `aoa diagnose` flags that, but only after the fact.
- **The Gate's value at scale is unproven**, as described under [Evidence](#evidence). Treat it as a
  correctness floor, not a quality multiplier.
- **The harness sets the level, not `aoa`.** On the same five SWE-bench instances, ungated, `grok`
  resolved 4 and `claudecode` 3. `aoa` doesn't make a model smarter.
- **Budgets can overshoot by one attempt per worker.** Attempts already running finish. Give the harness
  its own per-attempt cap and keep `concurrency` small when that matters.
- **`aoa` doesn't provision your test environment.** It runs the Gate you configure, where you run it.
- **Several backends are unverified end to end**: `cursor`, `gemini`, and native `openai`/`anthropic`.
- **Disjoint-file merge batching isn't in the TLA+ model.** Only the serial merge path is model-checked.
- **One Scheduler per workspace and repository.** A second `aoa run` exits `75` instead of racing the first.

## What it deliberately does not do

| Refused | Why | Decision |
|---|---|---|
| An LLM coordinator or role hierarchy | Coordination is where multi-agent systems fail; keep it deterministic | [ADR 003](design/adr/003-flat-orchestrator-worker.md) |
| Voting, debate, consensus, markets | Correctness comes from the build and tests, not agent opinion | [ADR 005](design/adr/005-no-markets-no-consensus.md) |
| Agent-to-agent messaging | Agents coordinate through the shared log: the tasks they return become new tasks in it | [ADR 006](design/adr/006-emergent-task-graph-blackboard.md) |
| State outside the Event Log | A side table is a second truth that can disagree with the first | [ADR 001](design/adr/001-event-sourced-truth.md) |
| Triage, discovery and LLM intake | Deciding *what* to work on belongs to the front door | [ADR 015](design/adr/015-aoa-is-a-backend.md) |

All the decisions: [decision records](design/adr/README.md).
