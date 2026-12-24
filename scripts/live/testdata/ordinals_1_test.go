package humanize

import "testing"

func TestAccept(t *testing.T) {
	for _, s := range []string{"1,2,3", "12,34", ",123", "1234,567", "1,000,", "-,123", "1,0000"} {
		if got, err := ParseComma(s); err == nil {
			t.Errorf("ParseComma(%q) = %d, want an error", s, got)
		}
		if got, err := ParseCommaf(s); err == nil {
			t.Errorf("ParseCommaf(%q) = %v, want an error", s, got)
		}
	}
	for s, want := range map[string]int64{"1000": 1000, "1,000": 1000, "-12,345,678": -12345678, "0": 0} {
		if got, err := ParseComma(s); err != nil || got != want {
			t.Errorf("ParseComma(%q) = %d, %v", s, got, err)
		}
	}
	for s, want := range map[string]float64{"1234.5": 1234.5, "-1,234.5678": -1234.5678, "834,142.32": 834142.32} {
		if got, err := ParseCommaf(s); err != nil || got != want {
			t.Errorf("ParseCommaf(%q) = %v, %v", s, got, err)
		}
	}
}
