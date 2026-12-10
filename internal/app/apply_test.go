package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestAskYes(t *testing.T) {
	for in, want := range map[string]bool{"y\n": true, " YES \n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		var out bytes.Buffer
		if got := askYes(strings.NewReader(in), &out, "Sent? "); got != want {
			t.Errorf("askYes(%q) = %v, want %v", in, got, want)
		}
		if out.String() != "Sent? " {
			t.Errorf("prompt %q", out.String())
		}
	}
}
