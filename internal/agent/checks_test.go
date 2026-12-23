package agent

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaudeMayRunTheChecks(t *testing.T) {
	sh := func(line string) []string { return []string{"sh", "-c", line} }
	for _, tc := range []struct {
		name   string
		checks [][]string
		want   []string
	}{
		{"none", nil, nil},
		{"go", [][]string{{"go", "build", "./..."}, {"go", "test", "./..."}}, []string{"Bash(go build:*)", "Bash(go test:*)"}},
		{"compound", [][]string{sh("go build ./... && go test ./... ; go test -race ./...")}, []string{"Bash(go build:*)", "Bash(go test:*)"}},
		{"script of package.json", [][]string{{"npm", "test"}}, []string{"Bash(npm test:*)"}},
		{"through uv", [][]string{{"uv", "run", "pytest", "-q"}}, []string{"Bash(uv run pytest:*)"}},
		{"a python module", [][]string{{"python", "-m", "pytest", "-q"}}, []string{"Bash(python -m pytest:*)"}},
		{"an interpreter is not allowed as such", [][]string{{"bash", "./check.sh"}}, []string{"Bash(bash ./check.sh)"}},
		{"a program of the project", [][]string{{"./gradlew", "test"}}, []string{"Bash(./gradlew test:*)"}},
		{"make", [][]string{{"make"}}, []string{"Bash(make:*)"}},
		{"too clever to take apart", [][]string{sh(`$(cat cmd) && for f in *; do test "$f"; done`)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, claudeAllows(tc.checks))
		})
	}
	args, _, err := claudeSetup(Task{Checks: [][]string{{"make", "test"}}})
	require.NoError(t, err)
	require.Equal(t, []string{"--setting-sources", "project", "--allowedTools", "Bash(make test:*)"}, args)
	require.Contains(t, BuildPrompt(Task{Checks: [][]string{{"go", "vet", "./..."}, sh("make a b")}}), "before you finish: `go vet ./... && make a b`.")
}
