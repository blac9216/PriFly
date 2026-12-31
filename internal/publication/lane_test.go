package publication

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// lane opens a lane on what the rig's database holds.
func (r *rig) lane(t *testing.T) *Lane {
	t.Helper()
	l, err := New(context.Background(), r.db, r.port, r.snap, types, 7, r.dir, r.purse)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAnUnpublishedGroupHoldsTheLane(t *testing.T) {
	r, ctx, lost := start(t), context.Background(), errors.New("no reply")
	l := r.lane(t)
	if _, _, holds := l.Pending(); holds || l.Retry(ctx) != nil || len(r.port.groups) != 0 || len(l.turn) != 0 {
		t.Fatal("an empty lane is held, or publishes")
	}
	r.commit(t, 1)
	l = r.lane(t) // as after a restart
	r.port.set(func(Group) error { return lost })
	for range 2 {
		if err := l.Retry(ctx); !errors.Is(err, lost) {
			t.Fatal(err)
		}
		if g, failed, holds := l.Pending(); !holds || !errors.Is(failed, lost) || !reflect.DeepEqual(g, Group{1, 1, []string{tid("cmd", 1)}}) || len(l.turn) != 1 {
			t.Fatalf("pending %+v %v %t", g, failed, holds)
		}
	}
	r.port.set(nil)
	p, calls := l.pending, len(r.port.groups)
	l.dir = filepath.Join(r.dir, "missing") // it is published now, but can't be shown
	for range 2 {
		if err := l.Retry(ctx); !errors.Is(err, os.ErrNotExist) || l.pending != p || len(l.turn) != 1 || r.shows(t) != "sequence 0, project 0, 0 events" {
			t.Fatalf("not shown: %v", err)
		}
		if _, failed, _ := l.Pending(); !errors.Is(failed, os.ErrNotExist) {
			t.Fatalf("the last error isn't kept: %v", failed)
		}
	}
	l.dir = r.dir
	if err := l.Retry(ctx); err != nil || len(r.port.groups) != calls+1 || r.shows(t) != "sequence 1, project 1, 1 events" {
		t.Fatal(err)
	}
	<-p.done
	if _, _, holds := l.Pending(); holds || len(l.turn) != 0 {
		t.Fatal("a published group still holds the lane")
	}
}

func TestOneAttemptRunsAtATime(t *testing.T) {
	r := start(t)
	r.commit(t, 1)
	l, entered, let, done := r.lane(t), make(chan bool), make(chan bool), make(chan error)
	r.port.set(func(Group) error { entered <- true; <-let; return nil })
	go func() { done <- l.Retry(context.Background()) }()
	<-entered
	if err := l.Retry(context.Background()); err != nil || len(r.port.groups) != 1 {
		t.Fatalf("a second attempt beside the first: %v", err)
	}
	let <- true
	if err := <-done; err != nil || r.shows(t) != "sequence 1, project 1, 1 events" {
		t.Fatal(err)
	}
}

func TestAnAttemptEndsWithItsCaller(t *testing.T) {
	r := start(t)
	r.commit(t, 1)
	l := r.lane(t)
	ctx, stop := context.WithCancel(context.Background())
	r.port.set(func(Group) error { stop(); return nil }) // proved, and then the caller leaves
	// The second time the group must still be known as proved.
	for range 2 {
		if err := l.Retry(ctx); !errors.Is(err, context.Canceled) || len(r.port.groups) != 1 || len(l.turn) != 1 || r.shows(t) != "sequence 0, project 0, 0 events" {
			t.Fatalf("a caller that left: %v, readers see %s", err, r.shows(t))
		}
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "published-1*")); len(left) != 0 {
		t.Fatalf("copied for a caller that left: %v", left)
	}
	if err := l.Retry(context.Background()); err != nil || len(r.port.groups) != 1 || r.shows(t) != "sequence 1, project 1, 1 events" {
		t.Fatalf("the next attempt: %v, readers see %s", err, r.shows(t))
	}
	r.commit(t, 2)
	if err := r.lane(t).Retry(ctx); !errors.Is(err, context.Canceled) || len(r.port.groups) != 1 {
		t.Fatalf("the port doesn't learn that the caller left: %v", err)
	}
}

