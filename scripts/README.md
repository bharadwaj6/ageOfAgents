# scripts/

Helper scripts for benchmarking and evaluation. **None of these are needed to use `aoa`** — the binary is
self-contained. They exist to measure it.

| Script | What it does | Needs |
|---|---|---|
| `live_smoke.sh` | One real end-to-end run against a real backend — the fastest check that a backend works at all | an authenticated agent CLI |
| `live/run.py` | The live tests of `aoa do` for a release: real issues, faults, and three related tasks against one session with its own subagents. The tasks and their hidden tests are fixed in `live/tasks.toml`; `selftest` checks those without an agent | an authenticated `claude` or `codex`, `uv`, `node` |
| `benchmark_coordination.sh` | Wraps `aoa bench`, the hermetic coordination benchmark | nothing (offline) |
| `benchmark_live.sh` | The same shape against a real backend | an authenticated agent CLI |
| `eval_swebench_docker.sh` | The SWE-bench harness: builds tasks, runs `aoa eval`, scores with the **official** SWE-bench Docker harness | Docker, the SWE-bench images, `uv` |
| `eval_swebench.sh` | Older SWE-bench runner. **Its Gate is the oracle** — the agent iterates against the same tests it is scored on. Kept for comparison; do not cite its numbers | Docker |
| `swebench_to_tasks.py` | Converts SWE-bench instances into `aoa eval` task files. `--gate=none\|f2p\|repo` selects what the merge Gate checks, independently of the oracle | Python 3 |
| `extract_swebench_patches.py` | Pulls the model patch out of a run's Event Log into a predictions file | Python 3 |
| `gate_precision.py` | Turns Gate-rejected proposals into a predictions file, so the oracle can say how many rejections were justified. Filters out sandbox faults | Python 3 |
| `precision_summary.py` | Summarizes Gate precision from results.jsonl with an honest Wilson score interval and exclusion accounting | Python 3 |
| `otel_smoke.sh` | Sends a run's replay to an OTLP endpoint end to end | an OTLP collector, `.env` |

## The distinction that matters

**Gate ≠ oracle.** The Gate is `aoa`'s merge criterion — what a proposal must pass to land. The oracle is
SWE-bench's held-out `FAIL_TO_PASS`/`PASS_TO_PASS`, scored afterwards by the official harness. Letting the
Gate see the oracle inflates results and measures nothing; `eval_swebench.sh` does exactly that, which is
why its numbers are not quoted anywhere.

In `live/results-2026-12-24.jsonl`, the Codex `tests` run says `"passed": true` although only one of its two tasks
landed. It counts as failed; `run.py` now checks for that.

About `live/results-2026-12-26.jsonl`, the comparison with one session of Claude Code:

- **The two tasks not accepted are a gap in the test.** `usage_2_test.go` gives a flag an empty default that is not among
  its allowed values, and the task does not say what happens then. Both times the session made that an error. With a default
  from the list, both pass. The test is left as it was.
- **The single session runs in Claude Code's `auto` permission mode**, and `aoa` starts its agents the way it always does.
  A first run of the session with `acceptEdits` is left out: its subagents were refused the commands to test their work.
- **Both ways ran without `CLAUDE_CODE_SUBAGENT_MODEL`.** `aoa` passes on what is under `env` in your own Claude Code
  settings and the single session does not get it, so take that variable out before you compare them.

**Six tasks, with everything killed twice on the way** (`run.py interrupted`). Fixed on 26 December 2026, before the first
run: Claude Haiku 5.5 at low effort, four runs with `aoa` and four with one session of Claude Code and its subagents.
Everything is killed 45 seconds after the start, and again 45 seconds after it was told to carry on. Each time, one command
has it carry on: `aoa do --resume`, or `claude --resume` with a sentence that says what happened. We count the tasks whose
hidden test passes, whether the project's own tests pass on the result, the cost and the time. The cost comes from Claude
Code's transcripts for both, as whatever is killed reports none. A run is left out only if our setup broke it, and we say so.
None was. One run with `aoa` was done before the second kill (`"cuts": 1`).

The computer slept during two of the failure runs of that day, `network` with Codex and `limit` with Claude Code, so their
`seconds` mean nothing.

See [`../docs/notes/swebench.md`](../docs/notes/swebench.md) for the protocol and what has actually been run.
