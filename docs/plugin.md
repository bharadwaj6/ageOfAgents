# Use it from your agent

With the plug-in, you ask the agent you already talk to, and it runs `aoa` for you: it writes the tasks, starts
them in the background, carries on, and tells you what came back.

> Use aoa to add rate limiting to the API, fix the flaky upload test, and move the settings page to TypeScript.

[Install `aoa`](install.md) first. The plug-in is instructions for your agent, not the program.

=== "Claude Code"

    ```bash
    claude plugin marketplace add bharadwaj6/ageOfAgents
    claude plugin install aoa@age-of-agents
    ```

=== "Codex"

    ```bash
    codex plugin marketplace add bharadwaj6/ageOfAgents
    codex plugin add aoa@age-of-agents
    ```

Start a new session afterwards. It adds two skills, which your agent uses when they fit, or when you name them
(in Claude Code as `/aoa:run-coding-tasks` and `/aoa:combine-branches`):

| Skill | For | Runs |
|---|---|---|
| `run-coding-tasks` | getting a list of tasks done while you carry on | [`aoa do`](cli.md#aoa-do) |
| `combine-branches` | testing branches that other agents have finished, such as your agent's own subagents, together | [`aoa combine`](cli.md#aoa-combine) |

## Good to know

- **The run belongs to the session.** When you close the session, its background commands stop, and `aoa` with
  them. Nothing is lost: ask for the run to be resumed, or run `aoa do --resume` yourself.
- **Codex asks for permission.** Its sandbox keeps commands from writing to `.git` and from the network, and `aoa`
  needs both. Allow the command to run outside the sandbox.
- **It does not merge by itself.** You get a branch, and the agent is told to read it before it reports.
- **It does not nest.** An agent that `aoa` started cannot start `aoa do` again.

To write your own integration, use the JSON that every command prints with `--json`: see [aoa as a
backend](backend.md).
