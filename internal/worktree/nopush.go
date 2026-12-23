package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// noPushURL is where a push by an agent goes instead. Git has no such transport,
// and names it when it says so.
const noPushURL = "aoa-agents-do-not-push://"

// WriteNoPushConfig writes a git configuration to path with which git cannot push
// to the repository's remotes, however they are named, nor to a URL of another
// machine. It is for GIT_CONFIG_GLOBAL in the environment of an agent: everything
// of the user's own configuration still counts, and fetching works as before.
// Pushing between local directories, as test suites do, works too.
//
// It stops an agent that thinks it should push, not one that is set on it.
func (r *Repo) WriteNoPushConfig(ctx context.Context, path string) error {
	push := []string{"https://", "http://", "ssh://", "git://", "git@"}
	var both []string // remotes with a URL of their own for pushing, to which pushInsteadOf does not apply
	urls, err := r.remoteURLs(ctx, "url")
	if err != nil {
		return err
	}
	pushURLs, err := r.remoteURLs(ctx, "pushurl")
	if err != nil {
		return err
	}
	for name, us := range urls {
		if len(pushURLs[name]) == 0 {
			push = append(push, us...)
		}
	}
	for _, us := range pushURLs {
		both = append(both, us...)
	}
	slices.Sort(push)
	slices.Sort(both)

	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by aoa for the agents it starts.\n[url %q]\n", noPushURL)
	for _, u := range slices.Compact(push) {
		fmt.Fprintf(&b, "\tpushInsteadOf = \"%s\"\n", quote.Replace(u))
	}
	for _, u := range slices.Compact(both) {
		fmt.Fprintf(&b, "\tinsteadOf = \"%s\"\n", quote.Replace(u))
	}
	files, err := globalConfigs()
	if err != nil {
		return err
	}
	b.WriteString("[include]\n")
	for _, f := range files {
		fmt.Fprintf(&b, "\tpath = \"%s\"\n", quote.Replace(filepath.ToSlash(f)))
	}

	// Agents may be reading the one of an earlier run.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp := fmt.Sprintf("%s.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("write the agents' git configuration: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("write the agents' git configuration: %w", err)
	}
	return nil
}

// remoteURLs reads one setting of every remote, by the remote's name.
func (r *Repo) remoteURLs(ctx context.Context, setting string) (map[string][]string, error) {
	out, err := gitStdout(ctx, r.Dir, "config", "-z", "--get-regexp", `^remote\..*\.`+setting+`$`)
	var none *exec.ExitError
	if errors.As(err, &none) && none.ExitCode() == 1 {
		return nil, nil // git's way to say that there are none
	}
	if err != nil {
		return nil, fmt.Errorf("read the remotes: %w", err)
	}
	urls := map[string][]string{}
	for _, entry := range strings.Split(out, "\x00") {
		if key, url, ok := strings.Cut(entry, "\n"); ok && url != "" {
			name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), "."+setting)
			urls[name] = append(urls[name], url)
		}
	}
	return urls, nil
}

// globalConfigs lists the files git reads as the user's own configuration, in
// its order. They need not exist.
func globalConfigs() ([]string, error) {
	if f, ok := os.LookupEnv("GIT_CONFIG_GLOBAL"); ok {
		return []string{f}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find your git configuration: %w", err)
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	return []string{filepath.Join(xdg, "git", "config"), filepath.Join(home, ".gitconfig")}, nil
}
