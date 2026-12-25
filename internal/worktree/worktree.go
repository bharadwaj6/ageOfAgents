// Package worktree manages the git substrate: an integration repository whose
// `main` branch is kept linearizable, and isolated per-ticket worktrees where
// agents do their work (docs/design/adr/002, /003). Workers edit their own worktree;
// the merge queue serializes merges into `main`.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultBranch is the integration branch kept always-green.
const DefaultBranch = "main"

// Repo is an integration git repository.
type Repo struct {
	Dir string
}

// Worktree is an isolated checkout on its own branch.
type Worktree struct {
	Path   string
	Branch string
}

// git runs a git command with a deterministic, config-independent identity so
// commits/merges work even when the machine has no global git config.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	var out bytes.Buffer
	if err := runGit(ctx, dir, &out, &out, args...); err != nil {
		return out.String(), fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, out.String())
	}
	return out.String(), nil
}

// gitStdout is git for reads whose output is parsed: it returns stdout only,
// so a warning git prints on stderr can never be mistaken for a path.
func gitStdout(ctx context.Context, dir string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	if err := runGit(ctx, dir, &stdout, &stderr, args...); err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String(), nil
}

// How often, and how far apart, runGit tries while another worktree of the
// repository is being created. That takes milliseconds.
const (
	gitTries = 15
	gitPause = 20 * time.Millisecond
)

// runGit runs git into the two buffers, which may be the same one. Many commands
// start by reading the entries of all the repository's worktrees, and die on one
// that is half written because another process is adding it right now. They have
// changed nothing by then, so they are run again.
func runGit(ctx context.Context, dir string, stdout, stderr *bytes.Buffer, args ...string) error {
	for try := 1; ; try++ {
		cmd := gitCmd(ctx, dir, args...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		err := cmd.Run()
		if err == nil || try == gitTries || !halfWrittenWorktree(stderr.String()) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(gitPause):
		}
		stdout.Reset()
		stderr.Reset()
	}
}

// halfWrittenWorktree recognises git's complaint about such an entry, by the
// file it names, since the words around it are translated.
func halfWrittenWorktree(msg string) bool {
	return strings.Contains(msg, "worktrees/") && strings.Contains(msg, "/commondir")
}

// gitCmd builds a git command with the config-independent identity.
func gitCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	pre := []string{
		"-c", "user.email=aoa@local",
		"-c", "user.name=Age of Agents",
		"-c", "commit.gpgsign=false",
		"-c", "advice.detachedHead=false",
		// No background auto-gc: keeps git operations deterministic and avoids a
		// detached `git gc --auto` process writing into .git while the workspace
		// is being torn down (which races cleanup under load).
		"-c", "gc.auto=0",
	}
	cmd := exec.CommandContext(ctx, "git", append(pre, args...)...)
	if dir != "" {
		cmd.Dir = dir
	}
	// Never wait on a credential prompt nobody will answer (fetch and push).
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

// InitRepo creates a fresh integration repo at dir on branch main with one
// initial commit, so worktrees have a base to branch from.
func InitRepo(ctx context.Context, dir string) (*Repo, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create repo dir: %w", err)
	}
	// --template= (empty) keeps the user's global init.templateDir out of a repo
	// that aoa itself creates. Otherwise their hooks land in it: a post-commit
	// that forks a background indexer races teardown, and — worse — a failing
	// pre-commit hook rejects every agent commit, surfacing as the useless
	// "agent produced no changes". An adopted repo keeps its own hooks; those
	// are the user's and legitimately apply.
	if _, err := git(ctx, dir, "init", "--template=", "-b", DefaultBranch); err != nil {
		return nil, err
	}
	readme := filepath.Join(dir, "README.md")
	if err := os.WriteFile(readme, []byte("# Project\n\nManaged by Age of Agents.\n"), 0o644); err != nil {
		return nil, fmt.Errorf("seed readme: %w", err)
	}
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return nil, err
	}
	if _, err := git(ctx, dir, "commit", "-m", "chore: initialize repository"); err != nil {
		return nil, err
	}
	return &Repo{Dir: dir}, nil
}

