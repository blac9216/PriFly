package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestWhatTheOwnerSaysIsSent answers as the door. internal/admission's tests run the
// commands against the real one.
func TestWhatTheOwnerSaysIsSent(t *testing.T) {
	const saved = `{"disposition":"RELEASED"}`
	for _, c := range []struct {
		name, args, input, reply string
		code                     int
		asked, want              string
	}{
		{"not clear", "not-clear S a 2 what?", "", saved, 0, `"attention.not_clear" {"item":"a","reply":"what?","revision":2}`, "\"\n"},
		{"end", "end S a 2 over", "", saved, 0, `"attention.end" {"item":"a","reply":"over","revision":2}`, "\"\n"},
		{"reword", "reword S a 3", `{"needed":{"text":"t"}}`, saved, 0, `"attention.reword" {"item":"a","parts":{"needed":{"text":"t"}},"revision":3}`, "\"\n"},
		{"observe", "observe S", ` {"condition":"c"}`, saved, 0, `"attention.observe" {"condition":"c"}`, "\"\n"},
		{"no outcome", "end S a 2 over", "", `{"disposition":"OUTCOME_UNRESOLVED"}`, 3, `"attention.end" {"item":"a","reply":"over","revision":2}`, "prifly: no outcome is known: \"OUTCOME_UNRESOLVED\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n"},
		{"no revision", "reword S a x", "{}", "", 2, "", usage},
		{"no decimal revision", "reword S a 0x2", "{}", "", 2, "", usage},
		{"no JSON", "observe S", "{", "", 2, "", "prifly: want the parts as one JSON object on standard input\n"},
		{"no object", "reword S a 3", " []", "", 2, "", "prifly: want the parts as one JSON object on standard input\n"},
		{"too few", "end S", "", "", 2, "", usage},
		{"another command", "close S", "", "", 2, "", usage},
	} {
		t.Run(c.name, func(t *testing.T) {
			socket, got := answers(t, c.reply)
			args := strings.Fields(c.args)
			args[1] = socket
			var out bytes.Buffer
			if code := runQuestion(args, strings.NewReader(c.input), &out, &out); code != c.code || !strings.HasSuffix(out.String(), c.want) {
				t.Errorf("exit %d: %q", code, &out)
			}
			printableASCII(t, "output", out.String())
			if c.asked == "" {
				if len(got) > 0 {
					t.Error("asked though the arguments are wrong")
				}
				return
			}
			r := <-got
			asked, _ := json.Marshal(r.Question)
			if s := `"` + r.Operation + `" ` + string(asked); s != c.asked || r.Command == "" {
				t.Errorf("%s as %q", s, r.Command)
			}
		})
	}
}
