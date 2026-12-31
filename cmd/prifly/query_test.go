package main

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

// TestQueriesShowWhatIsPublished gives the commands each kind of answer, and reads what they ask.
func TestQueriesShowWhatIsPublished(t *testing.T) {
	const detail = `{"published_sequence":7,"generation":2,"rows":[{"kind":"attention_item","id":"atn_1","revision":3,"state":"OPEN","what":"late \u0430","reason":["r"],"source":"OBSERVATION","urgency":"BLOCKING",` +
		`"scope":[{"kind":"project","id":"prj_1"}],"first_raised_at":"2026-12-29T03:04:05Z","age_seconds":5400,"evidence":[{"digest":"abc"}]}],` +
		`"record":{"state":"OPEN","answer":"NEEDED","owner_action":{"action":{"id":"oac_1"},"digest":"d1","option":"go \u0430"},"parts":{"needed":{"author":{"template":"t1","version":1},"text":"choose \u0430"},"what_happened":{"author":{"producer":"p1"},"facts":"it broke"},"options":{"author":{"sender":{"id":"act_1"}},"offered":[{"option":"go","consequence":"it goes on"}],"recommendation":{"option":"go","reason":"it is safe"}},"cost":{"author":{"sender":{"id":"act_2"}},"options":[{"option":"go","cost":"nothing","undo":"stop it"}]}}},"links":[{"relation":"earlier","total":60,"rows":[{"id":"atn_1","revision":2}]}]}`
	const shown = "\"atn_1\" revision=3 state=\"OPEN\": \"late \\u0430\"\n  source=\"OBSERVATION\" urgency=\"BLOCKING\" since=\"2026-12-29T03:04:05Z\" for=1h30m0s\n  why: \"r\"\n  about: \"project\" \"prj_1\" revision=0\n" +
		"  evidence: \"\" \"abc\" revision=0\n  needed, by \"t1\": \"choose \\u0430\"\n  background: missing\n  what_happened, by \"p1\": \"it broke\"\n  why_it_matters: missing\n  options, by \"act_1\"\n    \"go\": \"it goes on\"\n    recommended: \"go\", because \"it is safe\"\n" +
		"  cost, by \"act_2\"\n    \"go\": \"nothing\"\n      undo: \"stop it\"\n  can be confirmed: \"go \\u0430\", action=\"oac_1\" digest=\"d1\"\n\"earlier\": the last 1 of 60\n  \"atn_1\" revision=2 state=\"\": \"\"\nresult: 1 shown, as published at sequence=7 generation=2\n"
	closed := strings.Replace(detail, `"record":{"state":"OPEN"`, `"record":{"state":"CLOSED"`, 1)
	for _, c := range []struct {
		args, reply, asked string
		code               int
		stdout, stderr     string
	}{
		{"attention show S atn_1", `{"answer":` + detail + `}`, `{"kind":"attention_item","id":"atn_1"}`, 0, shown, ""},
		{"attention show S atn_1", `{"answer":` + closed + `}`, `{"kind":"attention_item","id":"atn_1"}`, 0, strings.Replace(shown, "  can be confirmed: \"go \\u0430\", action=\"oac_1\" digest=\"d1\"\n", "", 1), ""},
		{"attention show S x", `{"answer":{"rows":[],"record":{"state":"OPEN","answer":"NONE","parts":{}}}}`, `{"kind":"attention_item","id":"x"}`, 0,
			"  background: missing\n  what_happened: missing\n  why_it_matters: missing\nresult: 0 shown, as published at sequence=0 generation=0\n", ""},
		{"attention show S x", `{"answer":{"rows":[],"record":{"state":"OPEN","answer":"NEEDED","parts":{}}}}`, `{"kind":"attention_item","id":"x"}`, 0,
			"  needed: missing\n  background: missing\n  what_happened: missing\n  why_it_matters: missing\n  options: missing\n  cost: missing\nresult: 0 shown, as published at sequence=0 generation=0\n", ""},
		{"attention show --json S atn_1", `{"answer":{"rows":[],"next":"é` + "\U0001f600\x7f" + `<"}}`, `{"kind":"attention_item","id":"atn_1"}`, 0, `{"rows":[],"next":"\u00e9\ud83d\ude00\u007f<"}` + "\n", ""},
		{"work list --state READY --after p S", `{"answer":{"published_sequence":1,"generation":2,"rows":[],"next":"n"}}`, `{"kind":"work_item","state":"READY","after":"p"}`, 0,
			"result: 0 shown, as published at sequence=1 generation=2\nThere is more: go on with --after \"n\"\n", ""},
		{"attempt list S", `{"answer":{"rows":[]}}`, `{"kind":"worker_attempt"}`, 0, "result: 0 shown, as published at sequence=0 generation=0\n", ""},
		{"attention list S", `{"answer":{"rows":[]}}`, `{"kind":"attention_item"}`, 0, "result: 0 shown, as published at sequence=0 generation=0\n", ""}, // no parts
		{"work show S x", `{"answer":{"rows":[]}}`, `{"kind":"work_item","id":"x"}`, 0, "result: 0 shown, as published at sequence=0 generation=0\n", ""},
		{"validation list S", `{"refused":"start it again \u0430"}`, `{"kind":"validation_target"}`, 1, "", "prifly: \"start it again \\u0430\"\n"},
		{"work show S x", `{"findings":["user 5 may ask nothing here","b"]}`, `{"kind":"work_item","id":"x"}`, 3, "", "prifly: no answer: \"user 5 may ask nothing here; b\"\n"},
		{"work show S x", `{"error":"it is broken"}`, `{"kind":"work_item","id":"x"}`, 3, "", "prifly: no answer: \"it is broken\"\n"},
		{"work show S x", `{}`, `{"kind":"work_item","id":"x"}`, 3, "", "prifly: no answer: \"unexpected end of JSON input\"\n"},
		{"work list S", ``, `{"kind":"work_item"}`, 3, "", "prifly: no answer: \"no answer: EOF\"\n"},
	} {
		t.Run(c.args, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "s")
			l, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			got := make(chan string, 1)
			go func() {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				var r struct {
					Operation string
					Query     json.RawMessage
				}
				json.NewDecoder(conn).Decode(&r)
				got <- r.Operation + " " + string(r.Query)
				conn.Write([]byte(c.reply))
			}()
			var stdout, stderr bytes.Buffer
			code := run(strings.Fields(strings.Replace(c.args, " S", " "+socket, 1)), &stdout, &stderr)
			if code != c.code || stdout.String() != c.stdout || stderr.String() != c.stderr {
				t.Errorf("exit %d\n%s%s", code, &stdout, &stderr)
			}
			printableASCII(t, "output", stdout.String()+stderr.String())
			if asked := <-got; asked != "query "+c.asked {
				t.Errorf("asked %s", asked)
			}
		})
	}
}

func TestQueriesWithOtherArguments(t *testing.T) {
	for _, args := range []string{"work", "work find s", "work list", "work list s x", "work show s", "work show s x y", "work show --state READY s x", "work show --after p s x", "work list --state s", "work list --all s"} {
		var stdout, stderr bytes.Buffer
		if code := run(strings.Fields(args), &stdout, &stderr); code != 2 || stdout.Len() > 0 || !strings.HasPrefix(stderr.String(), "prifly: want list or show with its arguments (got [\"work\"") {
			t.Errorf("%s: exit %d: %s%s", args, code, &stdout, &stderr)
		}
	}
}
