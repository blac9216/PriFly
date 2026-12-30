package saved

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

var ctx = context.Background()

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

var at = func(kind, prefix string) map[string]any { return map[string]any{"kind": kind, "id": tid(prefix, 1)} }

// port publishes, unless fail is set.
type port struct {
	fail atomic.Pointer[context.CancelFunc]
}

var errDown = errors.New("the storage fails")

func (*port) Take(context.Context, *store.View, store.Size) (*r2transport.Ticket, <-chan struct{}, error) {
	return &r2transport.Ticket{}, nil, nil
}
func (*port) Give(*r2transport.Ticket) {}

func (p *port) Publish(context.Context, publication.Group, *r2transport.Ticket) error {
	if f := p.fail.Load(); f != nil {
		(*f)()
		return errDown
	}
	return nil
}

type rig struct {
	*Keeper
	db   *store.DB
	port *port
	dir  string
	now  time.Time
	gone bool // the attempt doesn't run
}

// open opens a keeper on dir, whose published position is the copy named from.
func open(t *testing.T, dir, from string) *rig {
	t.Helper()
	db, err := store.Open(ctx, filepath.Join(dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	v, err := store.OpenView(ctx, filepath.Join(dir, from))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{db: db, port: &port{}, dir: dir, now: start}
	r.Keeper = &Keeper{Published: query.New(v), Generation: 7, Actor: tid("act", 1), Now: func() time.Time { return r.now }}
	if r.Lane, err = publication.New(ctx, db, r.port, r.Published, Types(), 7, dir, r.port); err != nil {
		t.Fatal(err)
	}
	return r
}

var start = time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)

// fixture is the store's fixture n of a kind, with set. A nil leaves the member out.
func fixture(t *testing.T, kind string, n int, id string, set map[string]any) map[string]any {
	t.Helper()
	b, err := os.ReadFile("../../store/testdata/records/" + kind + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct{ Valid []map[string]any }
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&f); err != nil {
		t.Fatal(err)
	}
	rec := f.Valid[n]
	delete(rec, "provenance")
	rec["id"], rec["revision"] = id, 1
	maps.Copy(rec, set)
	maps.DeleteFunc(rec, func(_ string, v any) bool { return v == nil })
	return rec
}

// begin is a published database with two attempts.
func begin(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "factory.db")
	if err := store.Create(ctx, path, tid("fac", 1), "v-test", time.Now); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	exact := func(kind, prefix string) map[string]any { m := at(kind, prefix); m["revision"] = 1; return m }
	none := []any{} // the writer refuses names of records that aren't saved
	attempt := map[string]any{"state": "RUNNING", "terminal_result": nil, "route": map[string]any{"kind": "route", "id": tid("rte", 9)}, "work_item": at("work_item", "wi"), "inputs": none, "outputs": none, "evidence": none}
	w := store.Write{Command: command(1), Records: []map[string]any{
		fixture(t, "project", 0, tid("prj", 1), map[string]any{"documentation_locations": none}),
		fixture(t, "repository", 0, tid("repo", 1), map[string]any{"project": at("project", "prj"), "capabilities": none, "protection_evidence": nil}),
		fixture(t, "requirement", 0, tid("req", 1), map[string]any{"project": at("project", "prj"), "edges": none}),
		fixture(t, "delivery_baseline", 0, tid("dbl", 1), map[string]any{"project": at("project", "prj"), "members": []any{exact("requirement", "req")}, "predecessor": nil, "evidence": none}),
		fixture(t, "work_item", 0, tid("wi", 1), map[string]any{"project": at("project", "prj"), "repository": at("repository", "repo"),
			"delivery_baseline": exact("delivery_baseline", "dbl"), "requirements": []any{exact("requirement", "req")}, "enables": []any{at("work_item", "wi")}}),
		fixture(t, "worker_attempt", 1, tid("att", 1), attempt), fixture(t, "worker_attempt", 1, tid("att", 2), attempt)}}
	plan := map[string]string{"policy": "pol", "planning_record": "plr"}
	for kind, prefix := range plan {
		w.Records = append(w.Records, fixture(t, kind, 0, tid(prefix, 1), nil))
	}
	var first func(any)
	first = func(v any) { // names each plan record's revision 1, and the project
		switch v := v.(type) {
		case []any:
			for _, one := range v {
				first(one)
			}
		case map[string]any:
			kind, _ := v["kind"].(string)
			if prefix := plan[kind]; prefix != "" {
				v["id"], v["revision"] = tid(prefix, 1), 1
			}
			for _, one := range v {
				first(one)
			}
		}
	}
	for _, r := range w.Records {
		first(r)
	}
	w.Command.Type, w.Command.TypeVersion = "test.import", 1
	w.Proofs = w.Needs()
	for i, r := range w.Records {
		w.Events = append(w.Events, store.Event{ID: tid("evt", i), Type: "test.imported", TypeVersion: 1, Subject: store.Ref{Kind: r["kind"].(string), ID: r["id"].(string), Revision: 1}})
	}
	_, err = db.Write(ctx, w)
	if err := errors.Join(err, db.Copy(ctx, filepath.Join(dir, "seed")), db.Close()); err != nil {
		t.Fatal(err)
	}
	return open(t, dir, "seed")
}

