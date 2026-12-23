# Claude Code

This page is about Claude Code doing the tasks. To run `aoa` from a Claude Code session, see
[Use it from your agent](../plugin.md).

**Status: verified.**

```toml
backend = "claudecode"
```

Needs the `claude` CLI on `$PATH` and authenticated.

## What aoa runs

```
claude --setting-sources project --allowedTools "Bash(go test:*)" … --permission-mode acceptEdits --output-format json -p "<prompt>"
```

- **`--setting-sources project`** leaves out what is personal to you: your own `CLAUDE.md`, hooks, skills, plugins and
  allowed commands. Your saved memory is off as well. The project's `CLAUDE.md` and `.claude/` apply. From your own
  settings `aoa` passes on `env`, the model and effort, the sign-in helpers, the sandbox and denied permissions. To
  start it differently, set the whole command line in
  [`[backends.claudecode]`](byo-cli.md), and `aoa` adds nothing to it.

- **`--allowedTools`** lets it run your Gate's commands, with other arguments too, so that it can run a single test.
  Without that a headless Claude Code is refused every command that changes something, and would never have run what it
  wrote. Allow more in the project's `.claude/settings.json`.
- **`--permission-mode acceptEdits`** is required. Without a permission mode, headless `claude -p` runs
  but declines to write files, so every Task fails with "agent produced no changes". The worktree is
  the agent's sandbox; the Gate, not the agent, decides what merges.
- **`--output-format json`** is what makes cost accounting real here. Without it stdout is prose and
  the only fallback is asking the model to self-report, which produces a confident invented number.

## Cost

Real counts from the CLI's own envelope, summing `input_tokens`, `output_tokens`,
`cache_creation_input_tokens` and `cache_read_input_tokens` — cache reads are real spend. The dollar
figure charged is the envelope's own `total_cost_usd`, which prices input, output and cache tokens at
their real rates; it is read even when the CLI exits non-zero. `[pricing]` is then only a fallback, for
a run whose envelope carried no cost, keyed by the model id the CLI reports:

```toml
[pricing]
"claude-sonnet-4-5" = 3.0
```
