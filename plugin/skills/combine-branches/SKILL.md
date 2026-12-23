---
name: combine-branches
description: Test finished branches together with `aoa` before any is merged, and find the one that breaks. Use after your own subagents or other sessions each left a branch or worktree, or when the user has several branches and wants to know which of them work together.
argument-hint: "[branches]"
---

# Test branches together with aoa

Branches that each pass the tests can still break one another. `aoa combine` merges them in a throwaway copy of
the last commit and runs the project's tests on the result. If those fail, it finds out which branch is to blame,
and puts the others on one new branch. No agent runs, so it costs nothing but the time the tests take.

```bash
aoa combine feat/search feat/export feat/rename
```

1. Find the branches: `git worktree list` shows the ones your subagents worked in. Only commits count, so commit
   what your own subagents left uncommitted. If the changes are not yours or theirs, ask the user.
2. Name the branches in the order they should go in: when two do not go together, the first one stays.
3. Run it, in the background if the tests are slow. It finds the test command by itself, or takes `--check "…"`.
   It writes to `.git`, so a sandboxed shell has to be allowed to run it outside the sandbox.
4. For each branch left out it says why: it conflicts, and in which files; it fails the tests by itself; or it
   passes alone and fails with the ones before it. Fix that on the branch and run it again.
5. The result is a new branch, `aoa/combined-…`. Merge it only if the user asked for that. Otherwise give them
   the `git merge` line it printed.