func command(n int) store.Command {
	return store.Command{ID: tid("cmd", n), Type: "set by Bind", Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
}

// who is what a binding of the attempt repeats. Its subject is the stored Work Item.
func (r *rig) who(t *testing.T, attempt int) attempts.Identity {
	t.Helper()
	var item []byte
	if err := r.Published.Read(func(v *store.View) (err error) { item, _, err = v.Record(ctx, tid("wi", 1)); return err }); err != nil {
		t.Fatal(err)
	}
	d := func(c string) string { return strings.Repeat(c, 64) }
	return attempts.Identity{Attempt: tid("att", attempt), Run: tid("run", 1), Generation: 7, Role: "implementer", Job: "implement.change/v1",
		Subject: attempts.Subject{ID: tid("wi", 1), Revision: 1, Digest: fmt.Sprintf("%x", sha256.Sum256(item))}, Manifests: attempts.Manifests{Prompt: d("2"), Tool: d("3"), Output: d("4")}}
}

// bound binds attempt 1 for an hour and a bit, and returns its secret.
func (r *rig) bound(t *testing.T) []byte {
	t.Helper()
	secret, b := attempts.Bind(r.who(t, 1), start.Add(time.Hour+time.Nanosecond), attempts.Progress, attempts.Result)
	if a, err := r.Bind(ctx, command(2), "work_item", b); err != nil || a.Disposition != publication.Released {
		t.Fatalf("bind: %+v %v", a, err)
	}
	return secret.Bytes()
}

// message is a final result sent as command n. Its white space must survive.
func (r *rig) message(t *testing.T, n int, body string) []byte {
	t.Helper()
	b, err := json.Marshal(attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: tid("cmd", n), Identity: r.who(t, 1), Status: "completed", Body: json.RawMessage(body)})
	if err != nil {
		t.Fatal(err)
	}
	return append(b, " \n"...)
}

// progress is the result raw as a message of another kind.
func progress(raw []byte) []byte {
	return bytes.Replace(bytes.Replace(raw, []byte(`"result"`), []byte(`"progress","number":1`), 1), []byte(`"status":"completed",`), nil, 1)
}

// caller is a context to call with. While the storage fails its caller leaves: at once if a group
// holds the lane, and else when the port is asked.
func (r *rig) caller() (context.Context, func()) {
	c, leave := context.WithCancel(ctx)
	_, _, holds := r.Lane.Pending()
	if fails := r.port.fail.Load() != nil; fails && holds {
		leave()
	} else if fails {
		r.port.fail.Store(&leave)
	}
	return c, leave
}

// works ends a failure of the storage, and publishes what waited for it.
func (r *rig) works(t *testing.T) {
	t.Helper()
	for failed := error(nil); !errors.Is(failed, errDown); _, failed, _ = r.Lane.Pending() {
		time.Sleep(time.Millisecond) // the lane's own attempt may still run
	}
	r.port.fail.Store(nil)
	if err := r.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
}

// send sends raw for attempt 1, and returns the answer with short names for the IDs.
func (r *rig) send(t *testing.T, secret, raw []byte) string {
	t.Helper()
	wait, cancel := r.caller()
	defer cancel()
	return r.sendIn(t, wait, secret, raw)
}

func (r *rig) sendIn(t *testing.T, wait context.Context, secret, raw []byte) string {
	t.Helper()
	reply, _, err := r.Accept(wait, tid("att", 1), secret, raw, !r.gone)
	if errors.Is(err, ErrNotSaved) {
		return notSaved
	} else if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	return plain(string(b))
}