// failing is a database that can't be read from the nth read on.
type failing struct {
	Local
	n int
}

func (f *failing) After(ctx context.Context, sequence int64) ([]store.Pending, error) {
	if f.n--; f.n <= 0 {
		return nil, os.ErrClosed
	}
	return f.Local.After(ctx, sequence)
}

func (*failing) Wrote(context.Context, int64) (store.Size, error) { return store.Size{}, os.ErrClosed }

func TestNewReadsWhatIsCommittedOrFails(t *testing.T) {
	r := start(t)
	r.commit(t, 1)
	for n := range 2 { // the position is read first, and then what is committed after it
		if l, err := New(context.Background(), &failing{r.db, n + 1}, r.port, r.snap, types, 7, r.dir, r.purse); !errors.Is(err, os.ErrClosed) || l != nil {
			t.Fatalf("read %d fails: %v", n+1, err)
		}
	}
}

func TestNewRefusesAnotherPosition(t *testing.T) {
	r, other := start(t), start(t)
	if err := r.pub.publish(context.Background(), r.commit(t, 1), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), other.db, other.port, r.snap, types, 7, other.dir, other.purse); !errors.Is(err, ErrBehind) {
		t.Fatalf("a database behind the published position: %v", err)
	}
}

var types = map[string]Type{"project.change": {}, "result.accept": {ForgetsRejections: true}}

// line is a rig with its lane open.
type line struct {
	*rig
	lane *Lane
}

func begin(t *testing.T, r *rig) *line { return &line{r, r.lane(t)} }

// change decides on revision of a project.
func change(n int, revision int64) Decide {
	return func(*store.View) (store.Write, error) { return project(n, revision), nil }
}

func reject(n int, reason string) Decide {
	return func(*store.View) (store.Write, error) {
		return store.Write{Rejected: &store.Rejection{Reason: reason, Detail: "d", NextAction: "refresh"}, Events: []store.Event{{ID: tid("evt", n),
			Type: "command.rejected", TypeVersion: 1, Subject: store.Ref{Kind: "command_result", ID: tid("cmd", n), Revision: 1}}}}, nil
	}
}

// want counts the changed records without a policy, which only comes along with the project that names it.
func want(t *testing.T, a Answer, d Disposition, seq int64, changed int) {
	t.Helper()
	counted := slices.DeleteFunc(slices.Clone(a.Changed), func(r store.Ref) bool { return r.Kind == "policy" })
	if a.Disposition != d || a.Sequence != seq || a.Generation != 7 || len(counted) != changed || (a.Rejection != nil) != (d == Rejected || d == Declined) {
		t.Fatalf("answer %+v, want %s at %d with %d changed", a, d, seq, changed)
	}
}

// bg is a caller that waits, and gone one that is out of time.
var (
	bg      = context.Background()
	gone, _ = context.WithDeadline(bg, time.Unix(0, 0))
)

func (r *line) sees(t *testing.T, want string) {
	t.Helper()
	if s := r.shows(t); s != want {
		t.Fatalf("readers see %s, not %s", s, want)
	}
}

// submit submits c. If an error is given, the lane must refuse with it, and give no answer.
func (r *line) submit(t *testing.T, ctx context.Context, c store.Command, d Decide, refused ...error) Answer {
	t.Helper()
	a, err := r.lane.Submit(ctx, c, d)
	if !errors.Is(err, append(refused, nil)[0]) || err != nil && !reflect.DeepEqual(a, Answer{}) {
		t.Fatalf("%+v %v, want error %v", a, err, refused)
	}
	return a
}

// unclear is a database whose commit reports an error, after it took effect or instead of it.
type unclear struct {
	*store.DB
	took bool
}

func (u unclear) Write(ctx context.Context, w store.Write) (store.Stored, error) {
	if w.Command.Target != nil {
		return store.Stored{}, store.ErrReference
	}
	if u.took {
		_, _ = u.DB.Write(ctx, w)
	}
	return store.Stored{}, store.ErrUnclear
}

