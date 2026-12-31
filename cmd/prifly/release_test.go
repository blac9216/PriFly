package main

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
)

// TestReleaseShowsOnlyWhatCanBeShown answers as a door that is broken or lies. internal/admission's tests run
// the command against the real one.
func TestReleaseShowsOnlyWhatCanBeShown(t *testing.T) {
	const asked = `{"disposition":"RELEASED","action":"a","text":"T","digest":"d","phrase":"release it"}`
	for _, c := range []struct {
		name, typed string
		replies     []string
		code        int
		want        string
	}{
		{"released", " release it \n", []string{asked, `{"disposition":"RELEASED","release":"\u0430"}`}, 0, "T\nTo release exactly this, type: release it\nresult: released \"\\u0430\"\n"},
		{"nothing typed", "", []string{asked}, 1, "T\nTo release exactly this, type: release it\nresult: not confirmed, so nothing is released\n"},
		{"text that hides something", "release it\n", []string{`{"disposition":"RELEASED","text":"\u202e","phrase":"release it"}`}, 1, "prifly: what priflyd shows can't be shown safely, so nothing is released\n"},
		{"text that moves the cursor", "release it\n", []string{`{"disposition":"RELEASED","text":"\u0008","phrase":"release it"}`}, 1, "prifly: what priflyd shows can't be shown safely, so nothing is released\n"},
		{"in capitals", "RELEASE IT\n", []string{asked}, 1, "result: not confirmed, so nothing is released\n"},
		{"text that deletes", "release it\n", []string{`{"disposition":"RELEASED","text":"\u007f","phrase":"release it"}`}, 1, "so nothing is released\n"},
		{"no words to type", "\n", []string{`{"disposition":"RELEASED","text":"T"}`}, 1, "result: not confirmed, so nothing is released\n"},
		{"other words", "release\n", []string{asked}, 1, "result: not confirmed, so nothing is released\n"},
		{"a phrase that hides something", "\u0430\n", []string{`{"disposition":"RELEASED","text":"T","phrase":"\u0430"}`}, 1, "prifly: what priflyd shows can't be shown safely, so nothing is released\n"},
		{"refused", "", []string{`{"refused":"\u0430","next":"\u0431"}`}, 1, "prifly: refused: \"\\u0430\"\nWhat helps: \"\\u0431\"\n"},
		{"refused, and saved nothing it knows of", "", []string{`{"refused":"r","disposition":"OUTCOME_UNRESOLVED"}`}, 3, "prifly: no outcome is known: \"OUTCOME_UNRESOLVED\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n"},
		{"no outcome", "release it\n", []string{asked, `{"disposition":"OUTCOME_UNRESOLVED"}`}, 3, "prifly: no outcome is known: \"OUTCOME_UNRESOLVED\"\n\"prifly release list\" shows whether it is released. Asking again can't release it twice.\n"},
		{"refused with an error", "", []string{`{"refused":"r","error":"e"}`}, 3, "prifly: no outcome is known: \"e\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n"},
		{"a refusal that can't be read whole", "", []string{`{"refused":"r","releases":1}`}, 3, "Open bool }\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n"},
		{"an error", "", []string{`{"error":"\u0430"}`}, 3, "prifly: no outcome is known: \"\\u0430\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			socket, got := answers(t, c.replies...)
			var out bytes.Buffer
			code := runRelease([]string{socket, "pkg", "EXECUTION", "10", "900"}, strings.NewReader(c.typed), &out, &out)
			if code != c.code || !strings.HasSuffix(out.String(), c.want) {
				t.Errorf("exit %d: %q", code, &out)
			}
			printableASCII(t, "output", out.String())
			if r := <-got; r.Operation != "release.ask" || *r.Ask != (releaseAsk{"pkg", "EXECUTION", releaseBudget{10, 900}, ""}) {
				t.Errorf("asked %+v", r)
			}
			if len(c.replies) == 2 {
				if r := <-got; r.Operation != "release.confirm" || r.Action != "a" || r.Digest != "d" || r.Typed != "release it" {
					t.Errorf("confirmed %+v", r)
				}
			}
		})
	}
}

// An error isn't an empty list, and neither is an answer without one, as the socket for imports gives it.
func TestNoListIsKnown(t *testing.T) {
	for _, c := range [][3]string{{"list", `{"error":"no database"}`, "no database"}, {"list", `{"findings":["unknown operation"]}`, ""}, {"confirm", `{"error":"no database"}`, "no database"}} {
		var out bytes.Buffer
		if code := runRelease([]string{c[0], door(t, func(conn *net.UnixConn) { conn.Write([]byte(c[1])) }), "i"}, nil, &out, &out); code != 3 || out.String() != "prifly: no outcome is known: \""+c[2]+"\"\nNothing is released by this, and asking again at the owner's socket does no harm.\n" {
			t.Errorf("exit %d: %s", code, &out)
		}
	}
}

// answers is a door that gives these replies, one for each connection, and passes on what it was asked.
func answers(t *testing.T, replies ...string) (socket string, got chan releaseRequest) {
	got = make(chan releaseRequest, 2)
	return door(t, func(conn *net.UnixConn) {
		defer conn.Close()
		var r releaseRequest
		json.NewDecoder(conn).Decode(&r)
		got <- r
		conn.Write([]byte(replies[0]))
		replies = replies[1:]
	}), got
}
