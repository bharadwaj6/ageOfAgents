# ADR 023: `aoa do` Needs No Workspace

## Status
Accepted. Extends [ADR 016](016-deliver-a-goal-as-a-pull-request.md) (Goal branches, now without a
remote) and [ADR 015](015-aoa-is-a-backend.md) (a caller can start and drive work in one call). Reverses
nothing.

## Context
Until now the first real use of `aoa` was five steps: create a workspace beside the project, adopt the
project into it, edit a TOML file to choose an agent, submit a goal, run it. The result was then a merge
on the branch the user had checked out. Each step has a reason in a long-lived workspace. None has one for
a person, or another agent, who is in a repository with three things to get done.

Three designs were considered:

1. **Make `init` run by itself.** The least code, but it leaves a config file and a Gate in the project
   that the user did not ask for, and work still lands on the checked-out branch.
2. **One hidden workspace per repository.** Every run shares one Event Log and one Scheduler lock, so a
   second `aoa do` waits for the first, and yesterday's failure is in today's status.
3. **One workspace per run.** Costs a directory for each run and shares nothing.

## Decision
**`aoa do "task" ["task" ...]` runs in any git repository without setup. Each invocation is one Goal in a
workspace of its own, and lands on one new local branch.**

1. **A run is a workspace** at `<repo>/.aoa/runs/<goal-id>/`, with the settings it used, its Event Log and
   its worktrees. There is no second kind of state: replay, `status`, `events`, `ui` and the rest work on
   it unchanged. Runs share only git, so several can go at once.
2. **It is inside the checkout, and ignores itself** with a `.gitignore` of `*` in `.aoa/`. Inside is what
   lets a worktree find dependencies already installed in a parent directory. It is not inside `.git`,
   where harnesses refuse to edit and test runners do not look.
3. **Each task on the command line is one Task**, appended together with the Goal in one write. There is
   no planning step: whoever wrote the command has already split the work (golden rule 3).
4. **Work lands on `aoa/<goal-id>`**, cut from the commit that was checked out. This is ADR 016's Goal
   branch with the remote removed (`[delivery] mode = "branch"`). Merges are built in a worktree the run
   owns, so the checkout, its branch and uncommitted work are never written.
5. **The checks run once on the base before any agent starts.** A check that already fails would reject
   every task, after paying for all of them.
6. **No checks means "unchecked", everywhere it is reported.** Refusing would make `aoa do` useless in a
   repository without tests; calling the result verified would be false. `VerificationPassed` records that
   there was nothing to run, and the Goal's `Verified` condition is `Unknown`, not `True`. ADR 002 stands:
   a configured Gate is never skipped.
7. **What it finds out for itself comes from files and exit codes**, never from a model: the test command
   from the project's manifest and lock file, the agent from each harness's own "am I signed in" command.

## Consequences
- The first useful command is also the only one most people need. A workspace is for goals that arrive
  over time.
- A run's directory stays after it ends, because it is the record of what happened. Worktrees of finished
  tasks are removed; only a failed task's is kept. Nothing prunes old runs yet.
- The base is a commit, so uncommitted work is invisible to agents. `aoa do` says so when there is any.
- The checks run in a fresh worktree. A project that needs an untracked file or an install step to run its
  tests fails the check on the base, with that command's own output, and `--check` is the way to add one.
- A task's worktree is inside the repository, so a tool that searches the whole tree without respecting
  `.gitignore` sees copies while a run is going.
- **Tradeoff.** `aoa.toml` in a repository now has two readers. `aoa do` takes everything from it except
  where the work happens and where it lands.

## Research basis
None. This is a usability decision.