// plain writes short names for the IDs in an answer.
func plain(s string) string {
	for n := range 40 {
		s = strings.ReplaceAll(s, tid("cmd", n), fmt.Sprintf("cmd%d", n))
	}
	if _, id, found := strings.Cut(s, `"id":"`); found {
		s = strings.ReplaceAll(s, id[:36], "atb")
	}
	return s
}

// saved is the published result: its command, and its exact bytes.
func (r *rig) saved(t *testing.T) (command string, raw []byte) {
	t.Helper()
	if err := r.Published.Read(func(v *store.View) error {
		rec, _, found, err := load(ctx, v, tid("att", 1))
		if err != nil || !found || rec.Result == nil {
			return err
		}
		command = rec.Result.Command.ID
		b, _, _ := v.Binding(ctx, tid("att", 1))
		c, _, _ := v.Record(ctx, command)
		if _, err := v.Body(ctx, "none"); err == nil || !bytes.Contains(b, []byte(`"worker_attempt":{`)) || !bytes.Contains(c, []byte(`"correlation":"`+tid("run", 1))) {
			t.Errorf("bytes that are not there are read, or the attempt or its run is not named: %s %s", b, c)
		}
		events, _ := v.Events(ctx, 2, 1) // the result was saved as sequence 3
		for i, b := range append(events, b, c) {
			if !bytes.Contains(b, []byte(`"route":{"id":"`+tid("rte", 9))) || i == 0 && !bytes.Contains(b, []byte(`"attempt_binding.result_accepted"`)) {
				t.Errorf("the event, the binding or the command's result doesn't name the attempt's Route: %s", b)
			}
		}
		raw, err = v.Body(ctx, rec.Result.Digest)
		if len(raw) != rec.Result.Size {
			t.Errorf("%d bytes, and the record says %d", len(raw), rec.Result.Size)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return command, raw
}

func is(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("answer %s\nwant   %s", got, want)
	}
}

const notSaved = "not saved"

const refused = `{"outcome":"rejected","reason":"refused"}`

func released(cmd, seq int) string {
	return fmt.Sprintf(`{"outcome":"released","command_id":"cmd%d","changed":{"kind":"attempt_binding","id":"atb","revision":2},"published_sequence":%d,"generation":7}`, cmd, seq)
}

func rejected(reason string, cmd, seq int) string {
	return fmt.Sprintf(`{"outcome":"rejected","reason":"%s","command_id":"cmd%d","published_sequence":%d,"generation":7}`, reason, cmd, seq)
}

func unresolved(cmd, seq int) string {
	return fmt.Sprintf(`{"outcome":"unresolved","command_id":"cmd%d","next":"%s","published_sequence":%d,"generation":7}`, cmd, again, seq)
}

func TestAResultIsAcceptedOnce(t *testing.T) {
	r := begin(t)
	secret, raw := []byte("no secret yet"), r.message(t, 10, `{"a": 1}`)
	is(t, r.send(t, secret, raw), refused) // no binding is published
	secret = r.bound(t)
	other := r.message(t, 11, `{}`)
	is(t, r.send(t, []byte("wrong"), raw), refused)
	is(t, r.send(t, secret, []byte("{")), `{"outcome":"rejected","reason":"malformed","published_sequence":2,"generation":7}`)
	r.now = start.Add(time.Hour + time.Nanosecond)
	is(t, r.send(t, secret, raw), rejected("expired", 10, 2))
	r.now = start.Add(time.Hour)
	if stopped, why, err := r.Accept(ctx, tid("att", 1), secret, raw, false); err != nil || why != attempts.NotRunning || stopped.Reason != why {
		t.Fatal(stopped, why, err)
	}
	r.Generation = 8
	is(t, r.send(t, secret, raw), refused)
	r.Generation, r.Actor = 7, ""
	if _, _, err := r.Accept(ctx, tid("att", 1), secret, raw, true); err == nil || errors.Is(err, ErrNotSaved) {
		t.Fatal("the writer's own error is lost:", err)
	}
	r.Actor = tid("act", 1)
	is(t, r.send(t, secret, raw), released(10, 3)) // a rejection was not final
	is(t, r.send(t, secret, raw), released(10, 3))
	is(t, r.send(t, secret, r.message(t, 10, `{"a": 2}`)), rejected("command_conflict", 10, 3))
	for want, attempt := range map[attempts.Reason]string{attempts.Conflict: tid("att", 1), "binding": tid("att", 3)} { // 3 is nowhere
		if _, why, err := r.Accept(ctx, attempt, secret, r.message(t, 10, `3`), true); err != nil || why != want {
			t.Errorf("the controller's own reason is %q, want %q (%v)", why, want, err)
		}
	}
	for digest, want := range map[string]bool{fmt.Sprintf("%x", sha256.Sum256(raw)): true, strings.Repeat("a", 64): false} {
		if saved, err := r.Lane.Saved(ctx, store.Command{ID: tid("cmd", 10), RequestDigest: digest}); saved != want || err != nil {
			t.Errorf("saved with digest %s: %t %v", digest, saved, err)
		}
	}
	is(t, r.send(t, secret, other), rejected("already_ended", 11, 3))
	// The original answer, at a higher sequence, also after the secret expired.
	_, b := attempts.Bind(r.who(t, 2), start.Add(time.Hour), attempts.Result)
	if a, err := r.Bind(ctx, command(3), "work_item", b); err != nil || a.Sequence != 4 {
		t.Fatal(a, err)
	}
	r.now = start.Add(1000 * time.Hour)
	is(t, r.send(t, secret, raw), released(10, 4))
	if cmd, got := r.saved(t); cmd != tid("cmd", 10) || !bytes.Equal(got, raw) {
		t.Fatalf("saved %s %q", cmd, got)
	}
	if _, _, err := r.Accept(ctx, tid("att", 1), secret, progress(raw), true); !errors.Is(err, ErrNotResult) {
		t.Fatal(err)
	}
}

func TestAResultThatIsNotAllowedIsRejected(t *testing.T) {
	r := begin(t)
	secret, b := attempts.Bind(r.who(t, 1), start.Add(time.Hour), attempts.Progress)
	_, _ = r.Bind(ctx, command(2), "work_item", b)
	is(t, r.send(t, secret.Bytes(), r.message(t, 10, `1`)), rejected("not_allowed", 10, 2))
}

func TestOneOfManyResultsIsAccepted(t *testing.T) {
	r := begin(t)
	secret := r.bound(t)
	answers := make(chan string)
	for n := range 20 {
		raw := r.message(t, 10+n, fmt.Sprint(n))
		go func() { answers <- r.send(t, secret, raw) }()
	}
	count := map[string]int{}
	for range 20 {
		a := <-answers
		count[strings.Split(a, `"command_id"`)[0]]++
	}
	if count[`{"outcome":"released",`] != 1 || count[`{"outcome":"rejected","reason":"already_ended",`] != 19 {
		t.Fatalf("%v", count)
	}
	if s := r.sequence(t); s != 3 {
		t.Errorf("sequence %d: a rejected result left a trace", s)
	}
}

func (r *rig) sequence(t *testing.T) (s int64) {
	_ = r.Published.Read(func(v *store.View) error { s = v.Sequence(); return nil })
	return s
}

// A storage failure never rejects a result, however long it lasts.
func TestAFailingStorageRejectsNoResult(t *testing.T) {
	r := begin(t)
	secret, raw := r.bound(t), r.message(t, 10, `1`)
	r.port.fail.Store(new(context.CancelFunc))
	for _, late := range []time.Duration{0, 2 * time.Hour, 1000 * time.Hour} {
		r.now = start.Add(late)
		is(t, r.send(t, secret, raw), unresolved(10, 2))
		is(t, r.send(t, secret, r.message(t, 11, `2`)), notSaved)
		is(t, r.send(t, secret, r.message(t, 10, `2`)), rejected("command_conflict", 10, 2))
		if cmd, _ := r.saved(t); cmd != "" {
			t.Fatal("readers see a result that is not published")
		}
	}
	r.works(t)
	r.now = start
	is(t, r.send(t, secret, raw), released(10, 3))
	is(t, r.send(t, secret, r.message(t, 11, `2`)), rejected("already_ended", 11, 3))
	// Whether a result is saved can't always be known, and then nobody says that it isn't.
	r.hold(t)
	c, _ := r.caller()
	if _, _, err := r.Accept(c, tid("att", 1), secret, r.message(t, 12, `3`), true); err != ErrNotSaved {
		t.Error(err)
	}
	r.db.Close()
	if _, _, err := r.Accept(c, tid("att", 1), secret, r.message(t, 12, `3`), true); err == nil || err == ErrNotSaved {
		t.Error(err)
	}
}

// hold makes the storage fail while another attempt's command holds the lane.
func (r *rig) hold(t *testing.T) {
	t.Helper()
	r.port.fail.Store(new(context.CancelFunc))
	_, b := attempts.Bind(r.who(t, 2), start.Add(time.Hour), attempts.Result)
	c, _ := r.caller()
	if a, err := r.Bind(c, command(3), "work_item", b); err != nil || a.Disposition != publication.Unresolved {
		t.Fatal(a, err)
	}
}

// waiting is how many results of attempt 1 are noted.
func (r *rig) waiting() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.arrived[tid("att", 1)])
}

