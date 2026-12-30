package main

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestImportSaysWhatPriflydSaid gives the command each kind of answer, and reads the request.
func TestImportSaysWhatPriflydSaid(t *testing.T) {
	id, valid := "cmd_00000000000000000000000000000001", filepath.Join(fixtures, "valid")
	for _, c := range []struct {
		name, reply    string
		code           int
		stdout, stderr string
	}{
		{"saved", `{"disposition":"RELEASED","published_sequence":7,"generation":2,"package":"pkg_1","producer":"pvb_1","unsaved":["the estimate \u0430"],"notices":["n"]}`, 0,
			"notice: \"n\"\nchecked, not saved: \"the estimate \\u0430\"\nresult: saved command=\"" + id + "\" package=\"pkg_1\" sequence=7 generation=2 producer=\"pvb_1\"\n", ""},
		{"producer unknown", `{"disposition":"RELEASED","package":"pkg_1","unknown_producer":"no evaluation"}`, 0,
			"result: saved command=\"" + id + "\" package=\"pkg_1\" sequence=0 generation=0 producer=unknown, \"no evaluation\"\n", ""},
		{"refused", `{"disposition":"REJECTED","findings":["\u001b[31ma","b"]}`, 1, "finding: \"\\x1b[31ma\"\nfinding: \"b\"\nresult: refused command=\"" + id + "\" (nothing of the plan is saved)\n", ""},
		{"refused at the door", `{"findings":["a"]}`, 1, "finding: \"a\"\nresult: refused command=\"" + id + "\" (nothing of the plan is saved)\n", ""},
		{"unresolved", `{"disposition":"OUTCOME_UNRESOLVED"}`, 3, "", "OUTCOME_UNRESOLVED"},
		{"error", `{"error":"open \u001b[31m: no space"}`, 3, "", "known: \"open \\x1b[31m: no space\"\n"},
		{"an error and an outcome", `{"error":"no room","disposition":"RELEASED"}`, 3, "", "no roomRELEASED"},
		{"silence", ``, 3, "", "no answer: EOF"},
		{"an answer that says nothing", `{}`, 3, "", "no outcome is known"},
	} {
		t.Run(c.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "s")
			l, err := net.Listen("unix", socket)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			got := make(chan importRequest, 1)
			go func() {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				var r importRequest
				json.NewDecoder(conn).Decode(&r)
				got <- r
				conn.Write([]byte(c.reply))
			}()
			var stdout, stderr bytes.Buffer
			code := run([]string{"bundle", "import", "--command", id, socket, valid}, &stdout, &stderr)
			if code != c.code || stdout.String() != c.stdout || !strings.Contains(stderr.String(), c.stderr) || (stderr.Len() > 0) != (code == 3) {
				t.Errorf("exit %d\n%s%s", code, &stdout, &stderr)
			}
			if code == 3 && !strings.Contains(stderr.String(), "prifly bundle import --command \""+id+"\" [") {
				t.Errorf("doesn't say how to ask again: %s", &stderr)
			}
			printableASCII(t, "output", stdout.String()+stderr.String())
			if r := <-got; r.Operation != "bundle.import" || r.Command != id || len(r.Files) < 2 || len(r.Files["artifacts/work-item.json"]) == 0 {
				t.Errorf("asked %q as %q with %d files", r.Operation, r.Command, len(r.Files))
			}
		})
	}
}

// TestImportWithNobodyThere gives each import its own command, and refuses what it can't read.
func TestImportWithNobodyThere(t *testing.T) {
	ids := map[string]bool{}
	for range 2 {
		var stdout, stderr bytes.Buffer
		code := run([]string{"bundle", "import", filepath.Join(t.TempDir(), "s"), filepath.Join(fixtures, "valid")}, &stdout, &stderr)
		id := regexp.MustCompile(`--command "(cmd_[0-9a-f]{32})"`).FindStringSubmatch(stderr.String())
		if code != 3 || stdout.Len() > 0 || id == nil || ids[id[1]] {
			t.Fatalf("exit %d: %s%s", code, &stdout, &stderr)
		}
		ids[id[1]] = true
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"bundle", "import", "s", t.TempDir()}, &stdout, &stderr); code != 1 || stdout.Len() > 0 || !strings.HasPrefix(stderr.String(), "prifly: bundle.json ") {
		t.Errorf("exit %d: %s%s", code, &stdout, &stderr)
	}
}

// TestAskEnds has a door that says nothing, and one whose answer is a byte too long.
func TestAskEnds(t *testing.T) {
	for reply, limit := range map[string]int64{"": 9, `{"error":"no"}`: 13, `{"error":"n"}`: 13} {
		socket := filepath.Join(t.TempDir(), "s")
		l, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			if conn, err := l.Accept(); err == nil {
				conn.Write([]byte(reply)) // and it stays open
			}
		}()
		began := time.Now()
		if r, err := ask(socket, importRequest{}, 200*time.Millisecond, limit); (err == nil) != (r.Error == "n") || time.Since(began) > 10*time.Second {
			t.Errorf("%q: %+v %v after %v", reply, r, err, time.Since(began))
		}
	}
}
