---
name: run-coding-tasks
description: Hand coding tasks to separate agents with `aoa`, in the background, and get back one branch that passes the tests. Use when the user has several independent coding tasks, wants work done while they carry on with something else, wants it to survive usage limits and crashes, or says "aoa". Not for one small edit you can just make.
argument-hint: "[tasks]"
---

# Get coding tasks done with aoa

`aoa do` gives each task to a Claude Code or Codex session of its own, in its own git worktree. It runs the
project's tests on each result, and what passes goes on one new branch. After a crash, a lost connection or a
usage limit it carries on. The user's checkout is never touched.

## 1. Write the tasks

- An agent sees its task, the list of the other tasks, and the repository. It sees nothing of this conversation,
  so put in what it needs: what "done" means, which files, what you have already found out.
- All of them start from the last commit, at the same time. Work that builds on another task belongs in that task.
  Two tasks that rewrite the same lines cost one of them a second attempt.
- Uncommitted changes are not included. If the tasks need them, ask the user to commit first.
- Each task uses the user's Claude or Codex plan. If they did not list the tasks themselves, show them your list
  and get a yes before you start.

## 2. Start it in the background

```bash
aoa do "Add a --json flag to the list command, with a test" "Fix the date parser for leap years, see TestParseDate"
```

This takes minutes to hours. In Claude Code, run it with `run_in_background: true`. You are told when it ends, so
carry on with something else or end your turn, and do not poll or sleep. If your shell cannot do that, keep the
command open and wait with the longest wait you have.

- Long task: pass it as `"$(cat <<'EOF' … EOF)"`, so the shell leaves its text alone.
- It finds the test command by itself and says which. If it finds none, or the wrong one, add `--check "…"`.
- `aoa` writes to `.git` and its agents need the network. If your shell is sandboxed, ask for this command to run
  outside the sandbox. In Codex that is always needed.
- `aoa: command not found`: give the user this link and stop there, do not install it unasked:
  https://github.com/bharadwaj6/ageOfAgents#install

## 3. Report what came back

The end of the output names the branch, and for each task that did not land, why, and where its work is. The exit
code is 0 when every task landed.

- Read `git diff HEAD...<branch>` before you say anything about it. The tests passing is all that `aoa` knows.
- Merge the branch only if the user asked for that. Otherwise give them the `git merge` line it printed.
- For a task that did not land, finish it in the worktree it names, or start it again with what was missing.

## If it is still going, or stopped

- `aoa status` shows the latest run: what landed, what is being worked on, and any limit it is waiting for.
- At a usage limit it switches to the other agent if there is one, and otherwise waits and says until when. Tell
  the user that time.
- `aoa do --resume` carries on with a run that was interrupted, for example because this session ended.