// While another command holds the lane, a result is judged by the moment it first came.
func TestAResultThatWaitsForTheLaneIsNotLate(t *testing.T) {
	r := begin(t)
	secret, raw, late, early := r.bound(t), r.message(t, 10, `1`), r.message(t, 11, `2`), r.message(t, 12, `3`)
	r.hold(t)
	if err := r.Arrived(ctx, tid("att", 1), secret, early); err != nil {
		t.Fatal(err)
	}
	is(t, r.send(t, secret, raw), notSaved)
	is(t, r.send(t, []byte("wrong"), raw), refused)
	if r.waits(tid("att", 1)) {
		t.Error("a message that got its answer, though not a receipt, still holds the end up")
	}
	r.now = start.Add(time.Minute)
	is(t, r.send(t, secret, raw), notSaved)
	r.now = start.Add(2 * time.Hour)
	is(t, r.send(t, secret, raw), notSaved)
	is(t, r.send(t, secret, late), notSaved)
	if at, _ := r.first(tid("att", 1), sha256.Sum256(raw)); r.waiting() != 2 || !at.Equal(start) {
		t.Errorf("%d results are noted, want the 2 that came in time; one at %s, not when it first came", r.waiting(), at)
	}
	r.works(t)
	is(t, r.send(t, secret, late), rejected("expired", 11, 3))
	r.gone = true
	is(t, r.send(t, secret, early), rejected("not_running", 12, 3))
	r.gone = false
	if ended, err := r.Ended(ctx, tid("att", 1)); ended || err != nil {
		t.Fatal(ended, err)
	}
	is(t, r.send(t, secret, early), released(12, 4))
	left := r.waiting()
	if ended, err := r.Ended(ctx, tid("att", 1)); left != 0 || !ended || err != nil {
		t.Errorf("%d still noted; ended %t %v", left, ended, err)
	}
}