func TestReleasesOnlyWhatIsPublished(t *testing.T) {
	r := begin(t, start(t))
	want(t, r.submit(t, bg, command(1, "project.change", "a"), change(1, 1)), Released, 1, 2)
	lost := errors.New("no reply")
	ctx, stop := context.WithCancel(bg)
	r.port.set(func(Group) error { stop(); return lost })
	want(t, r.submit(t, ctx, command(2, "project.change", "b"), change(2, 2)), Unresolved, 1, 0)
	for failed := error(nil); !errors.Is(failed, lost); _, failed, _ = r.lane.Pending() {
		time.Sleep(time.Millisecond) // the lane's own attempt may still run
	}
	r.sees(t, "sequence 1, project 1, 1 events")
	// N+1 does not enter: nothing is committed or decided, and the same ID may come back.
	decided := false
	want(t, r.submit(t, gone, command(3, "project.change", "c"), func(*store.View) (store.Write, error) { decided = true; return store.Write{}, nil }), Unresolved, 1, 0)
	if _, found, _ := r.db.Result(bg, tid("cmd", 3)); found || decided {
		t.Fatal("a third command entered a held lane")
	}
	want(t, r.submit(t, gone, command(2, "project.change", "b"), nil), Unresolved, 1, 0)
	want(t, r.submit(t, bg, command(1, "project.change", "a"), nil), Released, 1, 2)
	another := command(2, "project.change", "b")
	another.Actor = tid("act", 2)
	r.submit(t, gone, command(2, "project.change", "x"), nil, ErrConflict)
	r.submit(t, gone, another, nil, ErrConflict) // while the first still waits
	waiting := make(chan Answer)
	go func() { waiting <- r.submit(t, bg, command(3, "project.change", "c"), change(3, 3)) }()
	r.port.set(nil)
	if err := r.lane.Retry(bg); err != nil {
		t.Fatal(err)
	}
	want(t, <-waiting, Released, 3, 2)
	want(t, r.submit(t, bg, command(2, "project.change", "b"), nil), Released, 3, 2) // the sequence published now
	r.submit(t, bg, command(1, "project.change", "x"), nil, ErrConflict)
	r.submit(t, bg, another, nil, ErrConflict)
	for c, is := range map[*store.Command]bool{&another: false, new(command(2, "project.change", "b")): true} {
		if saved, err := r.lane.Saved(bg, *c); saved != is || err != nil {
			t.Errorf("the command of %s is saved: %t %v", c.Actor, saved, err)
		}
	}
	r.sees(t, "sequence 3, project 3, 3 events")
}

func TestRejections(t *testing.T) {
	r := begin(t, start(t))
	aimed := command(1, "project.change", "a")
	aimed.Target = &store.Ref{Kind: "project", ID: tid("prj", 1), Revision: 1}
	aimed.Cause = &store.Ref{Kind: "command_result", ID: tid("cmd", 9)}
	r.submit(t, bg, aimed, reject(1, "STALE_REVISION"), store.ErrReference) // only a target may be missing
	aimed.Cause = nil
	a := r.submit(t, bg, aimed, reject(1, "STALE_REVISION"))
	if want(t, a, Rejected, 1, 0); a.Rejection.NextAction != "refresh" {
		t.Fatalf("%+v", a)
	}
	want(t, r.submit(t, bg, command(1, "project.change", "a"), change(1, 1)), Rejected, 1, 0) // final, whatever has changed
	want(t, r.submit(t, bg, command(2, "result.accept", "a"), reject(2, "ABSENT_CAPACITY")), Declined, 1, 0)
	want(t, r.submit(t, bg, command(2, "result.accept", "a"), change(2, 1)), Released, 2, 2)
	aimed.ID, aimed.Target.Revision = tid("cmd", 3), 9 // not stored
	r.submit(t, bg, aimed, change(3, 2), store.ErrReference)
	r.submit(t, bg, aimed, func(*store.View) (store.Write, error) { return store.Write{}, os.ErrInvalid }, os.ErrInvalid)
	func() {
		defer func() {
			if recover() == nil || len(r.lane.turn) != 0 {
				t.Fatal("a panic is swallowed, or keeps the lane")
			}
		}()
		_, _ = r.lane.Submit(bg, aimed, func(*store.View) (store.Write, error) { panic("cannot decide") })
	}()
	if _, err := r.lane.Submit(bg, command(3, "other", "a"), nil); err == nil {
		t.Fatal("an unknown type is accepted")
	}
	aimed.Target.Revision = 1
	want(t, r.submit(t, bg, aimed, reject(3, "STALE_REVISION")), Rejected, 3, 0)
	for n, stored := range map[int]bool{1: false, 3: true} { // whether its target is
		if s, _, err := r.db.Result(bg, tid("cmd", n)); strings.Contains(string(s.Result), `"target"`) != stored {
			t.Fatalf("command %d is saved as %s %v", n, s.Result, err)
		}
	}
}

