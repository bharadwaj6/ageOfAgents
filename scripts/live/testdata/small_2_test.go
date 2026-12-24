package humanize

import "testing"

func TestAccept(t *testing.T) {
	if OnOff(true) != "on" || OnOff(false) != "off" {
		t.Error(OnOff(true), OnOff(false))
	}
}