// Every call that finds the published result drops the notes, whatever its answer is.
func TestNotesAreDroppedOnceTheResultIsPublished(t *testing.T) {
	begins := func() (*rig, []byte) {
		r := begin(t)
		secret := r.bound(t)
		r.port.fail.Store(new(context.CancelFunc))
		is(t, r.send(t, secret, r.message(t, 10, `1`)), unresolved(10, 2)) // its sender leaves, and does not come again
		r.arrived[tid("att", 2)] = make([]note, 1)
		return r, secret
	}
	dropped := func(r *rig, by string) {
		if n := r.waiting(); n != 0 || len(r.arrived) != 1 {
			t.Errorf("%s: %d results are still noted, or another attempt's are not", by, n)
		}
	}
	for want, call := range map[string]func(r *rig, secret []byte) string{
		rejected("expired", 11, 3): func(r *rig, secret []byte) string {
			r.now = start.Add(2 * time.Hour)
			return r.send(t, secret, r.message(t, 11, `2`))
		},
		rejected("not_running", 11, 3):      func(r *rig, secret []byte) string { r.gone = true; return r.send(t, secret, r.message(t, 11, `2`)) },
		rejected("command_conflict", 10, 3): func(r *rig, secret []byte) string { return r.send(t, secret, r.message(t, 10, `2`)) },
		rejected("already_ended", 11, 3):    func(r *rig, secret []byte) string { return r.send(t, secret, r.message(t, 11, `2`)) },
		"arrived <nil>": func(r *rig, secret []byte) string {
			return fmt.Sprint("arrived ", r.Arrived(ctx, tid("att", 1), secret, r.message(t, 11, `2`)))
		},
		"ended true <nil>": func(r *rig, _ []byte) string {
			ended, err := r.Ended(ctx, tid("att", 1))
			return fmt.Sprint("ended ", ended, " ", err)
		},
	} {
		r, secret := begins()
		r.works(t)
		if n := r.waiting(); n != 1 {
			t.Errorf("%d results are noted before the call", n)
		}
		is(t, call(r, secret), want)
		dropped(r, want)
	}
	// Also a call that waited while the result was published.
	for why, gone := range map[string]bool{"already_ended": false, "not_running": true} {
		r, secret := begins()
		r.gone = gone
		answer, other := make(chan string), r.message(t, 11, `2`)
		go func() { answer <- r.sendIn(t, ctx, secret, other) }()
		for r.waiting() != 2 {
			time.Sleep(time.Millisecond)
		}
		r.works(t)
		is(t, <-answer, rejected(why, 11, 3))
		dropped(r, "waiting, "+why)
	}
}

