package routes

import (
	"strings"
	"testing"
)

func TestARouteIsWhatItSays(t *testing.T) {
	a, _ := Read([]byte(table))
	for _, change := range [][2]string{{"claude-opus-5-6", "claude-opus-5-7"}, {`"overage": "off"`, `"overage": "not offered"`}, {"run 1", "run 3"}} {
		b, err := Read([]byte(strings.Replace(table, change[0], change[1], 1)))
		if err != nil || string(a.Content("claude")) == string(b.Content("claude")) || string(a.Content("codex")) != string(b.Content("codex")) {
			t.Error(change, err)
		}
	}
	until := func(day string) Table {
		b, err := Read([]byte(strings.Replace(table, `"harness": "claude-code"`, `"until": "`+day+`T00:00:00Z", "harness": "claude-code"`, 1)))
		if err != nil || b.Accounts["claude-main"].Until == nil {
			t.Fatal(err)
		}
		return b
	}
	if string(until("2027-11-27").Content("claude")) != string(until("2027-11-28").Content("claude")) {
		t.Error("a new token of Claude Code makes another Route")
	}
}