// A caller that stops waiting always learns that the outcome is unresolved, wherever its command is.
func TestACallerThatStopsWaiting(t *testing.T) {
	r := begin(t, start(t))
	want(t, r.submit(t, gone, command(1, "project.change", "a"), change(1, 1)), Unresolved, 0, 0)
	ctx, stop := context.WithCancel(bg)
	want(t, r.submit(t, ctx, command(2, "project.change", "a"), func(*store.View) (store.Write, error) { stop(); return store.Write{}, ctx.Err() }), Unresolved, 0, 0)
	ctx, stop = context.WithCancel(bg)
	r.port.set(func(Group) error { stop(); return nil }) // it leaves, and its command is still published
	r.submit(t, ctx, command(1, "project.change", "a"), change(1, 1))
	want(t, r.submit(t, bg, command(1, "project.change", "a"), change(1, 1)), Released, 1, 2)
	// A reader that takes long holds up neither the lane nor another reader.
	_ = r.snap.Read(func(*store.View) error {
		want(t, r.submit(t, bg, command(2, "project.change", "b"), change(2, 2)), Released, 2, 2)
		r.sees(t, "sequence 2, project 2, 2 events")
		return nil
	})
}

// told is a context that says when somebody waits for its end.
type told struct {
	context.Context
	waits chan bool
}

func (c told) Done() <-chan struct{} { c.waits <- true; return c.Context.Done() }

func TestTheSameCommandAtOnce(t *testing.T) {
	r := begin(t, start(t))
	r.lane.turn <- struct{}{} // another caller sends the command first
	answers, left, waits := make(chan Answer), make(chan Answer), make(chan bool, 9)
	go func() { answers <- r.submit(t, told{bg, waits}, command(1, "project.change", "a"), nil) }()
	ctx, stop := context.WithCancel(bg)
	go func() { left <- r.submit(t, told{ctx, waits}, command(1, "project.change", "a"), nil) }()
	<-waits
	<-waits
	if err := r.lane.publish(bg, r.commit(t, 1), nil); err != nil {
		t.Fatal(err)
	}
	stop() // out of time while the lane is held, but the result is published
	want(t, <-left, Released, 1, 2)
	<-r.lane.turn
	r.lane.next()
	want(t, <-answers, Released, 1, 2)
	a, err := r.lane.wait(gone, command(1, "project.change", "a"), &pending{done: make(chan struct{})})
	if want(t, a, Released, 1, 2); err != nil {
		t.Fatal(err)
	}
	for i := range 10 { // and ten others behind it
		go func() {
			a := r.submit(t, bg, command(2, "project.change", "a"), change(2, 2))
			r.submit(t, bg, command(3+i, "project.change", "a"), reject(3+i, "STALE_REVISION"))
			answers <- a
		}()
	}
	for range 10 {
		if a := <-answers; a.Disposition != Released || len(a.Changed) != 2 {
			t.Fatalf("%+v", a)
		}
	}
	r.sees(t, "sequence 12, project 2, 12 events")
}

