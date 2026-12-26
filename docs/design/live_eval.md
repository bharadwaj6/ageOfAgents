# Results with real agents

Before v0.6.0 was released, `aoa do` was tested with Claude Code and Codex on real issues, and on what happens when
something breaks in the middle of a run.

## Real issues

Each agent got six open issues from four open-source projects. Both fixed all six on the first attempt, and the combined
result passed each project's own tests.

| Project | Issues | Claude Code | Codex |
|---|---|---|---|
| go-humanize | #196 | 37 s, $0.55 | 57 s |
| boltons | #832, #904 | 57 s, $0.62 | 133 s |
| python-tabulate | #434, #534 | 56 s, $0.62 | 128 s |
| cookie | #295 | 148 s, $0.62 | 109 s |

Codex does not report what a run costs.

Tests only catch what they cover. Codex's go-humanize fix passed every test, but it would have broken the plurals of other
words, such as "epoch". Read the branch before you merge it.

## When something breaks

Each run had two tasks, and one thing went wrong during the second. A run passed if both tasks landed and no finished work
was lost or repeated.

| What went wrong | Claude Code | Codex |
|---|---|---|
| `aoa` was killed, then resumed | 2 of 2 | 1 of 1 |
| The agent was killed | 2 of 2 | 0 of 1 |
| The agent reached its usage limit (simulated) | 1 of 1 | 1 of 1 |
| The agent left a failing test behind | 2 of 2 | 0 of 1 |
| No network for 30 seconds | 2 of 2 | 1 of 1 |

At the usage limit, the other agent took over and finished the work.

Both failures were bugs in `aoa`. They are fixed in v0.6.0, but the fixes have not been tested with Codex yet. Even in
those two runs, no finished work was lost. Another six runs did not go as planned, for reasons unrelated to `aoa`, and are
not counted.

## Against Claude Code with its own subagents

Claude Code can also share work out by itself. We gave the same four sets of three related tasks to `aoa` and to one
Claude Code session that was told to use a subagent for each task. The tasks of a set touch the same code, so the work had
to be brought together. Each set was done twice in each way, with Claude Haiku 5.5 at low effort.

| | `aoa` | One Claude Code session |
|---|---|---|
| Tasks done | 24 of 24 | 22 of 24 |
| Combined result passes the project's tests | 8 of 8 | 8 of 8 |
| Average cost of a set | $0.08 | $0.06 |
| Average time for a set | 98 s | 104 s |

**This is a draw.** The two tasks counted as not done are the same one, done twice. Our test expected something that the
task did not say, and without that both pass. `aoa` cost a third more, mostly because it gives a task to an agent again when
its changes conflict with another's.

So for a few small, related tasks with nothing going wrong, `aoa` does not do better work than Claude Code alone. These
runs say nothing about longer lists, harder tasks, larger models or interruptions. One more run of the single session is
not counted: our setup had refused the commands it needed.

## Not tested yet

- Codex recovering from these problems with v0.6.0 itself.
- The comparison with Claude Code's own subagents on larger models and harder tasks.

## Try it yourself

With Go installed and Claude Code signed in, this fixes a small failing test from start to finish. It uses your normal
Claude Code allowance:

```bash
git clone https://github.com/bharadwaj6/ageOfAgents && cd ageOfAgents
make smoke
```

To measure an agent on your own list of tasks, use [`aoa eval`](../cli.md#aoa-eval). The tasks, the tests that judged them
and the raw results are in [`scripts/live`](https://github.com/bharadwaj6/ageOfAgents/tree/main/scripts/live). The
first two groups of runs were made on 24 December 2026 with Claude Code 2.1.355 (`claude-sonnet-5-6`, and `claude-opus-5-6`
for go-humanize) and Codex 0.179.0 (its default model). The comparison was made on 26 December 2026 with `aoa` 0.6.2 and
Claude Code 2.1.358 (`claude-haiku-5-5`).
