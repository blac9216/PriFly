package owner

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestStatus(t *testing.T) {
	at := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	for want, s := range map[string]Status{
		"state: STARTING": {State: Starting},
		"state: NO_SECRETS\nwhy: a?[2Jb??\nwhat helps: c": {State: NoSecrets, Why: "a\x1b[2Jb\n\u00e9", Next: "c"},
		"state: ACTIVE\nfactory: f, generation 2, published up to 7\nnot published yet: away. Tried again at 2026-12-30T09:00:00Z.\nheld: h\nwaiting: w\nno attempt starts: m": {
			State: Active, Factory: "f", Generation: 2, Sequence: 7, Pending: "away", Again: at, Holds: []string{"h"}, Waiting: []string{"w"}, Missing: []string{"m"}},
		"state: ACTIVE\nnot published yet: no. It isn't tried again by itself.": {
			State: Active, Pending: "no"},
	} {
		if got := s.String(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// While the program isn't active, only the question for the status is answered. What this PriFly can't do is refused always.
func TestOnlyTheStatusWhileNotActive(t *testing.T) {
	refuse := func() string { return "PriFly isn't active: so" }
	const next, never = `"prifly status" says what helps`, "this PriFly can't do that yet"
	for _, c := range []struct {
		operation string
		refuse    func() string
		want      Reply
	}{
		{"status", refuse, Reply{Text: "state: STARTING"}}, {"status", nil, Reply{Text: "state: STARTING"}},
		{"release.show", refuse, Reply{Refused: refuse(), Next: next}}, {"command.cancel", refuse, Reply{Refused: refuse(), Next: next}}, {"x", refuse, Reply{Refused: refuse(), Next: next}},
		{"factory.create", refuse, Reply{Refused: never, Next: "a newer one"}}, {"factory.create", nil, Reply{Refused: never, Next: "a newer one"}},
		{"takeover.show", nil, Reply{Refused: never, Next: "a newer one"}}, {"takeover.begin", nil, Reply{Refused: never, Next: "a newer one"}},
		{"status", nil, Reply{Refused: "no command ID", Next: "ask for something else"}}, // of a server that has none, so it is a request like any other
	} {
		l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		server := &Server{User: uint32(os.Getuid()), Wait: time.Minute, Refuse: c.refuse}
		if c.want.Refused != "no command ID" {
			server.Status = func(context.Context) Status { return Status{State: Starting} }
		}
		go server.Serve(l)
		conn, err := net.Dial("unix", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var got Reply
		if err := errors.Join(json.NewEncoder(conn).Encode(Request{Operation: c.operation, Command: "cmd_1"}), json.NewDecoder(conn).Decode(&got)); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v %v", c.operation, got, err)
		}
	}
}