// An attempt that is closed gets no result accepted, however early it came.
func TestAClosedAttemptTakesNoResult(t *testing.T) {
	for _, set := range []map[string]any{{"state": "ADMITTED"}, {"state": "DRAINING"}, {"state": "TERMINATED", "terminal_result": "COMPLETED"}, {"cancellation": map[string]any{"command": at("command_result", "cmd"), "reason": "test"}},
		{"superseded_by": map[string]any{"kind": "worker_attempt", "id": tid("att", 2)}}} {
		r := begin(t)
		secret, raw := r.bound(t), r.message(t, 10, `1`)
		r.hold(t)
		is(t, r.send(t, secret, raw), notSaved)
		r.works(t)
		r.port.fail.Store(new(context.CancelFunc))
		c, _ := r.caller()
		closing := command(4)
		closing.Type, closing.TypeVersion = BindType, 1 // a type that the lane knows
		if a, err := r.Lane.Submit(c, closing, func(v *store.View) (store.Write, error) {
			b, _, err := v.Record(ctx, tid("att", 1))
			d, rec := json.NewDecoder(bytes.NewReader(b)), map[string]any{}
			d.UseNumber()
			err = errors.Join(err, d.Decode(&rec))
			delete(rec, "provenance")
			maps.Copy(rec, set)
			rec["revision"] = 2
			return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: tid("evt", 99), Type: "test.closed", TypeVersion: 1,
				Subject: store.Ref{Kind: "worker_attempt", ID: tid("att", 1), Revision: 2}}}}, err
		}); err != nil || a.Disposition != publication.Unresolved {
			t.Fatal(set, a, err)
		}
		answer, waited := make(chan string), r.message(t, 11, `2`)
		go func() { answer <- r.sendIn(t, ctx, secret, waited) }()
		for r.waiting() != 2 {
			time.Sleep(time.Millisecond)
		}
		r.works(t)
		if set["state"] == "ADMITTED" {
			is(t, <-answer, released(11, 5))
			continue
		}
		is(t, <-answer, rejected("not_running", 11, 4))
		is(t, r.send(t, secret, raw), rejected("not_running", 10, 4))
	}
}

// No attempt can fill the memory with results that wait.
func TestFewWaitingResultsAreRemembered(t *testing.T) {
	r := begin(t)
	secret := r.bound(t)
	if err := r.Arrived(ctx, tid("att", 1), secret, progress(r.message(t, 9, `1`))); err != nil || r.waiting() != 0 {
		t.Fatal("a message of another kind is noted", err)
	}
	for n := range 2 * remembered {
		if err := r.Arrived(ctx, tid("att", 1), secret, r.message(t, 10, fmt.Sprint(n))); err != nil {
			t.Fatal(err)
		}
	}
	if n := r.waiting(); n != remembered {
		t.Errorf("%d results are remembered", n)
	}
	if size := cap(r.arrived[tid("att", 1)]) * int(reflect.TypeFor[note]().Size()) / remembered; size >= 100 {
		t.Errorf("a note takes %d bytes", size)
	}
}

