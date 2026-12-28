//go:build linux

package main

import (
	"os"
	"strings"
	"testing"
)

func TestServeRefusesBeforeItListens(t *testing.T) {
	socket := t.TempDir() + "/s"
	for args, want := range map[string]string{
		"": "use serve", "start": "no mode", "attach -launcher 1 a1": "name the launcher's user", "attach a1 id": "name the launcher's user", "attach -launcher 4294967296 a1 id": "out of range", "serve -last 4294967296": "out of range", "serve x": "not a setting", "serve -x": "not defined", "serve -engine e": "not an absolute path",
		"serve -engine /e -host-engine /e -host-herdr /h -host-socket /s -controller 11 -herdr 0 -first 20 -last 29 -socket " + socket: "root",
	} {
		if err := run(strings.Fields(args)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if _, err := os.Lstat(socket); err == nil {
		t.Error("it listens")
	}
}