// OpenRepo wraps an existing repository directory.
func OpenRepo(dir string) *Repo { return &Repo{Dir: dir} }

// Head returns the current commit SHA of the integration branch.
func (r *Repo) Head(ctx context.Context) (string, error) {
	out, err := git(ctx, r.Dir, "rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}

// TopLevel returns the root of the working tree the repository's directory is
// in, which may be the directory itself or any parent of it.
func (r *Repo) TopLevel(ctx context.Context) (string, error) {
	out, err := gitStdout(ctx, r.Dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	return filepath.FromSlash(strings.TrimSpace(out)), nil
}

// Subject returns the first line of ref's commit message.
func (r *Repo) Subject(ctx context.Context, ref string) (string, error) {
	out, err := gitStdout(ctx, r.Dir, "log", "-1", "--format=%s", ref)
	return strings.TrimSpace(out), err
}

// Dirty reports whether tracked files have uncommitted changes, or untracked
// files exist that git does not ignore.
func (r *Repo) Dirty(ctx context.Context) (bool, error) {
	out, err := gitStdout(ctx, r.Dir, "status", "--porcelain")
	return strings.TrimSpace(out) != "", err
}

// GitDir returns the absolute path of the repository's git directory — usually
// <dir>/.git, and the linked worktree's own directory for a checkout added with
// `git worktree add`. It identifies the working tree a Scheduler writes: two
// workspaces that adopted the same repository resolve to the same path however
// their configured paths were spelled.
func (r *Repo) GitDir(ctx context.Context) (string, error) {
	out, err := git(ctx, r.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// Tree returns the git tree hash of HEAD — the content-addressed identity of
// what is committed, independent of the commit that carries it. Two commits with
// identical content share a tree hash whatever their branch, author, message or
// timestamp, which is what lets two Gate runs be compared for "the same content"
// by replay (the flaky_gate signature in internal/diagnose).
func (r *Repo) Tree(ctx context.Context) (string, error) {
	out, err := git(ctx, r.Dir, "rev-parse", "HEAD^{tree}")
	return strings.TrimSpace(out), err
}

// CurrentBranch returns the name of the repo's currently checked-out branch.
func (r *Repo) CurrentBranch(ctx context.Context) (string, error) {
	out, err := git(ctx, r.Dir, "rev-parse", "--abbrev-ref", "HEAD")
	return strings.TrimSpace(out), err
}

// AddWorktree creates a new worktree at dest on a fresh branch cut from the
// integration branch's current tip (HEAD). Cutting from HEAD rather than a fixed
// "main" lets aoa adopt an existing repo on any branch (master, a feature
// branch, …); for a scaffolded repo HEAD is main, so behavior is unchanged.
func (r *Repo) AddWorktree(ctx context.Context, dest, branch string) (*Worktree, error) {
	return r.AddWorktreeFrom(ctx, dest, branch, "HEAD")
}

// AddWorktreeFrom creates a new worktree at dest on a fresh branch cut from
// base — in pull-request delivery mode, the Goal branch (ADR 016).
func (r *Repo) AddWorktreeFrom(ctx context.Context, dest, branch, base string) (*Worktree, error) {
	// Normalize to absolute: MkdirAll resolves against the process CWD while
	// `git worktree add` resolves against the repo dir, so a relative dest would
	// create the directory in two different places (scattering worktrees wherever
	// aoa was launched). Pinning it absolute keeps both consistent.
	dest, err := filepath.Abs(dest)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return nil, fmt.Errorf("create worktree parent: %w", err)
	}
	// Two steps, so that either can be tried again: `worktree add -b` that dies
	// between them leaves the branch, and then refuses it for existing.
	if _, err := git(ctx, r.Dir, "branch", "--no-track", branch, base); err != nil {
		return nil, err
	}
	if _, err := git(ctx, r.Dir, "worktree", "add", dest, branch); err != nil {
		return nil, err
	}
	return &Worktree{Path: dest, Branch: branch}, nil
}

// OpenWorktree returns the worktree already at path, for an attempt that carries
// on in it. It fails when there is none, or when no branch is checked out in it.
func (r *Repo) OpenWorktree(ctx context.Context, path string) (*Worktree, error) {
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		return nil, fmt.Errorf("open worktree: %w", err)
	}
	branch, err := gitStdout(ctx, path, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("open worktree %s: %w", path, err)
	}
	// Whoever worked here is gone, so a lock still held is one it died with.
	lock, err := gitStdout(ctx, path, "rev-parse", "--path-format=absolute", "--git-path", "index.lock")
	if err != nil {
		return nil, fmt.Errorf("open worktree %s: %w", path, err)
	}
	if err := os.Remove(strings.TrimSpace(lock)); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("open worktree %s: %w", path, err)
	}
	return &Worktree{Path: path, Branch: strings.TrimSpace(branch)}, nil
}

// Dirty reports whether the worktree holds changes that are not committed.
func (w *Worktree) Dirty(ctx context.Context) (bool, error) {
	return (&Repo{Dir: w.Path}).Dirty(ctx)
}

// Ahead reports whether the worktree's branch has commits that base does not,
// and names its latest: an agent may commit its work itself.
func (w *Worktree) Ahead(ctx context.Context, base string) (head string, ahead bool, err error) {
	out, err := gitStdout(ctx, w.Path, "rev-list", "--count", base+"..HEAD")
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(out) == "0" {
		return "", false, nil
	}
	head, err = gitStdout(ctx, w.Path, "rev-parse", "HEAD")
	return strings.TrimSpace(head), err == nil, err
}

// AddDetached creates a worktree at dest with ref's commit checked out and no
// branch. A dest whose directory was deleted behind git's back is created again.
func (r *Repo) AddDetached(ctx context.Context, dest, ref string) error {
	dest, err := filepath.Abs(dest)
	if err != nil {
		return fmt.Errorf("resolve worktree path: %w", err)
	}
	_, err = git(ctx, r.Dir, "worktree", "add", "--force", "--detach", dest, ref)
	return err
}

// RemoveDetached removes a worktree AddDetached created, whatever is in it.
func (r *Repo) RemoveDetached(ctx context.Context, dest string) error {
	_, err := git(ctx, r.Dir, "worktree", "remove", "--force", dest)
	return err
}

// DeleteBranch deletes a local branch, merged or not. A branch that does not
// exist is not an error.
func (r *Repo) DeleteBranch(ctx context.Context, name string) error {
	if _, err := git(ctx, r.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err != nil {
		return nil
	}
	_, err := git(ctx, r.Dir, "branch", "-D", name)
	return err
}

// CommitError is Commit's error when git did not make the commit, most often
// because a hook of the project's refused it.
type CommitError struct {
	Message bool   // the changes were fine: it was the message that was refused
	Output  string // what git and the hooks said
	Err     error  // git's failure
}

// Error implements error.
func (e *CommitError) Error() string { return e.Err.Error() }

// Unwrap implements errors.Unwrap.
func (e *CommitError) Unwrap() error { return e.Err }

// Commit stages all changes in the worktree and commits them. It reports
// changed=false (and no error) when there is nothing to commit, and a
// *CommitError when git refuses to.
func (w *Worktree) Commit(ctx context.Context, msg string) (sha string, changed bool, err error) {
	return commitDir(ctx, w.Path, msg)
}

// DiffFromBase returns the patch this worktree's branch adds relative to where
// it diverged from base. Used to recover a proposal the Gate rejected, whose
// commits never reach the integration branch.
func (w *Worktree) DiffFromBase(ctx context.Context, base string) (string, error) {
	mergeBase, err := git(ctx, w.Path, "merge-base", base, "HEAD")
	if err != nil {
		return "", fmt.Errorf("merge-base %s: %w", base, err)
	}
	return git(ctx, w.Path, "diff", strings.TrimSpace(mergeBase)+"..HEAD")
}

// CommitAll stages and commits all changes in the integration repo's main
// worktree (used to seed scaffolding). Reports changed=false when clean.
func (r *Repo) CommitAll(ctx context.Context, msg string) (sha string, changed bool, err error) {
	return commitDir(ctx, r.Dir, msg)
}

// commitDir stages everything in dir and commits, reporting whether anything
// changed.
func commitDir(ctx context.Context, dir, msg string) (sha string, changed bool, err error) {
	ctx = context.WithoutCancel(ctx) // quick, and a git killed half way leaves its lock behind
	if _, err := git(ctx, dir, "add", "-A"); err != nil {
		return "", false, err
	}
	status, err := git(ctx, dir, "status", "--porcelain")
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(status) == "" {
		return "", false, nil
	}
	// Git writes this file once the hooks that judge the changes are content, and
	// before those that judge the message. An earlier commit may have left one.
	file, err := gitStdout(ctx, dir, "rev-parse", "--path-format=absolute", "--git-path", "COMMIT_EDITMSG")
	if err != nil {
		return "", false, err
	}
	file = strings.TrimSpace(file)
	if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		return "", false, fmt.Errorf("clear the last commit message: %w", err)
	}
	if out, err := git(ctx, dir, "commit", "-m", msg); err != nil {
		_, serr := os.Stat(file)
		return "", false, &CommitError{Message: serr == nil, Output: strings.TrimSpace(out), Err: err}
	}
	out, err := git(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(out), true, nil
}

// ConflictError is Merge's error when the two sides changed the same lines.
type ConflictError struct {
	Files []string // the files in conflict
	Err   error    // git's own report
}

// Error implements error.
func (e *ConflictError) Error() string { return e.Err.Error() }

// Unwrap implements errors.Unwrap.
func (e *ConflictError) Unwrap() error { return e.Err }

// Contains reports whether commit is already part of what is checked out.
func (r *Repo) Contains(ctx context.Context, commit string) (bool, error) {
	n, err := gitStdout(ctx, r.Dir, "rev-list", "--count", "HEAD.."+commit)
	return strings.TrimSpace(n) == "0", err
}

// Merge merges ref into the integration branch (no fast-forward, preserving a
// merge record). The commit's message calls it name.
//
// The message is the one git writes itself, which most projects' commit rules
// let through. Some want a type on every commit, so a merge whose commit is
// refused is made once more with one. The project's hooks judge both.
//
// On failure the repository is left exactly as git left it — possibly mid-merge
// with conflict markers on disk. Merge deliberately does not clean up with
// `merge --abort`: that call is itself fallible, and silently dropping its
// error (as this once did) meant a failed abort left `main` mid-merge while the
// caller reported a clean rejection. Recovery is the caller's job and must be
// unconditional — mergequeue.Queue restores the pre-merge HEAD with ResetHard,
// which subsumes what an abort would have done and reports its own failure as
// an error.
func (r *Repo) Merge(ctx context.Context, ref, name string) (sha string, err error) {
	ctx = context.WithoutCancel(ctx) // quick, and a git killed half way leaves its lock behind
	err = r.merge(ctx, ref, "Merge branch '"+name+"'")
	var conflict *ConflictError
	if err != nil && !errors.As(err, &conflict) {
		// Without a conflict, a merge is only left to abort if a hook refused it.
		if _, aerr := git(ctx, r.Dir, "merge", "--abort"); aerr == nil {
			err = r.merge(ctx, ref, "chore: merge "+name)
		}
	}
	if err != nil {
		return "", err
	}
	return r.Head(ctx)
}

// merge is one try at Merge. Its error is a *ConflictError if there are conflicts.
func (r *Repo) merge(ctx context.Context, ref, msg string) error {
	_, err := git(ctx, r.Dir, "merge", "--no-ff", "--no-edit", "-m", msg, ref)
	if err == nil {
		return nil
	}
	files, lerr := nulList(ctx, r.Dir, "diff", "--name-only", "--diff-filter=U", "-z")
	if lerr == nil && len(files) > 0 {
		return &ConflictError{Files: files, Err: err}
	}
	return err
}

// ChangedFiles lists the files branch changes relative to the integration
// branch (the merge base with HEAD), used by the merge queue to detect whether
// two proposals touch disjoint file sets and can be batch-verified together.
func (r *Repo) ChangedFiles(ctx context.Context, branch string) ([]string, error) {
	out, err := git(ctx, r.Dir, "diff", "--name-only", "HEAD..."+branch)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

// ResetHard moves the integration branch back to sha, discarding any changes.
// Used by the merge queue to roll back a merge that failed verification. It goes
// through even when ctx is cancelled: a run stopped while the Gate is at work
// must not leave the merge it was judging behind.
func (r *Repo) ResetHard(ctx context.Context, sha string) error {
	ctx = context.WithoutCancel(ctx)
	_, err := git(ctx, r.Dir, "reset", "--hard", sha)
	return err
}

// Remove tears down a worktree and deletes its branch.
func (r *Repo) Remove(ctx context.Context, w *Worktree) error {
	var err error
	for i := 0; i < 5; i++ {
		_, err = git(ctx, r.Dir, "worktree", "remove", "--force", w.Path)
		if err == nil {
			break
		}
		if strings.Contains(err.Error(), "not a working tree") {
			// Already removed by a previous iteration that partially failed
			err = nil
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	// Best-effort branch delete; "not found" is normal after a merge cleanup.
	// Written as an explicit discard rather than an empty if-branch, which reads
	// as an unfinished thought and is what staticcheck SA9003 flags.
	_, _ = git(ctx, r.Dir, "branch", "-D", w.Branch)
	// Best-effort removal of the now-empty worktree base dir, so a run does not
	// leave behind empty `aoa-worktrees`/`wt` shells. os.Remove only succeeds on an
	// empty dir, so a base still holding sibling worktrees is left untouched.
	_ = os.Remove(filepath.Dir(w.Path))
	return nil
}

// RevParse resolves ref to a commit SHA.
func (r *Repo) RevParse(ctx context.Context, ref string) (string, error) {
	out, err := git(ctx, r.Dir, "rev-parse", "--verify", ref)
	return strings.TrimSpace(out), err
}

// Fetch updates remote's tracking ref for one branch,
// refs/remotes/<remote>/<branch>, and nothing else.
func (r *Repo) Fetch(ctx context.Context, remote, branch string) error {
	_, err := git(ctx, r.Dir, "fetch", remote, "+refs/heads/"+branch+":refs/remotes/"+remote+"/"+branch)
	return err
}

// EnsureBranch creates branch name at start unless it already exists, in
// which case it is left where it is.
func (r *Repo) EnsureBranch(ctx context.Context, name, start string) error {
	if _, err := git(ctx, r.Dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
		return nil
	}
	_, err := git(ctx, r.Dir, "branch", "--no-track", name, start)
	return err
}

// Detach checks out ref's commit with a detached HEAD in the repository's
// working tree, moving no branch, and returns that commit. The merge queue
// then merges onto it, so a Goal branch is written only by UpdateRef.
func (r *Repo) Detach(ctx context.Context, ref string) (tip string, err error) {
	if _, err := git(ctx, r.Dir, "checkout", "--detach", ref); err != nil {
		return "", err
	}
	return r.Head(ctx)
}

// Scrub discards every uncommitted change and every untracked file git does not
// ignore. It is only for a worktree aoa made for itself: whatever a Gate run
// leaves behind there would otherwise block the next merge that touches it.
func (r *Repo) Scrub(ctx context.Context) error {
	if _, err := git(ctx, r.Dir, "reset", "--hard"); err != nil {
		return err
	}
	_, err := git(ctx, r.Dir, "clean", "-fd")
	return err
}

// UpdateRef moves ref to newSHA only if it still points at oldSHA: a
// compare-and-swap, so a ref that moved underneath fails instead of being
// overwritten.
func (r *Repo) UpdateRef(ctx context.Context, ref, newSHA, oldSHA string) error {
	_, err := git(ctx, r.Dir, "update-ref", ref, newSHA, oldSHA)
	return err
}

// Push publishes branch to the branch of the same name on remote. It never
// forces: a remote branch that has diverged is rejected, not overwritten, and
// pushing a branch the remote already has is a no-op.
func (r *Repo) Push(ctx context.Context, remote, branch string) error {
	_, err := git(ctx, r.Dir, "push", remote, "refs/heads/"+branch+":refs/heads/"+branch)
	return err
}

// SanitizeBranch turns an arbitrary id into a safe branch component.
func SanitizeBranch(s string) string {
	return strings.NewReplacer("/", "-", " ", "-", "..", "-").Replace(s)
}