func TestAKilledAcceptance(t *testing.T) {
	if dir := os.Getenv("SAVED_KILLED"); dir != "" {
		r, kill := open(t, dir, "bound"), context.CancelFunc(func() { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL) })
		looks := 0
		r.Now = func() time.Time { // the second look at the clock is in the lane, just before the save
			if looks++; looks == 2 && os.Getenv("SAVED_AFTER") == "" {
				kill()
			}
			return start
		}
		r.port.fail.Store(&kill)
		secret, _ := os.ReadFile(filepath.Join(dir, "secret"))
		r.sendIn(t, ctx, secret, r.message(t, 10, `1`))
		os.Exit(0) // it was not killed
	}
	for _, after := range []string{"", "yes"} {
		r := begin(t)
		secret := r.bound(t)
		if err := errors.Join(r.db.Copy(ctx, filepath.Join(r.dir, "bound")), r.db.Close(), os.WriteFile(filepath.Join(r.dir, "secret"), secret, 0o600)); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestAKilledAcceptance$")
		cmd.Env = append(os.Environ(), "SAVED_KILLED="+r.dir, "SAVED_AFTER="+after)
		if out, err := cmd.CombinedOutput(); err == nil || err.Error() != "signal: killed" {
			t.Fatalf("the child ended with %v: %s", err, out)
		}
		r = open(t, r.dir, "bound")
		if _, _, pending := r.Lane.Pending(); pending != (after != "") {
			t.Fatalf("after %q: pending %t", after, pending)
		}
		if err := r.Lane.Retry(ctx); err != nil {
			t.Fatal(err)
		}
		is(t, r.send(t, secret, r.message(t, 10, `1`)), released(10, 3))
		is(t, r.send(t, secret, r.message(t, 11, `1`)), rejected("already_ended", 11, 3))
	}
}

