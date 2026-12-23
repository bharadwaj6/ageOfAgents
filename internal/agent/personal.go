package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// claudeKeeps are the settings of a person's own that still count for a Claude
// Code that aoa started: how it signs in, which model it uses, and what confines
// it. The rest was written for sessions with that person at the keyboard.
var claudeKeeps = []string{
	"apiKeyHelper", "awsAuthRefresh", "awsCredentialExport", "gcpAuthRefresh", "forceLoginMethod", "forceLoginOrgUUID",
	"model", "modelOverrides", "effortLevel",
	"sandbox",
}

// claudeSetup is how Claude Code is started for a task.
func claudeSetup(task Task) (args, env []string, err error) {
	args, env, err = claudePersonal()
	if rules := claudeAllows(task.Checks); err == nil && len(rules) > 0 {
		args = append(append(args, "--allowedTools"), rules...)
	}
	return args, env, err
}

// claudePersonal is how Claude Code is started without the personal
// instructions, hooks, skills, plugins, permissions and memory of whoever runs
// aoa. The project's own all apply. Of the personal settings, claudeKeeps, the
// environment and the permissions that deny something are passed on.
func claudePersonal() (args, env []string, err error) {
	args = []string{"--setting-sources", "project"}
	env = []string{"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}

	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, fmt.Errorf("find your Claude Code settings: %w", err)
		}
		dir = filepath.Join(home, ".claude")
	}
	path := filepath.Join(dir, "settings.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return args, env, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read your Claude Code settings: %w", err)
	}
	var own map[string]json.RawMessage
	var typed struct {
		Env         map[string]string
		Permissions struct{ Deny []string }
	}
	// Going on without them could mean without what the user forbade.
	if err := errors.Join(json.Unmarshal(b, &own), json.Unmarshal(b, &typed)); err != nil {
		return nil, nil, fmt.Errorf("read your Claude Code settings in %s: %w", path, err)
	}
	keep := map[string]any{}
	for _, k := range claudeKeeps {
		if v, ok := own[k]; ok {
			keep[k] = v
		}
	}
	if len(typed.Permissions.Deny) > 0 {
		keep["permissions"] = map[string]any{"deny": typed.Permissions.Deny}
	}
	if len(keep) > 0 {
		s, err := json.Marshal(keep)
		if err != nil {
			return nil, nil, fmt.Errorf("pass on your Claude Code settings: %w", err)
		}
		args = append(args, "--settings", string(s))
	}
	// Through the environment and not the arguments, which every user of the
	// machine can list: this is where keys are.
	vars := make([]string, 0, len(typed.Env)+len(env))
	for k, v := range typed.Env {
		vars = append(vars, k+"="+v)
	}
	return args, append(vars, env...), nil
}
