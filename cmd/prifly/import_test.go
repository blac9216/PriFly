package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// door is a socket at which serve gets each connection.
func door(t *testing.T, serve func(*net.UnixConn)) (socket string) {
	socket = filepath.Join(t.TempDir(), "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for conn, err := l.AcceptUnix(); err == nil; conn, err = l.AcceptUnix() {
			t.Cleanup(func() { conn.Close() }) // until then it stays open
			serve(conn)
		}
	}()
	return socket
}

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
		{"unresolved and faulty", `{"disposition":"OUTCOME_UNRESOLVED","findings":["a"]}`, 3, "", "OUTCOME_UNRESOLVED"},
		{"error", `{"error":"open \u001b[31m: no space"}`, 3, "", "known: \"open \\x1b[31m: no space\"\n"},
		{"an error and an outcome", `{"error":"no room","disposition":"RELEASED"}`, 3, "", "no roomRELEASED"},
		{"silence", ``, 3, "", "no answer: EOF"},
		{"an answer that says nothing", `{}`, 3, "", "no outcome is known"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := make(chan importRequest, 1)
			socket := door(t, func(conn *net.UnixConn) {
				defer conn.Close()
				var r importRequest
				json.NewDecoder(conn).Decode(&r)
				got <- r
				conn.Write([]byte(c.reply))
			})
			var stdout, stderr bytes.Buffer
			code := run([]string{"bundle", "import", "--command", id, socket, valid}, &stdout, &stderr)
			if code != c.code || stdout.String() != c.stdout || !strings.Contains(stderr.String(), c.stderr) || (stderr.Len() > 0) != (code == 3) {
				t.Errorf("exit %d\n%s%s", code, &stdout, &stderr)
			}
			if code == 3 && !strings.Contains(stderr.String(), "To ask again: prifly bundle import --command '"+id+"' '"+socket+"' '"+valid+"'\n") {
				t.Errorf("doesn't say how to ask again: %s", &stderr)
			}
			printableASCII(t, "output", stdout.String()+stderr.String())
			if r := <-got; r.Operation != "bundle.import" || r.Command != id || len(r.Files) < 2 || len(r.Files["artifacts/work-item.json"]) == 0 {
				t.Errorf("asked %q as %q with %d files", r.Operation, r.Command, len(r.Files))
			}
		})
	}
}

// said is what the command wrote, line by line.
type said chan string

func (s said) Write(b []byte) (int, error) { s <- string(b); return len(b), nil }

// TestImportShowsItsCommandFirst gives each import its own command, shown before it is sent, refuses what it can't read, and shows no line to run that would ask for something else.
func TestImportShowsItsCommandFirst(t *testing.T) {
	ids, lines := map[string]bool{}, make(said, 9)
	socket := door(t, func(conn *net.UnixConn) {
		var r importRequest
		json.NewDecoder(conn).Decode(&r)
		line := "nothing"
		if len(lines) > 0 {
			line = <-lines
		}
		if line != "prifly: this import is command \""+r.Command+"\"\n" || !regexp.MustCompile("^cmd_[0-9a-f]{32}$").MatchString(r.Command) || ids[r.Command] {
			t.Errorf("%q is sent, and before it this is shown: %s", r.Command, line)
		}
		ids[r.Command] = true
		conn.Write([]byte(`{"disposition":"RELEASED"}`))
	})
	for range 2 {
		if code := run([]string{"bundle", "import", socket, filepath.Join(fixtures, "valid")}, io.Discard, lines); code != 0 || len(lines) > 0 {
			t.Errorf("exit %d", code)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"bundle", "import", "s", t.TempDir()}, &stdout, &stderr); code != 1 || stdout.Len() > 0 || !strings.HasPrefix(stderr.String(), "prifly: bundle.json ") {
		t.Errorf("exit %d: %s%s", code, &stdout, &stderr)
	}
	if code := run([]string{"bundle", "import", "--command", "a'", nonASCIIArg, filepath.Join(fixtures, "valid")}, &stdout, &stderr); code != 3 || !strings.HasSuffix(stderr.String(), "\nTo ask again: use the same socket and folder, with --command \"a'\"\n") || strings.Contains(again("\x1b")+again("\x7f"), "prifly bundle") {
		t.Errorf("exit %d: %s", code, &stderr)
	}
}

// TestAskEnds has doors that read nothing: one that says nothing, one that refuses the caller, and one whose answer is a byte too long.
func TestAskEnds(t *testing.T) {
	for reply, wait := range map[string]time.Duration{"": 200 * time.Millisecond, `{"error":"no"}`: time.Minute, `{"error":"n"}`: time.Minute} {
		socket := door(t, func(conn *net.UnixConn) {
			if conn.Write([]byte(reply)); reply != "" {
				conn.Close() // as priflyd does. The rest of the request fails
			}
		})
		began := time.Now()
		if r, err := ask[importReply](socket, importRequest{Files: map[string][]byte{"a": make([]byte, 4<<20)}}, wait, 13); (err == nil) != (reply == `{"error":"n"}`) || time.Since(began) > time.Minute {
			t.Errorf("%q: %+v %v after %v", reply, r, err, time.Since(began))
		}
	}
}
