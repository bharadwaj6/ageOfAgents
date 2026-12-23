package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bharadwaj6/ageOfAgents/internal/agent"
)

// noGate is the lang detectGate reports for a repository it knows no test
// command for.
const noGate = "none — set `verify` in aoa.toml manually"

// makeTestTarget finds a Makefile target that runs a project's tests.
var makeTestTarget = regexp.MustCompile(`(?m)^(test|check)[ \t]*:([^=]|$)`)

// detectGate sniffs a repository for the command that tests it. The user can
// always name another (`verify` in aoa.toml, `aoa do --check`); provisioning the
// test environment is the caller's job (ADR 009). It returns nil when it
// recognises nothing, and also when the project plainly has no tests to run: a
// command that can only fail would reject every change for a reason that has
// nothing to do with the change.
func detectGate(repoDir string) (gate [][]string, lang string) {
	has := func(names ...string) bool {
		for _, name := range names {
			if _, err := os.Stat(filepath.Join(repoDir, name)); err == nil {
				return true
			}
		}
		return false
	}
	switch {
	case has("go.mod"):
		return [][]string{{"go", "build", "./..."}, {"go", "test", "./..."}}, "go"
	case has("Cargo.toml"):
		return [][]string{{"cargo", "test"}}, "rust"
	}
	if has("package.json") {
		if gate := nodeGate(repoDir, has); gate != nil {
			return gate, "node"
		}
	}
	if has("pyproject.toml", "setup.py", "setup.cfg", "pytest.ini", "tox.ini") {
		return pythonGate(repoDir, has), "python"
	}
	for _, name := range []string{"Makefile", "makefile", "GNUmakefile"} {
		src, err := os.ReadFile(filepath.Join(repoDir, name))
		if err != nil {
			continue
		}
		if m := makeTestTarget.FindAllStringSubmatch(string(src), -1); m != nil {
			target := m[0][1]
			for _, t := range m {
				if t[1] == "test" {
					target = "test"
				}
			}
			return [][]string{{"make", target}}, "make"
		}
	}
	return nil, noGate
}

// nodeGate runs package.json's test script with the package manager whose lock
// file is there, or returns nil when there is no such script (or it is the one
// `npm init` writes, which only ever fails).
//
// In a monorepo the packages find each other through links in node_modules, and
// the ones installed in the user's checkout point at the user's checkout. Tests
// would then pass or fail on that code rather than the change, so a monorepo is
// installed where it is tested.
func nodeGate(repoDir string, has func(...string) bool) [][]string {
	raw, err := os.ReadFile(filepath.Join(repoDir, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts    map[string]string `json:"scripts"`
		Workspaces json.RawMessage   `json:"workspaces"`
	}
	if json.Unmarshal(raw, &pkg) != nil {
		return nil
	}
	script := pkg.Scripts["test"]
	if script == "" || strings.Contains(script, "no test specified") {
		return nil
	}
	install, test := []string{"npm", "ci"}, []string{"npm", "test"}
	switch {
	case has("pnpm-lock.yaml"):
		install, test = []string{"pnpm", "install", "--frozen-lockfile"}, []string{"pnpm", "test"}
	case has("yarn.lock"):
		install, test = []string{"yarn", "install"}, []string{"yarn", "test"}
	case has("bun.lock", "bun.lockb"):
		install, test = []string{"bun", "install", "--frozen-lockfile"}, []string{"bun", "run", "test"}
	case !has("package-lock.json"):
		install = []string{"npm", "install", "--no-package-lock"}
	}
	if len(pkg.Workspaces) > 0 || has("pnpm-workspace.yaml") {
		return [][]string{install, test}
	}
	return [][]string{test}
}

// pythonGate runs pytest. A uv project gets its own environment wherever it is
// tested. A plain virtual environment is not in version control, so the one in
// the checkout is used by its absolute path; the code under test is put first on
// PYTHONPATH, because an editable install in that environment would otherwise
// import the checkout's code instead of the change.
func pythonGate(repoDir string, has func(...string) bool) [][]string {
	if has("uv.lock") {
		return [][]string{{"uv", "run", "pytest"}}
	}
	if runtime.GOOS != "windows" {
		for _, venv := range []string{".venv", "venv"} {
			if py := filepath.Join(venv, "bin", "python"); has(py) {
				return [][]string{{"env", "PYTHONPATH=src:.", filepath.Join(repoDir, py), "-m", "pytest"}}
			}
		}
	}
	python := "python"
	if _, err := exec.LookPath(python); err != nil {
		if _, err := exec.LookPath("python3"); err == nil {
			python = "python3" // macOS and Debian ship no plain "python"
		}
	}
	return [][]string{{python, "-m", "pytest"}}
}

// loginTimeout bounds one harness's own "am I signed in?" command.
const loginTimeout = 15 * time.Second

// harnessLogin reports whether a preset's CLI is installed and signed in. known
// is false for a harness with no command that answers without a model call.
func harnessLogin(name string) (installed, signedIn, known bool) {
	bin, ok := agent.CLIPresetBin(name)
	if !ok {
		return false, false, false
	}
	if _, err := exec.LookPath(bin); err != nil {
		return false, false, false
	}
	argv := agent.CLIPresetLogin(name)
	if len(argv) == 0 {
		return true, false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginTimeout)
	defer cancel()
	return true, exec.CommandContext(ctx, bin, argv...).Run() == nil, true
}

// detectAgents returns the harnesses `aoa do` can use on this machine without
// being told, in the order it prefers them, and those it found installed but
// signed out. It asks each harness itself, which costs nothing.
func detectAgents() (ready, signedOut []string) {
	names := agent.CLIAutoDetected()
	type answer struct{ installed, signedIn bool }
	answers := make([]answer, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i].installed, answers[i].signedIn, _ = harnessLogin(name)
		}()
	}
	wg.Wait()
	for i, name := range names {
		switch {
		case answers[i].signedIn:
			ready = append(ready, name)
		case answers[i].installed:
			signedOut = append(signedOut, name)
		}
	}
	return ready, signedOut
}
