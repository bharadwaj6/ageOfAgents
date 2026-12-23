# ADR 025: Safe Without Being Told

## Status
Accepted. Changes the defaults of [ADR 017](017-spend-is-bounded-before-it-happens.md), which had every limit
off, and narrows what [ADR 018](018-the-agent-is-not-confined.md) accepts. The agent is still not confined.

## Context
`aoa do` is meant to be the first thing a person types, and the plug-in lets another agent type it for them. Whoever
starts it has not read the configuration reference. Three things went wrong, or could, with nothing configured:

- **Spending had no limit.** An agent that goes in circles was stopped only by the number of attempts.
- **Agents followed instructions that were not meant for them.** Harnesses load a person's own instruction file,
  hooks, skills and saved memory. In one of our own runs a personal "commit and push when you are done" made an
  agent push straight to the main branch, around the Gate.
- **A test that never ends held up the whole run.** Agents had a time limit, and the Gate had none.

Confining the agent would solve more than this. ADR 018 rejected building a sandbox, and that has not changed.

## Decision
1. **A spending limit is always on.** A run of `aoa do` may spend $5 for each open task, and a Goal in a workspace
   $25. Both have a limit in tokens too, at two million for a dollar, because Codex reports no dollars. The numbers
   are several times what tasks have cost us, so only a run that is out of hand meets them. Going without a limit
   has to be written down: `--max-usd 0`, or a negative number in `aoa.toml`.
2. **Agents get the project's instructions and not the person's**, where the harness can do that. Claude Code can. Of
   the personal settings `aoa` passes on how it signs in, its model, its sandbox and what it is denied. Codex cannot
   leave out a personal `AGENTS.md`. Every prompt therefore also says that personal instructions do not apply.
   Claude Code may run the Gate's commands, which a personal setting used to allow or nothing did. `aoa` runs them on
   the same code anyway.
3. **Agents cannot push by accident.** They run with a git configuration in which pushing to the repository's
   remotes, or to another machine, leads nowhere. Fetching works, and so does pushing between local directories,
   which test suites do.
4. **The Gate has a time limit**, 30 minutes unless `verify_timeout` says otherwise.

An agent's own `--max-budget-usd` was considered as the limit. Only one harness has it, and it does not cover the
next attempt.

## Consequences
- A Goal without a limit in `aoa.toml` now stops at $25 or 50 million tokens. `0` used to mean no limit, and now
  means the default.
- A limit stops the next attempt from starting. The ones under way finish, so a run can end somewhat above it.
- People whose agents relied on a personal instruction, skill or permission have to put it in the project, or set
  the command line themselves in `[backends.claudecode]`, which `aoa` then leaves alone.
- None of this stops an agent that is set on getting out. It can read your files and use your credentials, and it can
  undo a git setting. [Security](../../security.md) says so.
