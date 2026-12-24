package humanize

import "testing"

func TestAccept(t *testing.T) {
	for x, want := range map[int]string{0: "0th", 1: "1st", 12: "12th", 1234: "1,234th", -1001: "-1,001st", 1000012: "1,000,012th", 1000022: "1,000,022nd"} {
		if got := OrdinalComma(x); got != want {
			t.Errorf("OrdinalComma(%d) = %q, want %q", x, got, want)
		}
	}
}
