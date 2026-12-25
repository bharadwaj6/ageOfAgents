package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
}

func TestInitRepoHasMainCommit(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	repo, err := InitRepo(ctx, filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	head, err := repo.Head(ctx)
	if err != nil || head == "" {
		t.Fatalf("Head: %q err=%v", head, err)
	}
}

func TestWorktreeCommitAndMergeIntoMain(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	base := t.TempDir()
	repo, err := InitRepo(ctx, filepath.Join(base, "repo"))
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}

	wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt", "t1"), "aoa/t1")
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}

	// Agent writes a file in its isolated worktree.
	if err := os.WriteFile(filepath.Join(wt.Path, "feature.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	sha, changed, err := wt.Commit(ctx, "feat: add feature")
	if err != nil || !changed || sha == "" {
		t.Fatalf("Commit: sha=%q changed=%v err=%v", sha, changed, err)
	}

	// The change must not be on main until merged.
	if _, err := os.Stat(filepath.Join(repo.Dir, "feature.txt")); !os.IsNotExist(err) {
		t.Error("file should not be on main before merge")
	}

	mergeSHA, err := repo.Merge(ctx, "aoa/t1", "t1")
	if err != nil || mergeSHA == "" {
		t.Fatalf("Merge: sha=%q err=%v", mergeSHA, err)
	}
	if _, err := os.Stat(filepath.Join(repo.Dir, "feature.txt")); err != nil {
		t.Errorf("file should be on main after merge: %v", err)
	}
}

func TestCommitNoChangesReportsUnchanged(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	base := t.TempDir()
	repo, _ := InitRepo(ctx, filepath.Join(base, "repo"))
	wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt", "t2"), "aoa/t2")
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	_, changed, err := wt.Commit(ctx, "noop")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if changed {
		t.Error("expected changed=false when nothing was modified")
	}
}

func TestRemoveWorktree(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	base := t.TempDir()
	repo, _ := InitRepo(ctx, filepath.Join(base, "repo"))
	wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt", "t3"), "aoa/t3")
	if err != nil {
		t.Fatalf("AddWorktree: %v", err)
	}
	if err := repo.Remove(ctx, wt); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Error("worktree dir should be gone")
	}
	// The now-empty base dir should be cleaned up too, not left as an empty shell.
	if _, err := os.Stat(filepath.Dir(wt.Path)); !os.IsNotExist(err) {
		t.Error("empty worktree base dir should be removed")
	}
}

func TestSanitizeBranch(t *testing.T) {
	if got := SanitizeBranch("aoa/t 1"); got != "aoa-t-1" {
		t.Errorf("SanitizeBranch = %q", got)
	}
}

