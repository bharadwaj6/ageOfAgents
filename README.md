<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/logo-dark.svg" />
    <img src="docs/assets/readme/logo-light.svg" alt="Age of Agents (aoa): an orchestra of coding agents" width="520" />
  </picture>
</p>

<p align="center">
  <b>Give your agent a list of coding tasks, and <code>aoa</code> finishes them, even when an agent crashes, breaks the build or hits its usage limit.</b>
</p>

<div align="center">

[![CI](https://github.com/bharadwaj6/ageOfAgents/actions/workflows/ci.yml/badge.svg)](https://github.com/bharadwaj6/ageOfAgents/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/bharadwaj6/ageOfAgents?sort=semver)](https://github.com/bharadwaj6/ageOfAgents/releases)
[![Docs](https://img.shields.io/badge/docs-bharadwaj6.github.io-blue.svg)](https://bharadwaj6.github.io/ageOfAgents/)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

</div>

<!-- Recording: a real `aoa do` run in which Claude Code hits its usage limit and Codex carries on.
     Made with `scripts/live/run.py fault --agent claude --fault limit`. Goes here once recorded. -->

```console
$ aoa do "add a --json flag to list" "fix the leap-year date parser" "make the upload test deterministic"
3 tasks · Claude Code, with Codex to take over if it fails or hits a limit
from 4f2a91c fix: trim trailing slash in config paths
checking that `go build ./... && go test ./...` passes before any change ... yes

stops starting work at $15.00 or 30M tokens (--max-usd)
  ▸ 1 add a --json flag to list
  ▸ 2 fix the leap-year date parser
  ▸ 3 make the upload test deterministic
  ✓ 2 landed in 3m12s ($0.41)
  ↻ 3 check failed: go test ./... — trying again
  ✓ 3 landed in 6m04s ($0.77)
  ⏸ 1 Claude Code reached its usage limit, next try 18:40
  ▸ 1 Codex carries on with the unfinished work
  ✓ 1 landed in 11m30s

3 of 3 tasks landed on aoa/g-7c1e05d2 (11m30s)

  see it    git diff HEAD...aoa/g-7c1e05d2
  take it   git merge aoa/g-7c1e05d2
```

*An example of what a run prints, not a recording of one.*

Run it in any git repository, with nothing to set up first. Each task gets its own agent in its own git
worktree. It finds your tests from the project's files and runs them before any agent starts. A task
lands on the new branch only if your tests pass with it **and** with everything that landed before it. Your
checkout, your branch and your uncommitted changes are never touched, and nothing is pushed.

## Install

> [!NOTE]
> `aoa do`, `aoa combine` and the plug-in are on `main` and **not in a release yet**. Until v0.6.0 is out,
> install with `go install github.com/bharadwaj6/ageOfAgents/cmd/aoa@main` (Go 1.26.4+). The commands below
> install v0.5.0, which does not have them.

```bash
curl -fsSL https://raw.githubusercontent.com/bharadwaj6/ageOfAgents/main/scripts/install.sh | sh
```

macOS and Linux, amd64 and arm64. On Windows, or with Go 1.26.4+: `go install github.com/bharadwaj6/ageOfAgents/cmd/aoa@latest`.
You need [Claude Code](https://bharadwaj6.github.io/ageOfAgents/harnesses/claude-code/) or
[Codex](https://bharadwaj6.github.io/ageOfAgents/harnesses/codex/) signed in. With both, the second takes over when the first can't go on.

## When something goes wrong

Only a wrong change uses up one of a task's attempts. Everything else is an interruption, and the work carries on.

| What happens | What `aoa do` does |
|---|---|
| an agent hits its usage limit | the other agent carries on with the unfinished work, in the same directory |
| every agent is at its limit | waits for the first one back if that is within six hours; otherwise stops and says when |
| the network or the model's service fails | the other agent carries on; with none, retries with backoff |
| the tests fail | the agent tries once more, knowing why; then the other agent gets one try |
| you press Ctrl-C, or the machine dies | nothing is lost: `aoa do --resume` carries on from what was done |

Each run's state is replayed from an append-only log in `.aoa/runs/`, which is why a killed run resumes. The
design is in [ADR 024](https://bharadwaj6.github.io/ageOfAgents/design/adr/024-an-interruption-is-not-a-failure/).

## Work that is already done: `aoa combine`

Claude Code's own subagents, or your other sessions, each leave a branch. Nothing has shown that the
branches work together.

```bash
aoa combine feat/search feat/export feat/rename
```

`aoa combine` merges them in a throwaway copy and runs your tests. It keeps what works on `aoa/combined-<id>` and
names each branch it left out: one that **conflicts**, one that **fails alone**, or one that **passes alone and
fails together**. No agent runs.

## From your agent

Ask the agent you already talk to, and it runs `aoa` for you in the background:

```bash
claude plugin marketplace add bharadwaj6/ageOfAgents && claude plugin install aoa@age-of-agents
```

Codex has the same plug-in. See [Use it from your agent](https://bharadwaj6.github.io/ageOfAgents/plugin/).

## Safe by default

- **A spending cap is always on**: $5 per open task, or 2M tokens per dollar for agents that report no cost.
- **Agents are kept to the project's instructions, not your personal ones.** Claude Code is not given yours; Codex
  can only be told to ignore them.
- **`git push` fails for agents.** That stops an accident, not an agent set on getting around it.
- **Your tests get 30 minutes per change by default** (`verify_timeout`), so a hanging test cannot hang the run.

> [!WARNING]
> **`aoa` does not confine the agent.** It runs as you, with your files, credentials and network. The worktree
> is a working directory, not a boundary. Claude Code runs unsandboxed; Codex brings a sandbox of its own, which
> `aoa` does not verify. Run agents where you would run untrusted code. See [Security](https://bharadwaj6.github.io/ageOfAgents/security/) and [`SECURITY.md`](SECURITY.md).

## Beyond one command

`aoa do` runs on a Scheduler you can drive directly: `aoa goal` and `aoa run` on a configured workspace, with
budgets per day, one pull request per goal, and a JSON contract for task boards, bots and CI.
The [CLI reference](https://bharadwaj6.github.io/ageOfAgents/cli/) and [Drive it from another system](https://bharadwaj6.github.io/ageOfAgents/backend/)
cover that. Other harnesses (Cursor, Grok, Gemini, native APIs, any CLI) are in
[Harnesses](https://bharadwaj6.github.io/ageOfAgents/harnesses/).

## Honest limits

- **Your tests are the only judge.** A weak suite lets a bad change land. When no test command is found, tasks
  still land and every line says **unchecked**.
- **`aoa` doesn't make a model smarter.** The harness sets the level of the work.
- **Whether the Gate changes outcomes at scale is not established.** The pre-registered pilot rejected 0 of
  20 proposals. [Why aoa, and the evidence](https://bharadwaj6.github.io/ageOfAgents/why/) has every number
  and its denominator.
- **Budgets can overshoot by one attempt per agent.** Attempts already running finish.

More of them, and what `aoa` refuses to do: [Limits](https://bharadwaj6.github.io/ageOfAgents/why/#honest-limits).

## Docs and contributing

**[bharadwaj6.github.io/ageOfAgents](https://bharadwaj6.github.io/ageOfAgents/)**: [Get started](https://bharadwaj6.github.io/ageOfAgents/getting-started/) ·
[CLI](https://bharadwaj6.github.io/ageOfAgents/cli/) · [Configuration](https://bharadwaj6.github.io/ageOfAgents/config-reference/) ·
[Architecture](https://bharadwaj6.github.io/ageOfAgents/design/architecture/) · [Decision records](https://bharadwaj6.github.io/ageOfAgents/design/adr/) ·
[Changelog](CHANGELOG.md)

Read [`CONTRIBUTING.md`](CONTRIBUTING.md), and [`AGENTS.md`](AGENTS.md) for the rules the design won't bend on.
`make check` runs the hermetic suite, with no API keys needed.

The Gate's rule is Graydon Hoare's [not-rocket-science rule](https://graydon2.dreamwidth.org/1597.html):
*automatically maintain a repository of code that always passes all the tests*. `aoa` applies it to agents
that are faster, cheaper, more numerous and considerably more confident than they have earned. MIT licensed.
