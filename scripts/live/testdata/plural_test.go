package english

import "testing"

func TestAccept(t *testing.T) {
	for in, want := range map[string]string{"branch": "branches", "inch": "inches", "bench": "benches", "stomach": "stomachs", "box": "boxes", "word": "words"} {
		if got := PluralWord(2, in, ""); got != want {
			t.Errorf("PluralWord(2, %q) = %q, want %q", in, got, want)
		}
	}
	if got := Plural(2, "branch", ""); got != "2 branches" {
		t.Errorf("Plural = %q", got)
	}
}
