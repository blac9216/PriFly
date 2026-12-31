package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/bundle"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/store"
)

const id = "cmd_00000000000000000000000000000001"

// door is a running server whose import is this one and which waits so long, and its folder for files.
func door(t *testing.T, wait time.Duration, user uint32, imported func(context.Context, store.Command, string) (admission.Answer, error)) (socket, folder string) {
	t.Helper()
	socket, folder = filepath.Join(t.TempDir(), "s"), t.TempDir()
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go (&Server{Actors: map[uint32]string{user: "act_1", user + 1: "act_2"}, Import: imported, Folder: folder, Wait: wait}).Serve(l)
	return socket, folder
}

func ask(t *testing.T, socket string, request any) (r Reply) {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Minute))
	go func() { // a refused request is not read to its end
		if text, ok := request.(string); ok {
			io.WriteString(conn, text)
			conn.(*net.UnixConn).CloseWrite()
		} else {
			json.NewEncoder(conn).Encode(request)
		}
	}()
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAnImportGetsItsFilesAndItsAnswer(t *testing.T) {
	answer := admission.Answer{Answer: publication.Answer{Disposition: publication.Released, Sequence: 7, Generation: 2}, Package: "pkg_1", Producer: "p", Unknown: "u", Unsaved: []string{"x"},
		Notices: []bundle.Diagnostic{{Code: "c", Path: "p", Detail: "d"}}}
	var socket, folder string
	files := map[string][]byte{"bundle.json": []byte("{}"), "a/b.json": []byte("\x00 b")}
	socket, folder = door(t, time.Minute, uint32(os.Getuid()), func(ctx context.Context, c store.Command, dir string) (admission.Answer, error) {
		if list, _ := os.ReadDir(filepath.Join(dir, "many")); len(files) > 2 && len(list) != maxFiles-2 {
			t.Errorf("%d files arrived", len(list))
		}
		area, _ := os.Stat(filepath.Join(dir, "a"))
		file, _ := os.Stat(filepath.Join(dir, "a", "b.json"))
		if area.Mode().Perm() != 0o700 || file.Mode().Perm() != 0o600 || filepath.Dir(dir) != folder {
			t.Errorf("others can read them, or they are elsewhere: %v %v %s", area.Mode(), file.Mode(), dir)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "a", "b.json"))
		if until, ok := ctx.Deadline(); err != nil || string(raw) != "\x00 b" || c != (store.Command{ID: id, Actor: "act_1", Correlation: id}) || !ok || time.Until(until) > time.Minute {
			t.Errorf("%q %v %+v", raw, err, c)
		}
		return answer, nil
	})
	want := Reply{Disposition: "RELEASED", Sequence: 7, Generation: 2, Package: "pkg_1", Producer: "p", Unknown: "u", Unsaved: []string{"x"}, Notices: []string{"c p: d"}}
	for range 2 {
		if r := ask(t, socket, Request{"bundle.import", id, files, nil}); !reflect.DeepEqual(r, want) {
			t.Errorf("%+v", r)
		}
		for i := range maxFiles - 2 { // and then as many as it takes, with 8 MiB in all
			files[fmt.Sprintf("many/artifact-%d.json", i)] = make([]byte, 8<<20/maxFiles)
		}
	}
	if left, err := os.ReadDir(folder); err != nil || len(left) > 0 {
		t.Errorf("the request's files stay: %v %v", left, err)
	}
}

// The second of two users is not taken for the first. Root asks as another user, because none comes before it.
func TestEachUserIsTheirOwnActor(t *testing.T) {
	user, actor := uint32(os.Getuid()), ""
	if user == 0 {
		user = 1
		runtime.LockOSThread() // only this thread asks as user 1, and it ends with the test
		syscall.RawSyscall(syscall.SYS_SETRESUID, ^uintptr(0), 1, ^uintptr(0))
		syscall.RawSyscall(syscall.SYS_SETFSUID, 0, 0, 0) // the socket is root's
	}
	socket, _ := door(t, time.Minute, user-1, func(_ context.Context, c store.Command, _ string) (admission.Answer, error) {
		actor = c.Actor
		return admission.Answer{}, nil
	})
	if r := ask(t, socket, Request{"bundle.import", id, nil, nil}); actor != "act_2" {
		t.Errorf("%q %+v", actor, r)
	}
}

