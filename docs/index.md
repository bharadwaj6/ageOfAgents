# Age of Agents

**Give your agent a list of coding tasks. `aoa` finishes them, even when an agent crashes, breaks the build or hits
its usage limit.**

```bash
aoa do "add a --json flag to list" "fix the date parser for leap years"
```

Each task gets its own agent and its own copy of the code. A finished task is added to one new branch only if your
tests pass with it and with everything added before it. You look at the branch and merge it. It works in any git
repository, with [Claude Code](harnesses/claude-code.md) or [Codex](harnesses/codex.md), and uses both if you have both.

<div class="grid cards" markdown>

- :material-download: **[Install](install.md)**: one line of shell, a release binary, or Go
- :material-rocket-launch: **[Get started](getting-started.md)**: your first tasks, and what comes back
- :material-robot: **[Use it from your agent](plugin.md)**: the plug-in for Claude Code and Codex
- :material-shield-lock: **[Security](security.md)**: what the agents can reach, and what `aoa` keeps them from
- :material-console: **[Commands](cli.md)**: every command and flag
- :material-api: **[Drive it from another system](backend.md)**: JSON for task boards, bots and other programs

</div>

## When things go wrong

| What happens | What `aoa` does |
|---|---|
| An agent hits its usage limit | The other agent carries on with the half-done work. With none left, `aoa` waits, if the first is back within six hours |
| The network or the model is down | It tries again, or hands over to the other agent |
| An agent breaks the build | It gets another try, knowing what failed. Then the other agent gets one |
| The machine dies | `aoa do --resume` carries on from what was done |
| A task cannot be done | The others land. `aoa status` shows why it failed and where its work is |

## How it works

Everything that happens is written to a log, and all state is read back from it. That is why a run survives being
killed: the next one reads the log and carries on.

```mermaid
flowchart LR
    Tasks(["Tasks"]) --> Log[("Event Log")]
    Log -.->|replay| Sched{"Scheduler<br/>(a program, not a model)"}
    Sched -->|append| Log
    Sched ==>|starts| W[["Agents, each in<br/>its own git worktree"]]
    W -->|changes| Log
    Sched ==>|adds one at a time| G[/"Your tests, on the<br/>combined result"\]
    G -->|if they pass| Branch(["One new branch"])
```

No model coordinates the others, and agents do not talk to each other or vote. [Architecture](design/architecture.md)
says why, and each such choice has a [decision record](design/adr/README.md).

## Do you need it?

For one change that you are watching, no: tell your agent to run the tests. Claude Code can also run several agents by
itself. `aoa` is for the list you want to walk away from. The answer to "is it done?" comes from your tests, run by
`aoa` on the combined result, and not from the agent that did the work.

It does not make a model better, and it is only as good a judge as your tests are. What has been measured, with the
results that did not go our way, and the full list of limits: [why aoa, and the evidence](why.md).
