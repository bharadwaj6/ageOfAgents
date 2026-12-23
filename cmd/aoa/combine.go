package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bharadwaj6/ageOfAgents/internal/mergequeue"
	"github.com/bharadwaj6/ageOfAgents/internal/orchestrator"
	"github.com/bharadwaj6/ageOfAgents/internal/verify"
	"github.com/bharadwaj6/ageOfAgents/internal/worktree"
	"github.com/bharadwaj6/ageOfAgents/pkg/api"
)

func cmdCombine(args []string) error {
	fs := flag.NewFlagSet("combine", flag.ExitOnError)
	describe(fs, "aoa combine — test branches together and get back one that has those that work.\n\n"+
		"For work that is already done, by you or by any agent. The branches are merged,\n"+
		"in the order given, in a throwaway copy of your last commit, and your tests run\n"+
		"on the result. If they fail, the branches are added one at a time to find which\n"+
		"one breaks them. The rest end up on one new branch, which is yours to merge.\n"+
		"Your checkout and the branches themselves are not touched, and no agent runs.\n\n"+
		"Exits 0 when every branch is in and 1 when any was left out.",
		"aoa combine feat/search feat/export")
	var o doOptions
	fs.StringVar(&o.repo, "repo", ".", "the git repository, or any directory inside it")
	fs.StringVar(&o.check, "check", "", "shell command that must pass (default: found from the project's files)")
	fs.BoolVar(&o.noCheck, "no-check", false, "combine without testing: only leave out what does not merge")
	fs.BoolVar(&o.asJSON, "json", false, "print only the result, as one JSON line (pkg/api CombineResult)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := rejectStrayFlags(fs.Args()); err != nil {
		return &exitError{code: 2, err: err}
	}
	if fs.NArg() == 0 {
		return &exitError{code: 2, err: errors.New("name the branches to combine: aoa combine feat/search feat/export (`aoa sessions` lists the ones agents have worktrees for)")}
	}
	ctx, stop := untilStopped()
	defer stop()
	top, err := repoRoot(ctx, o.repo)
	if err != nil {
		return err
	}
	out := io.Writer(os.Stdout)
	if o.asJSON {
		out = io.Discard
	}
	res, err := combine(ctx, top, fs.Args(), o, out)
	if ctx.Err() != nil {
		return &exitError{code: exitInterrupted, err: errors.New("stopped: nothing was combined, and nothing is left behind")}
	}
	if err != nil {
		return err
	}
	if o.asJSON {
		if err := printJSON(res); err != nil {
			return err
		}
	}
	if n := leftOut(res); n > 0 {
		return fmt.Errorf("%d of %s left out", n, plural(len(res.Branches), "branch"))
	}
	return nil
}

// leftOut counts the branches that did not make it into the result.
func leftOut(res api.CombineResult) (n int) {
	for _, b := range res.Branches {
		if b.Status == api.CombineConflict || b.Status == api.CombineBreaks {
			n++
		}
	}
	return n
}

// combine merges the named branches onto the checked-out commit, in a worktree
// of its own that is gone when it returns, and points a new branch at the result.
func combine(ctx context.Context, top string, names []string, o doOptions, out io.Writer) (res api.CombineResult, err error) {
	repo := worktree.OpenRepo(top)
	base, err := repo.RevParse(ctx, "HEAD^{commit}")
	if err != nil {
		return res, fmt.Errorf("%s has no commit yet, so there is nothing to combine onto", top)
	}
	res = api.CombineResult{Schema: api.ContractVersion, Base: base}
	if res.Branches, err = namedBranches(ctx, repo, names); err != nil {
		return res, err
	}
	cfg, _, err := ownConfig(top)
	if err != nil {
		return res, err
	}
	if err := chooseCheck(&cfg, top, o); err != nil {
		return res, err
	}
	res.Check = gateString(cfg.Verify)

	id := orchestrator.ShortID()
	tree := filepath.Join(top, ".aoa", "combine-"+id)
	if err := makeAoaDir(top); err != nil {
		return res, err
	}
	if err := repo.AddDetached(ctx, tree, base); err != nil {
		return res, fmt.Errorf("create a copy to combine in: %w", explainSandbox(err))
	}
	defer func() {
		// Also when a signal ended it: nothing here is worth keeping.
		err = errors.Join(err, repo.RemoveDetached(context.WithoutCancel(ctx), tree))
	}()

	fmt.Fprintf(out, "combining %s\nonto %s\n", plural(len(res.Branches), "branch"), baseLine(ctx, repo, base))
	for _, b := range res.Branches {
		if b.Uncommitted {
			fmt.Fprintf(out, "     (%s has changes in its worktree that are not committed, so they are not included)\n", b.Name)
		}
	}
	if err := checkBase(ctx, cfg, tree, "nothing was combined", out); err != nil {
		return res, err
	}

	c := combiner{
		repo: worktree.OpenRepo(tree), base: base, branches: res.Branches,
		gate: verify.Verifier{Commands: verify.ToCommands(cfg.Verify), Sandbox: cfg.Sandbox, Image: cfg.SandboxImage},
	}
	tip, err := c.run(ctx, out)
	if err != nil || ctx.Err() != nil {
		return res, errors.Join(err, ctx.Err())
	}
	if tip != base {
		res.Branch = "aoa/combined-" + id
		if err := repo.EnsureBranch(ctx, res.Branch, tip); err != nil {
			return res, fmt.Errorf("create %s: %w", res.Branch, err)
		}
	}
	printCombined(out, res)
	return res, nil
}

