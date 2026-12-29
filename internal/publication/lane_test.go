package publication

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

// lane opens a lane on what the rig's database holds.
func (r *rig) lane(t *testing.T) *Lane {
	t.Helper()
	l, err := New(context.Background(), r.db, r.port, r.snap, r.dir)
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

func TestNewReadsWhatIsCommittedOrFails(t *testing.T) {
	r := start(t)
	r.commit(t, 1)
	for n := range 2 { // the position is read first, and then what is committed after it
		if l, err := New(context.Background(), &failing{r.db, n + 1}, r.port, r.snap, r.dir); !errors.Is(err, os.ErrClosed) || l != nil {
			t.Fatalf("read %d fails: %v", n+1, err)
		}
	}
}

func TestNewRefusesAnotherPosition(t *testing.T) {
	r, other := start(t), start(t)
	if err := r.pub.publish(context.Background(), r.commit(t, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), other.db, other.port, r.snap, other.dir); !errors.Is(err, ErrBehind) {
		t.Fatalf("a database behind the published position: %v", err)
	}
}
