//go:build linux

package main

import (
	"io"
	"strings"
	"testing"
)

func TestWhoLooksUpCode(t *testing.T) {
	t.Setenv("PATH", "") // there are no tools, so only the choice counts
	at := " code " + t.TempDir() + " " + t.TempDir()
	for args, want := range map[string]int{at: usage, "-writes -candidate c" + at: usage, "-writes code D": usage, "-writes" + at: failed, "-candidate c" + at: failed} {
		var says strings.Builder
		if code := run(strings.Fields(args), io.Discard, &says); code != want || (want == failed) != strings.Contains(says.String(), "isn't the admitted tool") {
			t.Error(args, code, &says)
		}
	}
}
