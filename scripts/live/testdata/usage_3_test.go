package pflag

import (
	"strings"
	"testing"
)

func TestAccept(t *testing.T) {
	f := NewFlagSet("t", ContinueOnError)
	f.String("a", "json", "one")
	f.String("b", "two words", "two")
	f.String("c", `a"b`, "three")
	f.String("d", "", "four")
	u := f.FlagUsages()
	for _, want := range []string{"one (default json)\n", "two (default \"two words\")\n", "three (default \"a\\\"b\")\n", "four\n"} {
		if !strings.Contains(u, want) {
			t.Errorf("no %q in\n%s", want, u)
		}
	}
}