// namedBranches resolves what the user named, each to the commit it is at now.
func namedBranches(ctx context.Context, repo *worktree.Repo, names []string) ([]api.CombinedBranch, error) {
	listed, err := worktree.ListWorktrees(ctx, repo.Dir)
	if err != nil {
		return nil, err
	}
	var out []api.CombinedBranch
	for _, name := range names {
		if slices.ContainsFunc(out, func(b api.CombinedBranch) bool { return b.Name == name }) {
			continue
		}
		commit, err := repo.RevParse(ctx, name+"^{commit}")
		if err != nil {
			return nil, &exitError{code: 2, err: fmt.Errorf("no branch or commit %q in %s", name, repo.Dir)}
		}
		b := api.CombinedBranch{Name: name, Commit: commit}
		for _, w := range listed {
			if w.Branch != name || w.Path == repo.Dir || w.Prunable {
				continue // the checkout's own uncommitted work is reported with the base
			}
			if b.Uncommitted, err = worktree.OpenRepo(w.Path).Dirty(ctx); err != nil {
				return nil, fmt.Errorf("look at the worktree of %s: %w", name, err)
			}
		}
		out = append(out, b)
	}
	return out, nil
}

// combiner works out which branches go together, in a worktree of its own.
type combiner struct {
	repo     *worktree.Repo
	gate     verify.Verifier
	base     string
	branches []api.CombinedBranch // Status and what explains it are filled in
	changed  map[string][]string  // files each branch changes, by name
}

// run settles every branch and returns the commit that has the ones that work.
// Most of the time they all do, so everything is merged and tested at once. Only
// when that fails is each one tested on top of those before it.
func (c *combiner) run(ctx context.Context, out io.Writer) (tip string, err error) {
	c.changed, tip = map[string][]string{}, c.base
	for i := range c.branches {
		b := &c.branches[i]
		files, err := c.repo.ChangedFiles(ctx, b.Commit)
		if err != nil {
			return "", fmt.Errorf("read what %s changes: %w", b.Name, err)
		}
		c.changed[b.Name] = files
		if has, err := c.repo.Contains(ctx, b.Commit); err != nil {
			return "", err
		} else if has {
			b.Status = api.CombineEmpty
			continue
		}
		sha, err := c.repo.Merge(ctx, b.Commit, "merge: "+b.Name)
		var conflict *worktree.ConflictError
		switch {
		case errors.As(err, &conflict):
			if err := c.repo.Scrub(ctx); err != nil {
				return "", err
			}
			c.conflicts(b, conflict.Files)
		case err != nil:
			return "", fmt.Errorf("merge %s: %w", b.Name, err)
		default:
			b.Status, tip = api.CombineIn, sha
		}
	}
	if tip == c.base || len(c.gate.Commands) == 0 {
		return tip, nil
	}
	if res := c.gate.Run(ctx, c.repo.Dir); res.Passed || ctx.Err() != nil {
		return tip, c.repo.Scrub(context.WithoutCancel(ctx))
	}
	fmt.Fprintf(out, "together they fail the check; adding them one at a time to find out why\n\n")
	return c.oneByOne(ctx)
}

