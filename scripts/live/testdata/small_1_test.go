package humanize

import "testing"

func TestAccept(t *testing.T) {
	if YesNo(true) != "yes" || YesNo(false) != "no" {
		t.Error(YesNo(true), YesNo(false))
	}
}