// A restart finishes the group that was committed, and shows nothing of it before.
func TestARestartFinishesItsPendingGroup(t *testing.T) {
	if dir := os.Getenv("LANE_KILLED"); dir != "" {
		r := begin(t, open(t, dir, &remote{answer: func(Group) error { return syscall.Kill(os.Getpid(), syscall.SIGKILL) }}))
		r.submit(t, bg, command(1, "project.change", "a"), change(1, 1))
	}
	r := begin(t, start(t))
	r.db.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestARestartFinishesItsPendingGroup$")
	cmd.Env = append(os.Environ(), "LANE_KILLED="+r.dir)
	if out, err := cmd.CombinedOutput(); err == nil || err.Error() != "signal: killed" {
		t.Fatalf("the child ended with %v: %s", err, out)
	}
	r = begin(t, open(t, r.dir, &remote{}))
	another := command(1, "project.change", "a")
	another.Actor = tid("act", 2)
	r.submit(t, gone, another, nil, ErrConflict)
	want(t, r.submit(t, gone, command(1, "project.change", "a"), nil), Unresolved, 0, 0)
	want(t, r.submit(t, gone, command(2, "project.change", "b"), nil), Unresolved, 0, 0)
	r.sees(t, "sequence 0, project 0, 0 events")
	if err := r.lane.Retry(bg); err != nil {
		t.Fatal(err)
	}
	db, err := r.db.Wrote(bg, 0)
	if want(t, r.submit(t, bg, command(1, "project.change", "a"), nil), Released, 1, 2); err != nil || db == (store.Size{}) || r.size != db {
		t.Fatalf("the ticket was asked for %+v, and the database says %+v, %v", r.size, db, err)
	}
}

// The command is saved with its group, so the ticket has to cover it, although the decision leaves it out.
func TestTheTicketCoversTheCommand(t *testing.T) {
	r, w := begin(t, start(t)), project(1, 1)
	w.Command.Correlation = strings.Repeat("c", 1<<20)
	c := w.Command
	most, err := w.Most()
	w.Command = store.Command{}
	want(t, r.submit(t, bg, c, func(*store.View) (store.Write, error) { return w, nil }), Released, 1, 2)
	if err != nil || r.size != most {
		t.Errorf("the ticket was asked for %+v, and the group with its command writes %+v: %v", r.size, most, err)
	}
}

// What was published before a restart needs no ticket again.
func TestARestartCountsOnlyThePendingGroup(t *testing.T) {
	r := begin(t, start(t))
	for n := 1; n <= 2; n++ {
		want(t, r.submit(t, bg, command(n, "project.change", "a"), change(n, int64(n))), Released, int64(n), 2)
	}
	r.commit(t, 3)
	if err := r.rig.lane(t).Retry(bg); err != nil {
		t.Fatal(err)
	}
	pending, err := r.db.Wrote(bg, 2)
	more, err2 := r.db.Wrote(bg, 1)
	if err := errors.Join(err, err2); err != nil || r.size != pending || pending == more {
		t.Errorf("the ticket was asked for %+v, the pending group wrote %+v, and with the one before it %+v: %v", r.size, pending, more, err)
	}
}

func TestAnUnclearCommitIsSettled(t *testing.T) {
	for _, took := range []bool{true, false} {
		r := begin(t, start(t))
		r.lane.db = unclear{r.db, took}
		a := r.submit(t, bg, command(1, "project.change", "a"), change(1, 1))
		if took {
			want(t, a, Released, 1, 2)
		} else {
			want(t, a, Unresolved, 0, 0)
		}
		r.back(t, 1) // the group kept its ticket until this was clear
		r.lane.db = r.db
		want(t, r.submit(t, bg, command(1, "project.change", "a"), change(1, 1)), Released, 1, 2)
	}
	r := begin(t, start(t)) // the second save, without the target, is the unclear one
	r.lane.db = unclear{r.db, true}
	aimed := command(1, "project.change", "a")
	aimed.Target = &store.Ref{Kind: "project", ID: tid("prj", 9), Revision: 1}
	want(t, r.submit(t, bg, aimed, reject(1, "STALE_REVISION")), Rejected, 1, 0)
	r.back(t, 1)
	r = begin(t, start(t)) // the database can't say yet whether the commit took effect
	r.lane.turn <- struct{}{}
	r.lane.pending = &pending{done: make(chan struct{})}
	if err := r.lane.Retry(gone); err == nil || len(r.lane.turn) != 1 {
		t.Fatalf("a commit that stays unclear: %v", err)
	}
	r.lane.mu.Lock() // while the group can't be cleared, nobody else may get the lane
	go r.lane.release(r.lane.pending)
	if time.Sleep(50 * time.Millisecond); len(r.lane.turn) != 1 {
		t.Fatal("the turn is given back before the group is cleared")
	}
	r.lane.mu.Unlock()
}