func TestARefusalSaysWhy(t *testing.T) {
	var answer admission.Answer
	var fail error
	socket, _ := door(t, time.Minute, uint32(os.Getuid()), func(context.Context, store.Command, string) (admission.Answer, error) { return answer, fail })
	request := Request{"bundle.import", id, nil, nil}
	answer = admission.Answer{Answer: publication.Answer{Disposition: publication.Rejected, Rejection: &store.Rejection{Detail: "stored"}}}
	if r := ask(t, socket, request); r.Error != "" || !reflect.DeepEqual(r.Findings, []string{"stored"}) {
		t.Errorf("a repeated command: %+v", r)
	}
	answer.Findings = []bundle.Diagnostic{{Code: "c", Path: "p", Detail: "d"}}
	if r := ask(t, socket, request); !reflect.DeepEqual(r.Findings, []string{"c p: d"}) {
		t.Errorf("%+v", r)
	}
	fail = errors.New("disk")
	if r := ask(t, socket, request); !reflect.DeepEqual(r, Reply{Error: "disk"}) {
		t.Errorf("%+v", r)
	}
	fail = publication.ErrConflict // asking again would never help, so it is no missing outcome
	if r := ask(t, socket, request); r.Error != "" || r.Disposition != "" || len(r.Findings) != 1 || !strings.Contains(r.Findings[0], "with a new command") {
		t.Errorf("%+v", r)
	}
}

// TestAQueryIsAnswered gets each answer of the reader to the caller, and says which errors are answers.
func TestAQueryIsAnswered(t *testing.T) {
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var fail error
	var asked query.Ask
	user := uint32(os.Getuid())
	s := &Server{Actors: map[uint32]string{user: "act_1"}, Wait: time.Minute, Query: func(ctx context.Context, one query.Ask) (query.Answer, error) {
		asked = one
		if _, limited := ctx.Deadline(); !limited {
			t.Error("it may take for ever")
		}
		return query.Answer{Sequence: 7, Generation: 2, Rows: []query.Row{}}, fail
	}}
	go s.Serve(l)
	one := query.Ask{Kind: "work_item", ID: "wi_1", State: "READY", After: "p"}
	request := Request{Operation: "query", Query: &one}
	if r := ask(t, l.Addr().String(), request); asked != one || !reflect.DeepEqual(r, Reply{Sequence: 7, Generation: 2, Answer: &query.Answer{Sequence: 7, Generation: 2, Rows: []query.Row{}}}) {
		t.Errorf("%+v asked %+v", r, asked)
	}
	for _, fail = range []error{query.ErrUnknown, query.ErrNone, query.ErrRestart} {
		if r := ask(t, l.Addr().String(), request); !reflect.DeepEqual(r, Reply{Sequence: 7, Generation: 2, Refused: fail.Error()}) {
			t.Errorf("%v: %+v", fail, r)
		}
	}
	fail = errors.New("disk")
	if r := ask(t, l.Addr().String(), request); !reflect.DeepEqual(r, Reply{Error: "disk"}) {
		t.Errorf("%+v", r)
	}
	if r := ask(t, l.Addr().String(), Request{Operation: "query"}); !strings.Contains(fmt.Sprint(r.Findings), "unknown operation") {
		t.Errorf("nothing asked for: %+v", r)
	}
	asked = query.Ask{}
	if r := ask(t, l.Addr().String(), Request{Operation: "phase.release", Query: &one}); !strings.Contains(fmt.Sprint(r.Findings), "unknown operation") || asked != (query.Ask{}) {
		t.Errorf("another operation, beside a query: %+v", r)
	}
	other, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	go (&Server{Actors: map[uint32]string{user + 1: "act_1"}, Wait: time.Minute, Query: s.Query}).Serve(other)
	if r := ask(t, other.Addr().String(), request); !strings.Contains(fmt.Sprint(r.Findings), "may ask nothing here") || r.Answer != nil || asked != (query.Ask{}) {
		t.Errorf("another user: %+v", r)
	}
}

// TestNothingWhileNotActive refuses all that the door takes, with the reason, and only to somebody who may ask.
func TestNothingWhileNotActive(t *testing.T) {
	for user, want := range map[uint32]string{uint32(os.Getuid()): "it isn't active", uint32(os.Getuid()) + 1: "may ask nothing here"} {
		l, err := net.Listen("unix", filepath.Join(t.TempDir(), "s"))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go (&Server{Actors: map[uint32]string{user: "act_1"}, Wait: time.Minute, Refuse: func() string { return "it isn't active" }}).Serve(l)
		for _, r := range []Request{{Operation: "query", Query: &query.Ask{}}, {Operation: "bundle.import", Command: id}, {Operation: "x"}} {
			if got := ask(t, l.Addr().String(), r); !strings.Contains(fmt.Sprint(got.Error, got.Findings), want) {
				t.Errorf("%s: %+v", r.Operation, got)
			}
		}
	}
}

