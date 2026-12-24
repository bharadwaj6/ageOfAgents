package humanize

import "testing"

func TestAccept(t *testing.T) {
	for s, want := range map[string]int{"112th": 112, "-3rd": -3, "1,234th": 1234, "21st": 21, "0th": 0, "1002nd": 1002} {
		if got, err := ParseOrdinal(s); err != nil || got != want {
			t.Errorf("ParseOrdinal(%q) = %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "st", "2st", "11st", "12", "abc", "1.5th", "3 rd"} {
		if got, err := ParseOrdinal(s); err == nil {
			t.Errorf("ParseOrdinal(%q) = %d, want an error", s, got)
		}
	}
}