func TestABindingSurvivesARestart(t *testing.T) {
	r := begin(t)
	secret, b := attempts.Bind(r.who(t, 1), start.Add(time.Hour+time.Nanosecond), attempts.Progress, attempts.Result)
	r.port.fail.Store(new(context.CancelFunc))
	leaves, _ := r.caller() // the binding is saved but not published when its caller leaves
	if a, err := r.Bind(leaves, command(2), "work_item", b); err != nil || a.Disposition != publication.Unresolved {
		t.Fatalf("bind: %+v %v", a, err)
	}
	if _, found, err := r.Load(ctx, tid("att", 1)); found || err != nil {
		t.Fatalf("a binding that is not published is there: %v", err)
	}
	r.works(t)
	if _, err := r.Bind(ctx, command(3), "work_item", b); err == nil {
		t.Fatal("an attempt has two bindings")
	}
	if alone := Types()[BindType]; alone.Shares() || alone.ForgetsRejections || Types()[AcceptType].Shares() {
		t.Error("a binding or a result may be published with others, or a binding's rejection forgotten")
	}
	if err := errors.Join(r.db.Copy(ctx, filepath.Join(r.dir, "later")), r.db.Close()); err != nil {
		t.Fatal(err)
	}
	r = open(t, r.dir, "later")
	got, found, err := r.Load(ctx, tid("att", 1))
	if err != nil || !found || !reflect.DeepEqual(got, b) {
		t.Fatalf("loaded %+v %t %v, want %+v", got, found, err, b)
	}
	if _, found, err := r.Load(ctx, tid("att", 2)); found || err != nil {
		t.Fatalf("another attempt's binding: %t %v", found, err)
	}
	raw, _ := json.Marshal(attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: tid("cmd", 10), Identity: r.who(t, 1), Status: "completed", Body: json.RawMessage("1")})
	for _, s := range []attempts.State{{Now: start, Generation: 7, Running: true}, {Now: b.Expires, Generation: 7, Running: true}, {Now: start, Generation: 8, Running: true}} {
		for _, p := range [][]byte{secret.Bytes(), []byte("wrong")} {
			if before, after := attempts.Decide(b, p, raw, s), attempts.Decide(got, p, raw, s); !reflect.DeepEqual(before, after) {
				t.Errorf("decided %+v before and %+v after", before, after)
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(r.dir, "*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err != nil || bytes.Contains(b, secret.Bytes()) {
			t.Errorf("%s holds the secret (%v)", f, err)
		}
	}
}

// A caller that lost the answer, and perhaps the secret too, learns whether this binding is saved.
func TestARepeatedBindIsTheSameOrRefused(t *testing.T) {
	r := begin(t)
	_, b := attempts.Bind(r.who(t, 1), start, attempts.Result)
	_, secret := attempts.Bind(r.who(t, 1), start, attempts.Result)
	attempt := b
	attempt.Attempt = tid("att", 2)
	for n, sent := range []attempts.Binding{b, b, secret, attempt, b} {
		a, err := r.Bind(ctx, command(2), "work_item", sent)
		if same := n < 2 || n == 4; same != (err == nil && a.Disposition == publication.Released) || !same && !errors.Is(err, publication.ErrConflict) {
			t.Errorf("binding %d: %+v %v", n, a, err)
		}
	}
}

// changed is a copy of the database after one more statement.
func (r *rig) changed(t *testing.T, name, statement string) *store.View {
	t.Helper()
	path := filepath.Join(r.dir, name)
	copied := r.db.Copy(ctx, path)
	file, opened := sql.Open("sqlite", path)
	_, ran := file.Exec(statement)
	v, err := store.OpenView(ctx, path)
	if err = errors.Join(copied, opened, ran, file.Close(), err); err != nil {
		t.Fatal(err)
	}
	return v
}

// A binding that isn't whole is an error, never a missing binding or one with an empty value.
func TestABrokenBindingIsAnError(t *testing.T) {
	r := begin(t)
	var secrets [2]attempts.Secret
	for n := range secrets {
		secret, b := attempts.Bind(r.who(t, n+1), start.In(time.FixedZone("x", 3600)), attempts.Result)
		if _, err := r.Bind(ctx, command(n+10), "requirement", b); err == nil {
			t.Fatal("a Work Item is bound as another kind")
		}
		secrets[n] = secret
		if a, err := r.Bind(ctx, command(n+2), "work_item", b); err != nil || a.Disposition != publication.Released {
			t.Fatalf("bind: %+v %v", a, err)
		}
	}
	review, _ := store.Canonical(fixture(t, "review_result", 0, tid("rvr", 1), map[string]any{"attempt": at("worker_attempt", "att"),
		"provenance": map[string]any{"actor": at("actor", "act"), "causation": at("command_result", "cmd"), "application_sequence": 1}}))
	const set, end = "UPDATE record_content SET bytes = CAST(", " AS BLOB) WHERE kind = 'attempt_binding'"
	const ofAttempt = " AS BLOB) WHERE kind = 'worker_attempt'"
	for i, change := range []string{set + "substr(bytes, 1, 40)" + end, set + "json_remove(bytes, '$.expires')" + end, set + "json_set(bytes, '$.secret_digest', 'aa')" + end,
		set + "json_set(bytes, '$.attempt.id', '" + tid("att", 2) + "')" + end, set + "(SELECT bytes FROM record_content WHERE kind = 'work_item')" + end, set + "'" + string(review) + "'" + end,
		"DELETE FROM record_content WHERE kind = 'attempt_binding'", "DELETE FROM record_revision WHERE kind = 'attempt_binding'",
		"UPDATE attempt_binding SET revision = 2, result_command_id = 'lost', result_digest = 'lost', result_size = 1", "DELETE FROM record_content WHERE kind = 'worker_attempt'", // from this one on, the binding is whole
		set + "json_remove(bytes, '$.route')" + ofAttempt, set + "json_remove(bytes, '$.state')" + ofAttempt,
		set + "json_set(bytes, '$.id', '" + tid("att", 2) + "')" + ofAttempt, set + "(SELECT bytes FROM record_content WHERE kind = 'work_item')" + ofAttempt} {
		v := r.changed(t, fmt.Sprint("broken", i), change)
		k := Keeper{Published: query.New(v), Generation: 7, Now: time.Now}
		raw, whole, _ := v.Binding(ctx, tid("att", 1))
		_, _, accept := k.Accept(ctx, tid("att", 1), secrets[0].Bytes(), nil, true)
		if arrived := k.Arrived(ctx, tid("att", 1), secrets[0].Bytes(), nil); accept == nil || arrived == nil {
			t.Errorf("%s: a message is judged: %v %v", change, accept, arrived)
		}
		_, ended := k.Ended(ctx, tid("att", 1))
		if got, found, err := k.Load(ctx, tid("att", 1)); i >= 9 && err == nil && ended == nil {
			continue
		} else if err == nil || ended == nil || found || whole && raw == nil || !strings.Contains(err.Error(), tid("att", 1)) {
			t.Errorf("%s: %+v %t %v", change, got, found, err)
		}
		v.Discard()
		_, _, err := k.Load(ctx, tid("att", 1))
		if _, _, e := k.Accept(ctx, tid("att", 1), nil, r.message(t, 10, `1`), true); err == nil || e == nil {
			t.Error("a copy that can't be read has no binding")
		}
	}
}
