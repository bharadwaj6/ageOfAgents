# Roadmap

What is settled, what is still open, and what would change our minds. For what has shipped, read the
[changelog](https://github.com/bharadwaj6/ageOfAgents/blob/main/CHANGELOG.md). For the reasons behind each choice, read the
[decision records](adr/README.md).

## Next

- **Find out when `aoa` does better than one Claude Code session that runs its own subagents.** On small related tasks
  [it was a draw](live_eval.md#against-claude-code-with-its-own-subagents), and also when everything was killed on the way.
  Failures with nobody there to say "carry on", harder tasks and larger models are not tested.

## Settled

Changing one of these needs a new decision record:

- The Event Log is the only source of truth, and all state is a replay of it ([ADR 001](adr/001-event-sourced-truth.md)).
- Nothing lands that has not passed your tests on the combined result ([ADR 002](adr/002-verifier-gated-merge-queue.md)).
- One Scheduler, a program and not a model, coordinates the work ([ADR 003](adr/003-flat-orchestrator-worker.md)).
- No voting, debate or markets between agents ([ADR 005](adr/005-no-markets-no-consensus.md),
  [ADR 011](adr/011-debate-markets-as-offline-tools.md)).
- Agents coordinate through the shared log, not messages ([ADR 006](adr/006-emergent-task-graph-blackboard.md)).
- Metrics and traces are read from the log, never collected in the control loop
  ([ADR 012](adr/012-observability-as-replay-projection.md)).
- `aoa` does the work it is given. Choosing the work belongs to whoever calls it ([ADR 015](adr/015-aoa-is-a-backend.md)).

## Open question

**How much does running your tests before each merge improve results at scale?** It is not known. In a pilot on 10
SWE-bench problems with two agents, the tests rejected none of 20 proposed changes, which is too few to measure, so we
stopped there ([#103](https://github.com/bharadwaj6/ageOfAgents/issues/103)). It is worth another try with work in which
the tests reject more.

## Not scheduled

Directions, not commitments:

- **A server for teams**, with sign-in and several users ([#76](https://github.com/bharadwaj6/ageOfAgents/issues/76)).
  `aoa ui` covers one person on one machine.
- **Stronger isolation for agents**, such as Firecracker ([#71](https://github.com/bharadwaj6/ageOfAgents/issues/71)).
- **One change across several repositories**, designed in [cross-repo](cross_repo.md) and not built.

## Set aside, and what would reopen it

| Set aside | Reopen when |
|---|---|
| Landing a session you ran yourself through the Merge Queue | People use `aoa sessions` regularly and name this as their next problem |
| Speculative or batched merges with an adaptive window | `merge_queue_wait_mean` climbs while the queue stays deep, so merging one at a time is the bottleneck |
| Several attempts at one task, with the tests choosing the best | Cost data shows that the extra attempts are cheaper than the retries they replace |
| Stopping an evaluation early with a sequential test (SPRT) | Evaluations get large enough that a fixed number of runs is the main cost |
| Notifications sent by `aoa` itself | The team server exists. Until then the caller reports back, from `events --json --since` and `status --json` ([ADR 019](adr/019-reporting-back-belongs-to-the-front-door.md)) |
| Running each attempt inside an agent runtime such as [AX](https://github.com/google/ax) | Someone runs `aoa` on goals whose text they do not control ([ADR 018](adr/018-the-agent-is-not-confined.md)) |
| Speaking [A2A](https://a2a-protocol.org) | The team server exists. A Goal already reports its state in a compatible shape ([ADR 020](adr/020-task-lifecycle-is-a-projection.md)) |

## Not coming back

**Log compaction.** It replaced the log with one snapshot, which holds no history of attempts, so every metric read from it
was zero. It was removed.
