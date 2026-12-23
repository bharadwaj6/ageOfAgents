package agent

import (
	"slices"
	"strings"
)

// checkLines is the Gate of a task as a person would type it.
func checkLines(checks [][]string) []string {
	var lines []string
	for _, argv := range checks {
		if len(argv) == 3 && argv[0] == "sh" && argv[1] == "-c" {
			lines = append(lines, argv[2])
		} else if len(argv) > 0 {
			lines = append(lines, strings.Join(argv, " "))
		}
	}
	return lines
}

// claudeAllows lets Claude Code run the Gate's commands, which a headless one is
// refused otherwise: it would then have to change code without ever running it.
// They are allowed with other arguments too, so that it can run a single test.
// Nothing is given away by that, as aoa runs the same commands on whatever the
// agent has written.
func claudeAllows(checks [][]string) []string {
	var rules []string
	for _, line := range checkLines(checks) {
		if strings.ContainsAny(line, "$`(){}\n") {
			continue // a script, not a few commands in a row
		}
		// Claude Code looks at each part of a compound command by itself.
		for _, cmd := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune("&|;", r) }) {
			words := strings.Fields(cmd)
			if len(words) == 0 {
				continue
			}
			keep := 1
			for keep < len(words) && !strings.ContainsRune("-./", rune(words[keep][0])) {
				keep++
			}
			if keep+1 < len(words) && words[keep] == "-m" { // python -m pytest
				keep += 2
			}
			rule := "Bash(" + strings.Join(words[:keep], " ") + ":*)"
			if keep == 1 && len(words) > 1 {
				rule = "Bash(" + strings.Join(words, " ") + ")" // an interpreter and its script: only as it is
			}
			if !strings.ContainsAny(strings.Join(words[:keep], ""), "'\"<>") && !slices.Contains(rules, rule) {
				rules = append(rules, rule)
			}
		}
	}
	return rules
}
