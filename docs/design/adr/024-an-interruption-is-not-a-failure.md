# ADR 024: An Interruption Is Not a Failure

## Status
Accepted. Extends [ADR 001](001-event-sourced-truth.md) (one new event) and
[ADR 013](013-worker-pool-not-dispatch-wave.md) (who is dispatched is now decided per attempt).
Replaces the `FallbackBackend` wrapper, which had no ADR.

## Context
An attempt can end for two kinds of reason. Either the change is wrong, or something else stopped the work:
the agent reached its usage limit, was signed out or lost its connection, or `aoa` was stopped or killed.
`aoa` treated both the same. Each used up one of the task's attempts and threw the unfinished work away, so
an hour of an agent's work was lost to a limit that would end by itself, and two limits failed the task.

Switching agents was hidden inside a wrapper that tried each backend in turn within one attempt. The Event Log
did not say who did the work. The next task started with the exhausted agent again, and the second agent began
in a directory with the first one's half-finished changes, without being told.

Options for what happens at a limit:

1. **Restart the task with the next agent.** Simple, and pays for the first half twice.
2. **Resume the harness's own session.** Keeps the most context, but only the same harness can do it, which is
   the one that has just run out. Each harness stores and names sessions differently.
3. **Keep the worktree and let any agent carry on in it.** Git already says what was done. It works across
   agents, after a crash, and with a harness `aoa` knows nothing about.

## Decision
**An attempt that ends for a reason outside the task is interrupted, not failed. It is recorded as
`WorkInterrupted`, is not counted, and keeps its worktree. The next attempt, by whichever agent can be used,
carries on there.**

1. **What counts is read from the harness's own error report**, never from an agent's prose. A backend returns
   `agent.Unavailable` with a kind (`limit`, `signed_out`, `outage`) and the time the limit ends, when it says.
   The wording was captured from the real CLIs. Anything not recognised is a failure, as before. What an agent
   logs about the user's MCP servers is left out: they have sign-ins and connections of their own.
2. **The interruption puts a hold on the agent, for every task.** A limit lasts until the time given, or ten
   minutes doubling to an hour. An outage lasts 15 seconds doubling to ten minutes, and after eight in a row it
   counts as a failed attempt. A signed-out agent is not asked again until `aoa` is next started.
3. **The Scheduler picks the agent for each attempt**, from the log alone. The one that has the task keeps it
   until it has failed twice or broken down. Then the next in `fallback_backends` takes over, and after the last
   comes the first again. Held agents are passed over.
4. **When every agent is held, `aoa` waits**, if the first is back within six hours. That is longer than a
   five-hour limit and shorter than a weekly one. Otherwise it stops and says when to run it again.
5. **A new run takes back what a dead one left running.** One Scheduler holds the lock, so an attempt that is
   on the log as running and not in this process has nobody waiting for it. The harness's process ID and start
   time are on its first `Heartbeat`. If that process is still there it is stopped first, so two agents never
   work in one directory. After three deaths in a row the task fails, because it is the likely cause.
   **An agent killed by itself is the smaller case of this.** When its process dies of a signal that `aoa` did
   not send, the attempt is interrupted as `killed`, what the agent had started is stopped, and the same agent
   carries on at once. The third time in a row counts as a failed attempt.
6. **Being stopped judges nothing.** A Gate cut short by a signal rejects no change, and the merge it was
   testing is rolled back even though the run's context is over.

## Consequences
- A limit, an outage or a crash costs a task no attempt, and no work that was on disk.
- `aoa run` can now wait for hours where it used to end with failed tasks. It says so on stderr. A caller that
  wants the old promptness sets its own timeout, and `aoa status --json` lists the agents that are held.
- An agent may continue from another's mistakes. The Gate is what judges the result, as for any change.
- What an attempt spent before it was killed is unknown when the harness had not reported it yet, so it is on
  no log and in no budget.
- With several workers on one task (`best_of_n`) an interrupted attempt starts over: they cannot share a
  directory.
- On Windows a leftover agent cannot be found again, so after a crash the task starts over in a new worktree.
- **Tradeoff.** Recognising a limit depends on wording that vendors change. When it does, that harness goes
  back to the old behaviour, and `TestClassifyKnowsWhatTheHarnessesSay` is where to add the new text.

## Research basis
None. The failure reports were captured from Claude Code 2.1.355 and Codex 0.179.0 against a local server. The
rules on killed agents and on MCP servers came from the first live runs (`scripts/live`, 24 December 2026), where
a killed agent cost an attempt and a warning about an MCP server was taken for a signed-out Codex.