// TestWithoutAReaderNoQueryIsAnswered refuses it in words, and goes on.
func TestWithoutAReaderNoQueryIsAnswered(t *testing.T) {
	socket, _ := door(t, time.Minute, uint32(os.Getuid()), nil)
	for range 2 {
		if r := ask(t, socket, Request{Operation: "query", Query: &query.Ask{}}); !strings.Contains(fmt.Sprint(r.Findings), "answers no queries") {
			t.Errorf("%+v", r)
		}
	}
}

func TestNothingElseIsAsked(t *testing.T) {
	never := func(context.Context, store.Command, string) (admission.Answer, error) {
		t.Error("the import ran")
		return admission.Answer{}, nil
	}
	socket, folder := door(t, time.Minute, uint32(os.Getuid()), never)
	many := map[string][]byte{}
	for i := range maxFiles + 1 {
		many[strings.Repeat("x", i/100+1)+string(rune('A'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676))] = nil
	}
	for want, r := range map[string]any{
		"unknown operation":      Request{"phase.release", id, nil, nil},
		"no command ID":          Request{"bundle.import", "x" + id, nil, nil},
		"or no command ID":       Request{"bundle.import", id + "0", nil, nil},
		"is no path":             Request{"bundle.import", id, map[string][]byte{"../x": nil}, nil},
		"\"/x\" is no path":      Request{"bundle.import", id, map[string][]byte{"/x": nil}, nil},
		"at most 10000":          Request{"bundle.import", id, many, nil},
		"a/b":                    Request{"bundle.import", id, map[string][]byte{"a": nil, "a/b": nil}, nil},
		"unknown field":          map[string]any{"operation": "bundle.import", "command": id, "actor": "owner"},
		"more than 12582912":     strings.Repeat(" ", 12<<20-1) + "{}",
		"or no command":          strings.Repeat(" ", 12<<20-2) + "{}", // as large as it may be
		"too long":               Request{"bundle.import", id, map[string][]byte{strings.Repeat("x", 256): nil}, nil},
		"json: cannot unmarshal": map[string]any{"files": 1},
	} {
		if got := ask(t, socket, r); len(got.Findings) != 1 || !strings.Contains(got.Findings[0], want) && want != "a/b" || got.Error+got.Disposition != "" {
			t.Errorf("%s: %+v", want, got)
		}
	}
	if left, _ := os.ReadDir(folder); len(left) > 0 {
		t.Errorf("a refused request's files stay: %v", left)
	}
	if out, _ := filepath.Glob(filepath.Join(filepath.Dir(folder), "x")); len(out) > 0 {
		t.Error("a file was written outside the folder")
	}
	socket, _ = door(t, time.Minute, uint32(os.Getuid())+7, never)
	if r := ask(t, socket, Request{"bundle.import", id, nil, nil}); !strings.Contains(fmt.Sprint(r.Findings), "may ask nothing here") {
		t.Errorf("another user: %+v", r)
	}
	// A caller that sends nothing, or half a request, holds nobody up, and its connection for no longer than Wait.
	socket, folder = door(t, time.Second, uint32(os.Getuid()), never)
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte(`{"operation": "bundle.import", "files": {"a": "`))
	began := time.Now()
	if r := ask(t, socket, Request{"phase.release", id, nil, nil}); !strings.Contains(fmt.Sprint(r.Findings), "unknown operation") || time.Since(began) > 900*time.Millisecond {
		t.Errorf("beside a silent caller, after %v: %+v", time.Since(began), r)
	}
	conn.SetDeadline(time.Now().Add(time.Minute))
	if b, err := io.ReadAll(conn); err != nil || !strings.Contains(string(b), `"error":"not a request`) {
		t.Errorf("a silent caller: %q %v", b, err)
	}
	// What isn't the request's fault has no known outcome: a request that ends too early, and a folder that takes nothing.
	os.Remove(folder)
	for _, r := range []any{`{"files": {`, Request{"bundle.import", id, nil, nil}} {
		if got := ask(t, socket, r); got.Error == "" || got.Findings != nil {
			t.Errorf("%+v", got)
		}
	}
}
