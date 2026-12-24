<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme/logo-dark.svg" />
    <img src="docs/assets/readme/logo-light.svg" alt="Age of Agents (aoa): coding tasks in, a tested branch out" width="520" />
  </picture>
</p>

<p align="center">
  <b>Give your agent a list of coding tasks. <code>aoa</code> finishes them,<br />
  even when an agent crashes, breaks the build or hits its usage limit.</b>
</p>

<div align="center">

[![CI](https://github.com/bharadwaj6/ageOfAgents/actions/workflows/ci.yml/badge.svg)](https://github.com/bharadwaj6/ageOfAgents/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/bharadwaj6/ageOfAgents?sort=semver)](https://github.com/bharadwaj6/ageOfAgents/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**[Install](#install)** · **[Use it](#use-it)** · **[When things go wrong](#when-things-go-wrong)** ·
**[From your agent](#from-the-agent-you-already-use)** · **[Safety](#what-it-may-do-and-spend)** ·
**[Docs](https://bharadwaj6.github.io/ageOfAgents/)**

</div>

```console
$ aoa do "add YesNo: func YesNo(b bool) string" "add OnOff: func OnOff(b bool) string"
2 tasks · Claude Code, with Codex to take over if it fails or hits a limit
from 4e6188f Start
checking that `go build ./... && go test ./...` passes before any change ... yes

stops starting work at $10.00 or 20M tokens (--max-usd)
  ▸ 2 add OnOff: func OnOff(b bool) string
  ▸ 1 add YesNo: func YesNo(b bool) string
  ⏸ 2 Claude Code reached its usage limit, next try at 23:55
  ▸ 2 Codex carries on with the unfinished work
  ✓ 1 landed in 6s ($0.10)
  ✓ 2 landed in 9s

2 of 2 tasks landed on aoa/g-7fdc9763 (10s, $0.10)

  see it    git diff HEAD...aoa/g-7fdc9763
  take it   git merge aoa/g-7fdc9763
```

<sub>What `aoa` prints, here with stand-ins for the two agents.
<a href="https://bharadwaj6.github.io/ageOfAgents/design/live_eval/">What the real ones did</a>, with what went wrong.</sub>

## Install

On macOS:

```bash
brew install bharadwaj6/tap/aoa
```

On Linux, or without Homebrew:

```bash
curl -fsSL https://raw.githubusercontent.com/bharadwaj6/ageOfAgents/main/scripts/install.sh | sh
```

or, with Go, also on Windows: `go install github.com/bharadwaj6/ageOfAgents/cmd/aoa@latest`.

You also need git, and [Claude Code](https://bharadwaj6.github.io/ageOfAgents/harnesses/claude-code/) or
[Codex](https://bharadwaj6.github.io/ageOfAgents/harnesses/codex/), signed in. `aoa` runs the agents you already pay
for, and uses both if you have both. It is one program, with no service, database or account of its own.

## Use it

In any git repository, with nothing to set up:

```bash
aoa do "add a --json flag to list" "fix the date parser for leap years"
```

- **Each task gets its own agent and its own copy of the code.** Your files and your branch are not touched.
- **A finished task is added to one new branch only if your tests pass** with it and with everything added before it.
  Two changes that each work alone and break together do not both get in.
- **You look at the branch and merge it.** Nothing is pushed.

`aoa` finds the test command of Go, Rust, Node and Python projects and of Makefiles, and `--check "..."` names another.
Without tests it still works, and says of every task that nothing has checked it.

## When things go wrong

| What happens | What `aoa` does |
|---|---|
| An agent hits its usage limit | The other agent carries on with the half-done work. With none left, `aoa` waits, if the first is back within six hours |
| The network or the model is down | It tries again, or hands over to the other agent |
| An agent breaks the build | It gets another try, knowing what failed. Then the other agent gets one |
| Your laptop dies | `aoa do --resume` carries on from what was done |
| A task cannot be done | The others land. `aoa status` shows why it failed and where its work is |

Before this release, limits, crashes, broken tests and a lost network were tried on real agents:
[what held, what broke and what is still to be shown](https://bharadwaj6.github.io/ageOfAgents/design/live_eval/).

## From the agent you already use

Install the plug-in, and ask for work the way you do now: *"use aoa to add rate limiting, fix the flaky upload test and
move the settings page to TypeScript"*. Your agent starts it in the background and tells you what came back.

```bash
claude plugin marketplace add bharadwaj6/ageOfAgents && claude plugin install aoa@age-of-agents
codex plugin marketplace add bharadwaj6/ageOfAgents && codex plugin add aoa@age-of-agents
```

**Branches from agents you ran yourself?** `aoa combine feat/search feat/export feat/rename` tests them together, gives
you one branch with those that work, and says which one breaks and why.

**Building something on top?** Every command speaks JSON, and there is a longer-lived mode that takes work from an
issue tracker and delivers pull requests: [drive it from another system](https://bharadwaj6.github.io/ageOfAgents/backend/).

## What it may do, and spend

- **It stops at $5 for each task**, or the same in tokens. `--max-usd` changes that.
- **The agents run as you.** They can read your files and reach the network. Codex runs in its own sandbox. Claude Code
  does not. Use `aoa` where you would run the agent yourself, and read [Security](SECURITY.md) first.
- **They cannot push by accident**, and they work from the project's instructions, not your personal ones. Claude Code
  is not given yours; Codex can only be told to ignore them.

## Do you need it?

For one change that you are watching, no: tell your agent to run the tests. Claude Code can also run several agents by
itself. `aoa` is for the list you want to walk away from. A program, not a model, keeps count, runs the tests and
decides what gets in, so the answer to "is it done?" does not come from the agent that did it.

It does not make a model better, and it is only as good a judge as your tests are. What has been measured so far, with
the results that did not go our way, and the full list of limits: [why aoa, and the
evidence](https://bharadwaj6.github.io/ageOfAgents/why/).

## More

[Get started](https://bharadwaj6.github.io/ageOfAgents/getting-started/) ·
[Commands](https://bharadwaj6.github.io/ageOfAgents/cli/) ·
[Settings](https://bharadwaj6.github.io/ageOfAgents/config-reference/) ·
[Other agents](https://bharadwaj6.github.io/ageOfAgents/harnesses/) ·
[How it works](https://bharadwaj6.github.io/ageOfAgents/design/architecture/) ·
[Decisions](https://bharadwaj6.github.io/ageOfAgents/design/adr/) ·
[Changelog](CHANGELOG.md) ·
[Contributing](CONTRIBUTING.md)
