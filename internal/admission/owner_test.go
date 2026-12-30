package admission_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/held"
	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// holds allows only one item, at one revision, and only the owner.
type holds struct{}

func (holds) Cancel(_ context.Context, command string) (a publication.Answer, err error) {
	if command != bundletest.ID("cmd", 7) {
		return a, held.ErrNotWaiting
	}
	return publication.Answer{Disposition: publication.Released}, nil
}

func (holds) Allow(_ context.Context, c store.Command) (a publication.Answer, err error) {
	if *c.Target != (store.Ref{Kind: "attention_item", ID: bundletest.ID("atn", 7), Revision: 3}) || c.Actor != bundletest.ID("act", 5) {
		return a, attention.ErrNoItem
	}
	return publication.Answer{Disposition: publication.Released}, nil
}

// door is the socket of the owner's door, for a user.
func door(t *testing.T, releaser *admission.Releaser, user uint32) (socket string) {
	t.Helper()
	socket = filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go (&owner.Server{User: user, Actor: bundletest.ID("act", 5), Releases: releaser, Desk: releaser.Desk, Held: holds{}, Published: releaser.Published, Wait: time.Minute}).Serve(l)
	return socket
}

func send(t *testing.T, socket, request string) (raw string, r owner.Reply) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	io.WriteString(conn, request+"\n")
	conn.(*net.UnixConn).CloseWrite()
	b, _ := io.ReadAll(conn)
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("%s: %s: %v", request, b, err)
	}
	return string(b), r
}

// TestTheOwnersDoor releases a package through the door, and sends what prifly never would.
func TestTheOwnersDoor(t *testing.T) {
	releaser, pkg := admission.Ready(t)
	socket, other := door(t, releaser, uint32(os.Getuid())), door(t, releaser, uint32(os.Getuid())-1)
	request := func(operation string, command, attempts int, rest string) string {
		return fmt.Sprintf(`{"operation":%q,"command":%q,"ask":{"package":%q,"phase":"EXECUTION","budget":{"attempts":%d,"worker_minutes":900}}%s}`, operation, bundletest.ID("cmd", command), pkg, attempts, rest)
	}
	list := `{"operation":"release.list","initiative":"` + bundletest.ID("ini", 1) + `"}`
	show := func(action string) string { return fmt.Sprintf(`{"operation":"release.show","action":%q}`, action) }
	_, a := send(t, socket, request("release.ask", 70, 10, ""))
	if a.Disposition != "RELEASED" || !strings.HasPrefix(a.Text, "Release:         EXECUTION, asked for as "+a.Action+"\n") {
		t.Fatalf("%+v", a)
	}
	words := func(typed string) string {
		return fmt.Sprintf(`,"action":%q,"digest":%q,"typed":%q`, a.Action, a.Digest, typed)
	}
	for _, c := range []struct {
		name, request, want string
	}{
		{"no command", `{"operation":"release.ask"}`, `"refused":"no command ID"`},
		{"no command ID", `{"operation":"release.ask","command":"x"}`, `"refused":"no command ID"`},
		{"more than a command ID", strings.Replace(request("release.ask", 71, 10, ""), "cmd_", "xcmd_", 1), `"refused":"no command ID"`},
		{"nothing asked for", `{"operation":"release.ask","command":"` + bundletest.ID("cmd", 71) + `"}`, `"refused":"unknown operation"`},
		{"another operation", request("release", 71, 10, ""), `"refused":"unknown operation"`},
		{"half a request", `{"operation":"release.ask"`, `"error":"not a request`},
		{"refused", request("release.ask", 72, 0, ""), `"next":"correct the plan or what is asked for"`},
		{"other words", request("release.confirm", 73, 10, words("yes")), `"refused":"this confirms something else than request `},
		{"shown again", show(a.Action), `"digest":"` + a.Digest + `","phrase":"` + a.Phrase + `"}`},
		{"another action", show(bundletest.ID("oac", 9)), `"next":"ask for the release again`},
		{"none yet", list, `{"releases":[]}`},
		{"confirmed", request("release.confirm", 74, 10, words(a.Phrase)), `"disposition":"RELEASED","release":"phr_`},
		{"confirmed again", request("release.confirm", 75, 10, words(a.Phrase)), "released already"},
		{"another use of a command ID", request("release.ask", 70, 11, ""), `this command ID was used for something else","next":"use a new one"`},
	} {
		if got, _ := send(t, socket, c.request); !strings.Contains(got, c.want) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
	_, r := send(t, socket, list)
	if len(r.Releases) != 1 || r.Releases[0].Package != pkg {
		t.Fatalf("%+v", r)
	}
	if err := releaser.Published.Read(func(v *store.View) error {
		b, _, err := v.Record(t.Context(), r.Releases[0].ID)
		c, _, _ := v.Record(t.Context(), bundletest.ID("cmd", 74))
		if !strings.Contains(string(b), `"confirmation":{"at":`) || !strings.Contains(string(b), `"by":"`+bundletest.ID("act", 5)+`"`) || !strings.Contains(string(c), `"correlation":"`+bundletest.ID("cmd", 74)+`"`) {
			t.Errorf("confirmed by another, or as another command: %s %s", b, c)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, one := range []string{list, request("release.ask", 76, 10, "")} {
		if got, r := send(t, other, one); !strings.Contains(r.Refused, "may ask nothing here") || r.Text != "" || r.Releases != nil {
			t.Errorf("another user: %s", got)
		}
	}
	err := releaser.Published.Read((*store.View).Close)
	if got, r := send(t, socket, list); err != nil || r.Error == "" || r.Releases != nil {
		t.Errorf("a list that can't be read: %s, %v", got, err)
	}
}