// A repo aoa creates must not inherit the user's global git hooks. Their
// post-commit hooks fork background work that races teardown, and a failing
// pre-commit hook would reject every agent commit — surfacing only as the
// useless "agent produced no changes".
func TestInitRepoIgnoresTheGlobalGitTemplate(t *testing.T) {
	requireGit(t)
	ctx := context.Background()

	// A template that would install a hook into any repo git initialises.
	tmpl := filepath.Join(t.TempDir(), "template")
	if err := os.MkdirAll(filepath.Join(tmpl, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(tmpl, "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_TEMPLATE_DIR", tmpl)

	// InitRepo commits as part of its work: with the hook inherited, that fails.
	repo, err := InitRepo(ctx, filepath.Join(t.TempDir(), "repo"))
	if err != nil {
		t.Fatalf("InitRepo inherited the global template's pre-commit hook: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Error("a repo aoa creates should start with no inherited hooks")
	}
}

// cloneOfBare makes a bare origin and a clone of it with one commit on main
// pushed, the shape pull-request delivery works against (ADR 016).
func cloneOfBare(t *testing.T) (origin string, repo *Repo) {
	t.Helper()
	requireGit(t)
	ctx := context.Background()
	base := t.TempDir()
	origin = filepath.Join(base, "origin.git")
	if _, err := git(ctx, "", "init", "--bare", "--template=", "-b", DefaultBranch, origin); err != nil {
		t.Fatalf("init bare: %v", err)
	}
	repo, err := InitRepo(ctx, filepath.Join(base, "repo"))
	if err != nil {
		t.Fatalf("InitRepo: %v", err)
	}
	if _, err := git(ctx, repo.Dir, "remote", "add", "origin", origin); err != nil {
		t.Fatalf("remote add: %v", err)
	}
	if err := repo.Push(ctx, "origin", DefaultBranch); err != nil {
		t.Fatalf("push main: %v", err)
	}
	return origin, repo
}

// revParse resolves ref in dir, failing the test when it does not exist.
func revParse(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := git(context.Background(), dir, "rev-parse", "--verify", ref)
	if err != nil {
		t.Fatalf("rev-parse %s: %v", ref, err)
	}
	return strings.TrimSpace(out)
}

// commitOn adds a commit touching name on branch in a throwaway worktree cut
// from base, and returns it.
func commitOn(t *testing.T, repo *Repo, branch, base, name string) string {
	t.Helper()
	ctx := context.Background()
	wt, err := repo.AddWorktreeFrom(ctx, filepath.Join(t.TempDir(), "wt"), branch, base)
	if err != nil {
		t.Fatalf("AddWorktreeFrom: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, name), []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sha, _, err := wt.Commit(ctx, "feat: "+name)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if _, err := git(ctx, repo.Dir, "worktree", "remove", "--force", wt.Path); err != nil {
		t.Fatalf("worktree remove: %v", err)
	}
	return sha
}

func TestDeliveryGitPrimitives(t *testing.T) {
	ctx := context.Background()
	origin, repo := cloneOfBare(t)
	mainSHA := revParse(t, origin, "refs/heads/main")

	// Fetch creates the remote-tracking ref for just that branch.
	require.NoError(t, repo.Fetch(ctx, "origin", "main"))
	require.Equal(t, mainSHA, revParse(t, repo.Dir, "refs/remotes/origin/main"))

	// EnsureBranch cuts the branch once and leaves it alone after that.
	require.NoError(t, repo.EnsureBranch(ctx, "aoa/g1", "refs/remotes/origin/main"))
	require.Equal(t, mainSHA, revParse(t, repo.Dir, "refs/heads/aoa/g1"))
	work := commitOn(t, repo, "aoa/g1-t1", "refs/heads/aoa/g1", "a.txt")
	require.NoError(t, repo.UpdateRef(ctx, "refs/heads/aoa/g1", work, mainSHA))
	require.NoError(t, repo.EnsureBranch(ctx, "aoa/g1", "refs/remotes/origin/main"))
	require.Equal(t, work, revParse(t, repo.Dir, "refs/heads/aoa/g1"), "EnsureBranch must not reset an existing branch")

	// UpdateRef is a compare-and-swap: a stale old value moves nothing.
	require.Error(t, repo.UpdateRef(ctx, "refs/heads/aoa/g1", mainSHA, mainSHA))
	require.Equal(t, work, revParse(t, repo.Dir, "refs/heads/aoa/g1"))

	// Detach checks the branch's commit out without moving any branch.
	tip, err := repo.Detach(ctx, "refs/heads/aoa/g1")
	require.NoError(t, err)
	require.Equal(t, work, tip)
	head, err := repo.CurrentBranch(ctx)
	require.NoError(t, err)
	require.Equal(t, "HEAD", head, "detached")
	require.Equal(t, mainSHA, revParse(t, repo.Dir, "refs/heads/main"))

	// Push publishes the branch; pushing it again is a no-op.
	require.NoError(t, repo.Push(ctx, "origin", "aoa/g1"))
	require.NoError(t, repo.Push(ctx, "origin", "aoa/g1"))
	require.Equal(t, work, revParse(t, origin, "refs/heads/aoa/g1"))
	require.Equal(t, mainSHA, revParse(t, origin, "refs/heads/main"), "origin main untouched")

	// A remote branch that diverged is refused, never overwritten.
	foreign := commitOn(t, repo, "foreign", "refs/heads/main", "b.txt")
	_, err = git(ctx, repo.Dir, "push", "origin", foreign+":refs/heads/aoa/g2")
	require.NoError(t, err)
	require.NoError(t, repo.EnsureBranch(ctx, "aoa/g2", "refs/heads/aoa/g1"))
	err = repo.Push(ctx, "origin", "aoa/g2")
	require.ErrorContains(t, err, "rejected")
	require.Equal(t, foreign, revParse(t, origin, "refs/heads/aoa/g2"))
}

// GitDir names the working tree a Scheduler writes, which is what the
// one-Scheduler-per-repository lock is taken on (#131): a repository reached by
// two different paths — a symlink, a relative spelling — must resolve to one
// place, and a linked worktree must not resolve to its parent's.
func TestGitDirIdentifiesTheWorkingTree(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	base := t.TempDir()
	repo, err := InitRepo(ctx, filepath.Join(base, "repo"))
	require.NoError(t, err)

	dir, err := repo.GitDir(ctx)
	require.NoError(t, err)
	real, err := filepath.EvalSymlinks(filepath.Join(repo.Dir, ".git"))
	require.NoError(t, err)
	require.Equal(t, real, dir)

	link := filepath.Join(base, "link")
	if err := os.Symlink(repo.Dir, link); err != nil {
		// Unprivileged Windows cannot create one; the rest of the test still holds.
		t.Logf("skipping the symlink case: %v", err)
	} else {
		viaLink, err := OpenRepo(link).GitDir(ctx)
		require.NoError(t, err)
		require.Equal(t, dir, viaLink, "the same repository reached through a symlink")
	}

	wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt"), "aoa/t1")
	require.NoError(t, err)
	linked, err := OpenRepo(wt.Path).GitDir(ctx)
	require.NoError(t, err)
	require.NotEqual(t, dir, linked, "a linked worktree is a working tree of its own")
}

// Git reads the entries of all worktrees for many commands, and gives up on one
// that another process is just writing. That passes in a moment, so it must not
// fail the command: it would cost a task an attempt.
func TestGitWaitsForAWorktreeBeingCreated(t *testing.T) {
	requireGit(t)
	ctx := context.Background()
	repo, err := InitRepo(ctx, filepath.Join(t.TempDir(), "repo"))
	require.NoError(t, err)
	half := filepath.Join(repo.Dir, ".git", "worktrees", "half")
	halfWritten := func() {
		require.NoError(t, os.MkdirAll(half, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(half, "gitdir"), []byte(filepath.Join(t.TempDir(), ".git")+"\n"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(half, "commondir"), nil, 0o644))
	}

	halfWritten()
	_, err = repo.AddWorktree(ctx, filepath.Join(t.TempDir(), "never"), "aoa/never")
	require.ErrorContains(t, err, "commondir", "an entry that stays broken is still reported")

	finish := time.AfterFunc(60*time.Millisecond, func() { _ = os.RemoveAll(half) })
	defer finish.Stop()
	wt, err := repo.AddWorktree(ctx, filepath.Join(t.TempDir(), "wt"), "aoa/wt")
	require.NoError(t, err)
	require.NoError(t, repo.Remove(ctx, wt))

	halfWritten()
	finish.Reset(60 * time.Millisecond)
	_, err = ListWorktrees(ctx, repo.Dir)
	require.NoError(t, err)
}

// Many projects have a hook that refuses a commit message it does not like. A
// merge has to get past the usual ones, and past none by going around it.
func TestMergePassesTheProjectsCommitRules(t *testing.T) {
	requireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("the hooks in this test are shell scripts")
	}
	const typed = `^(feat|fix|docs|refactor|test|build|ci|chore)(\([a-z]+\))?: `
	rule := func(pattern string) string {
		return "grep -qE '" + pattern + "' \"$1\" || { echo 'the rule says no'; exit 1; }\n"
	}
	for _, tc := range []struct {
		name, hook, script string
		subject            string // empty: the merge is refused
	}{
		{"no rule", "", "", "Merge branch 't1'"},
		{"a type, or a merge", "commit-msg", rule("^Merge branch |" + typed), "Merge branch 't1'"},
		{"a type, always", "commit-msg", rule(typed), "chore: merge t1"},
		{"a ticket number, or a merge", "commit-msg", rule("^(Merge |PROJ-[0-9]+)"), "Merge branch 't1'"},
		{"something aoa cannot know", "commit-msg", rule("^PROJ-[0-9]+"), ""},
		{"a check of the merge itself", "pre-merge-commit", "echo 'the rule says no'; exit 1\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			base := t.TempDir()
			repo, err := InitRepo(ctx, filepath.Join(base, "repo"))
			require.NoError(t, err)
			wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt"), "aoa/t1")
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(wt.Path, "feature.txt"), []byte("hello\n"), 0o644))
			_, _, err = wt.Commit(ctx, "feat: add feature")
			require.NoError(t, err)
			before, err := repo.Head(ctx)
			require.NoError(t, err)
			if tc.hook != "" {
				hooks := filepath.Join(repo.Dir, ".git", "hooks")
				require.NoError(t, os.MkdirAll(hooks, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(hooks, tc.hook), []byte("#!/bin/sh\n"+tc.script), 0o755))
			}

			sha, err := repo.Merge(ctx, "aoa/t1", "t1")

			head, herr := repo.Head(ctx)
			require.NoError(t, herr)
			if tc.subject == "" {
				require.ErrorContains(t, err, "the rule says no")
				require.Equal(t, before, head, "nothing is merged")
				return
			}
			require.NoError(t, err)
			require.Equal(t, head, sha)
			subject, err := repo.Subject(ctx, "HEAD")
			require.NoError(t, err)
			require.Equal(t, tc.subject, subject)
			parents, err := git(ctx, repo.Dir, "rev-list", "--parents", "-n1", "HEAD")
			require.NoError(t, err)
			require.Len(t, strings.Fields(parents), 3, "it is a merge of two commits")
		})
	}
}

// Whether another attempt can help depends on what a hook refused: the changes,
// which an agent can put right, or the message, which it did not write.
func TestCommitTellsARefusedMessageFromRefusedChanges(t *testing.T) {
	requireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("the hooks in this test are shell scripts")
	}
	for _, tc := range []struct {
		hook    string
		message bool
	}{
		{"pre-commit", false},
		{"prepare-commit-msg", true},
		{"commit-msg", true},
	} {
		t.Run(tc.hook, func(t *testing.T) {
			ctx := context.Background()
			base := t.TempDir()
			repo, err := InitRepo(ctx, filepath.Join(base, "repo"))
			require.NoError(t, err)
			wt, err := repo.AddWorktree(ctx, filepath.Join(base, "wt"), "aoa/t1")
			require.NoError(t, err)
			// A commit that went through, as an agent may make one, leaves its message.
			require.NoError(t, os.WriteFile(filepath.Join(wt.Path, "one.txt"), []byte("1\n"), 0o644))
			_, _, err = wt.Commit(ctx, "feat: one")
			require.NoError(t, err)
			hooks := filepath.Join(repo.Dir, ".git", "hooks")
			require.NoError(t, os.MkdirAll(hooks, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(hooks, tc.hook), []byte("#!/bin/sh\necho 'the rule says no'\nexit 1\n"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(wt.Path, "two.txt"), []byte("2\n"), 0o644))

			_, changed, err := wt.Commit(ctx, "two")

			var refused *CommitError
			require.ErrorAs(t, err, &refused)
			require.False(t, changed)
			require.Equal(t, tc.message, refused.Message)
			require.Equal(t, "the rule says no", refused.Output)
		})
	}
}
