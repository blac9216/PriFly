//go:build linux

package workerdocker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

type rig struct {
	*Keeper
	db       *attempttest.DB
	attempts *saved.Keeper
	commands int
}

func (r *rig) command() store.Command {
	r.commands++
	return attempttest.Command(100 + r.commands)
}

func att(n int) string { return attempttest.ID("att", n) }

var settings = strings.Repeat("1", 64)

// made is the ID that the engine gives to the container of attempt n.
func made(n int) string { return strings.Repeat(fmt.Sprint(n), 64) }

// begin is a database whose attempts 3 to 6 are launched as far as their container. 5 may not use Docker.
func begin(t *testing.T) *rig {
	t.Helper()
	types := saved.Types()
	for name, kind := range Types() {
		types[name] = kind
	}
	db := attempttest.Admitted(t, types)
	actor := attempttest.ID("act", 1)
	r := &rig{&Keeper{db.Lane, db.Published, 7, actor}, db, &saved.Keeper{Lane: db.Lane, Published: db.Published, Generation: 7, Actor: actor, Now: time.Now}, 0}
	for n := 3; n <= 6; n++ {
		_, b := attempts.Bind(db.Who(t, n), attempttest.Start, attempts.Result)
		_, err := r.attempts.Claim(ctx, r.command(), "work_item", b, saved.Users{First: 20001, Last: 20099})
		must(t, err)
		keeps := []string{"work/x", Uses}
		if n == 5 {
			keeps = keeps[:1]
		}
		_, err = r.attempts.Step(ctx, r.command(), att(n), "CREATE_ARMED", saved.Said{Keeps: keeps, Create: &saved.Create{Name: "n", Labels: []string{"l"}, Settings: settings}})
		must(t, err)
	}
	return r
}

// create asks for a container of attempt n, and wants this error.
func (r *rig) create(t *testing.T, n int, name string, want error) Container {
	t.Helper()
	c, err := r.Create(ctx, att(n), "engine-1", name, settings)
	if !errors.Is(err, want) {
		t.Errorf("%s of attempt %d: %v, want %v", name, n, err, want)
	}
	return c
}

// step saves c's next step, and wants this error.
func (r *rig) step(t *testing.T, c *Container, name string, want error) {
	t.Helper()
	container := ""
	if name != "RETIRED" {
		container = strings.Repeat(c.Attempt.ID[len(c.Attempt.ID)-1:], 64)
	}
	next, err := r.Step(ctx, *c, name, container)
	if !errors.Is(err, want) {
		t.Errorf("%s: %v, want %v", name, err, want)
	} else if err == nil {
		*c = next
	}
}

// Whether something may be made or started is decided by what is saved of the attempt. What was seen, or is gone, is saved in any case.
func TestWhatMayBeArmed(t *testing.T) {
	r := begin(t)
	r.create(t, 5, "a", ErrClosed)  // it may not use Docker
	r.create(t, 7, "a", ErrClosed)  // nobody claimed it
	r.create(t, 23, "a", ErrClosed) // cancelled
	first, seen := r.create(t, 3, "a", nil), r.create(t, 3, "b", nil)
	old := first
	r.step(t, &first, "START_ARMED", store.ErrStep)
	r.step(t, &first, "CREATE_OBSERVED", nil)
	r.step(t, &first, "START_ARMED", nil)
	r.step(t, &first, "START_ARMED", nil) // a restart
	want := Container{"worker_container", 1, first.ID, 4, Owner{"worker_attempt", att(3)}, 7, "engine-1", "a", settings, made(3), "START_ARMED"}
	if all, err := r.Live(ctx); err != nil || len(all) != 2 || first != want || all[0] != want && all[1] != want {
		t.Errorf("%+v %v, want %+v", all, err, want)
	}
	for _, generation := range []int64{6, 8} {
		r.Generation = generation
		r.create(t, 3, "c", ErrClosed)
		r.step(t, &first, "START_ARMED", ErrClosed)
	}
	r.Generation = 7
	_, err := r.attempts.Cancel(ctx, r.command(), att(3), "enough")
	must(t, err)
	r.create(t, 3, "c", ErrClosed)
	r.step(t, &first, "START_ARMED", ErrClosed)
	r.step(t, &seen, "RETIRED", nil)
	r.step(t, &old, "RETIRED", nil) // whoever asks doesn't know the last steps
	r.step(t, &old, "RETIRED", store.ErrStep)
	if all, err := r.Live(ctx); err != nil || len(all) != 0 || old.Revision != 5 || old.Container != made(3) {
		t.Error(all, err, old)
	}
	ended := r.create(t, 6, "a", nil)
	_, err = r.attempts.Close(ctx, r.command(), att(6), "CREATE_ARMED")
	must(t, err)
	_, err = r.attempts.End(ctx, r.command(), att(6), "")
	must(t, err)
	r.create(t, 6, "b", ErrClosed)
	r.step(t, &ended, "CREATE_OBSERVED", nil)
	if _, err := r.Step(ctx, Container{ID: attempttest.ID("wct", 9), Attempt: ended.Attempt}, "RETIRED", ""); !errors.Is(err, store.ErrStep) {
		t.Error("a container that nobody armed: ", err)
	}
}

// Each attempt has its own names and its own number of containers. One that is gone doesn't count.
func TestHowManyAnAttemptHas(t *testing.T) {
	r := begin(t)
	first := r.create(t, 3, "a", nil)
	r.create(t, 3, "a", ErrName)
	for n := range 7 { // it may have 8
		r.create(t, 3, fmt.Sprint("b", n), nil)
	}
	r.create(t, 3, "c", ErrMost)
	r.create(t, 4, "a", nil)
	r.step(t, &first, "RETIRED", nil)
	r.create(t, 3, "a", nil)
	r.create(t, 3, "c", ErrMost)
}

// A step that isn't published counts as not saved, so nobody asks the engine.
func TestAStepThatIsNotPublished(t *testing.T) {
	r := begin(t)
	c := r.create(t, 3, "a", nil)
	left, leave := context.WithCancel(ctx)
	r.db.Port.Fail.Store(&leave)
	if _, err := r.Step(left, c, "CREATE_OBSERVED", made(3)); err == nil {
		t.Error("it counts as saved")
	}
	if all, err := r.Live(ctx); err != nil || len(all) != 1 || all[0] != c {
		t.Error(all, err)
	}
}

// At the storage limit nothing more is made or started, and what is there can be cleaned up.
func TestAtTheStorageLimit(t *testing.T) {
	r := begin(t)
	made, gone := r.create(t, 3, "a", nil), r.create(t, 3, "b", nil)
	r.db.Port.Full.Store(true)
	r.create(t, 3, "c", publication.ErrStorageFull)
	r.step(t, &made, "CREATE_OBSERVED", nil)
	r.step(t, &made, "START_ARMED", publication.ErrStorageFull)
	r.step(t, &gone, "RETIRED", nil)
	if all, err := r.Live(ctx); err != nil || len(all) != 1 || all[0] != made || made.Step != "CREATE_OBSERVED" {
		t.Error(all, err)
	}
}