// oneByOne adds the branches in order, each only if the check passes with it.
func (c *combiner) oneByOne(ctx context.Context) (tip string, err error) {
	if err := c.reset(ctx, c.base); err != nil {
		return "", err
	}
	tip = c.base
	for i := range c.branches {
		c.branches[i].Status = "" // nobody is in until it has passed
	}
	q := mergequeue.New(c.repo, c.gate)
	for i := range c.branches {
		b := &c.branches[i]
		b.With, b.Files = nil, nil
		if has, err := c.repo.Contains(ctx, b.Commit); err != nil {
			return tip, err
		} else if has {
			b.Status = api.CombineEmpty
			continue
		}
		p := mergequeue.Proposal{TicketID: b.Name, Branch: b.Commit}
		got, err := q.Process(ctx, p)
		if err != nil || ctx.Err() != nil {
			return tip, errors.Join(err, ctx.Err())
		}
		switch {
		case got.Merged:
			b.Status, tip = api.CombineIn, got.MergeCommit
		case got.Tree == "": // it never got as far as the check
			c.conflicts(b, got.Conflicts)
		default:
			b.Status, b.Output = api.CombineBreaks, strings.TrimSpace(lastLines(got.Output, failOutputLines))
			if tip == c.base {
				break // on its own already
			}
			// Broken, or only at odds with what is in already? Whoever has to fix
			// it needs to know which.
			if err := c.reset(ctx, c.base); err != nil {
				return tip, err
			}
			alone, err := q.DryRun(ctx, p)
			if err != nil || ctx.Err() != nil {
				return tip, errors.Join(err, ctx.Err())
			}
			if alone.Verified {
				b.With = c.in()
			}
		}
		if err := c.reset(ctx, tip); err != nil {
			return tip, err
		}
	}
	return tip, nil
}

// reset puts the worktree at commit, without whatever the last check left in it.
func (c *combiner) reset(ctx context.Context, commit string) error {
	if err := c.repo.Scrub(ctx); err != nil {
		return err
	}
	return c.repo.ResetHard(ctx, commit)
}

// in lists the branches that are in so far.
func (c *combiner) in() []string {
	var names []string
	for _, b := range c.branches {
		if b.Status == api.CombineIn {
			names = append(names, b.Name)
		}
	}
	return names
}

// conflicts records that b does not merge because of files, and which of the
// branches that are in changed those too. None means the base did.
func (c *combiner) conflicts(b *api.CombinedBranch, files []string) {
	b.Status, b.Files = api.CombineConflict, files
	for _, name := range c.in() {
		if name != b.Name && slices.ContainsFunc(c.changed[name], func(f string) bool { return slices.Contains(files, f) }) {
			b.With = append(b.With, name)
		}
	}
}

// printCombined says how each branch fared and how to take the result.
func printCombined(w io.Writer, res api.CombineResult) {
	in := 0
	for _, b := range res.Branches {
		switch b.Status {
		case api.CombineIn:
			in++
			fmt.Fprintf(w, "  ✓ %s\n", b.Name)
		case api.CombineEmpty:
			fmt.Fprintf(w, "  · %s has nothing that is not there already\n", b.Name)
		case api.CombineConflict:
			with := "your last commit"
			if len(b.With) > 0 {
				with = strings.Join(b.With, " and ")
			}
			fmt.Fprintf(w, "  ✗ %s conflicts with %s", b.Name, with)
			if len(b.Files) > 0 {
				fmt.Fprintf(w, " in %s", strings.Join(b.Files, ", "))
			}
			fmt.Fprintln(w)
		case api.CombineBreaks:
			if len(b.With) > 0 {
				fmt.Fprintf(w, "  ✗ %s passes the check alone, and fails it together with %s\n", b.Name, strings.Join(b.With, " and "))
			} else {
				fmt.Fprintf(w, "  ✗ %s fails the check by itself\n", b.Name)
			}
			fmt.Fprintf(w, "%s", outputTail(b.Output))
		}
	}
	fmt.Fprintln(w)
	if res.Branch == "" {
		fmt.Fprintln(w, "Nothing to take: no new branch was made. Your checkout and branches are as they were.")
		return
	}
	fmt.Fprintf(w, "%d of %s combined on %s\n", in, plural(len(res.Branches), "branch"), res.Branch)
	if res.Check == "" {
		fmt.Fprintln(w, "UNCHECKED: no test command ran, so read the changes before you use them.")
	}
	fmt.Fprintf(w, "\n  see it    git diff HEAD...%s\n  take it   git merge %s\n", res.Branch, res.Branch)
}