// A command that waits for room commits nothing and holds up nobody.
func TestNothingCommitsWithoutATicket(t *testing.T) {
	r, room, asked, decided := begin(t, start(t)), make(chan struct{}), make(chan bool, 9), 0
	set := func(take func() (*r2transport.Ticket, <-chan struct{}, error)) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.take = take
	}
	none := func() (*r2transport.Ticket, <-chan struct{}, error) { asked <- true; return nil, room, nil }
	set(none)
	ctx, stop := context.WithCancel(bg)
	left, waiting := make(chan Answer), make(chan Answer)
	go func() { left <- r.submit(t, ctx, command(1, "project.change", "a"), change(1, 1)) }()
	go func() {
		waiting <- r.submit(t, bg, command(2, "project.change", "a"), func(*store.View) (store.Write, error) { decided++; return project(2, 2), nil })
	}()
	<-asked
	<-asked
	stop()
	want(t, <-left, Unresolved, 0, 0)
	want(t, r.submit(t, bg, command(9, "result.accept", "a"), reject(9, "ABSENT_CAPACITY")), Declined, 0, 0) // it needs none
	if g, err := r.lane.committed(bg); err != nil || g.Last != 0 || len(r.port.groups) != 0 || len(asked) != 0 {
		t.Fatalf("committed %+v without a ticket: %v", g, err)
	}
	set(nil)
	want(t, r.submit(t, bg, command(1, "project.change", "a"), change(1, 1)), Released, 1, 2)
	close(room)
	want(t, <-waiting, Released, 2, 2)
	if r.back(t, 2); decided != 2 || r.port.paid[0] == r.port.paid[1] {
		t.Errorf("decided %d times, or two groups have one ticket", decided)
	}
	set(func() (*r2transport.Ticket, <-chan struct{}, error) { return nil, nil, os.ErrInvalid })
	r.submit(t, bg, command(3, "project.change", "a"), change(3, 3), os.ErrInvalid)
	set(func() (*r2transport.Ticket, <-chan struct{}, error) { return nil, nil, nil })
	r.submit(t, bg, command(3, "project.change", "a"), change(3, 3), noRoom(nil))
	r.submit(t, bg, command(3, "project.change", "a"), reject(3, "STALE_REVISION"), noRoom(nil)) // it would be published too
	set(nil)
	r.submit(t, bg, command(3, "project.change", "a"), change(3, 9), store.ErrRevision) // the save fails
	r.back(t, 3)
	want(t, r.submit(t, bg, command(3, "project.change", "a"), change(3, 3)), Released, 3, 2)
	r.back(t, 4)
}

// A group keeps its ticket until it is published. After a restart it needs a new one first.
func TestAGroupPaysWithItsOwnTicket(t *testing.T) {
	r, lost := start(t), errors.New("no reply")
	r.commit(t, 1)
	l := r.lane(t)
	l.db = &failing{r.db, 9}
	if err := l.Retry(bg); !errors.Is(err, os.ErrClosed) {
		t.Errorf("nobody knows what the group writes: %v", err)
	}
	l.db = r.db
	r.take = func() (*r2transport.Ticket, <-chan struct{}, error) { return nil, make(chan struct{}), nil }
	var none noRoom
	if err := l.Retry(bg); !errors.As(err, &none) || len(r.port.groups) != 0 || len(l.turn) != 1 {
		t.Fatalf("published without a ticket: %v", err)
	}
	r.take = nil
	r.port.set(func(Group) error { return lost })
	for range 2 {
		if err := l.Retry(bg); !errors.Is(err, lost) {
			t.Fatal(err)
		}
	}
	for _, times := range r.out {
		if times != 0 {
			t.Fatal("the ticket of a group that isn't published was given back")
		}
	}
	r.port.set(nil)
	if err := l.Retry(bg); err != nil || len(r.port.paid) != 3 || r.port.paid[0].First != r.port.paid[1].First || r.port.paid[0].First != r.port.paid[2].First {
		t.Fatalf("paid with %v: %v", r.port.paid, err)
	}
	r.back(t, 1)
}
