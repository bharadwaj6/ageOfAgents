package pflag

import (
	"strings"
	"testing"
)

func TestAccept(t *testing.T) {
	f := NewFlagSet("t", ContinueOnError)
	f.Int("port", 80, "the port")
	f.Int("size", 7, "the size")
	if err := f.MarkDefaultHidden("port"); err != nil {
		t.Fatal(err)
	}
	if u := f.FlagUsages(); !strings.Contains(u, "the port\n") || !strings.Contains(u, "the size (default 7)\n") {
		t.Errorf("usage:\n%s", u)
	}
	got, want := f.MarkDefaultHidden("nope"), f.MarkHidden("nope")
	if got == nil || got.Error() != want.Error() {
		t.Errorf("error = %v, want %v", got, want)
	}
}
