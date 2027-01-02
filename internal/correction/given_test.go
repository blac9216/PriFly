//go:build linux

package correction

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/store"
)

func hash(digit string) string { return strings.Repeat(digit, 40) }

// begun is the commit that the work of attempt 1 began on. The plan was made on another one.
var begun = hash("7")

// toldTo is what an attempt was given, from its records.
func (r *rig) toldTo(id string) (g Given, err error) {
	return g, r.Published.Read(func(v *store.View) (err error) { g, err = GivenTo(ctx, v, id); return err })
}

func (r *rig) wants(id, base, before, from string) {
	r.Helper()
	want := Given{Item: wi, Candidate: gittransport.Candidate{Base: base, Before: before, Paths: []string{"src/", "go.mod"}}, From: from}
	if got, err := r.toldTo(id); err != nil || !reflect.DeepEqual(got, want) {
		r.Errorf("%+v, want %+v: %v", got, want, err)
	}
}

// envelope saves the envelope that Work Item 1 names, and then a later one, which nobody gave to it.
func (r *rig) envelope() {
	r.Helper()
	id := tid("ien", 7)
	r.put(r.first("implementation_envelope", 0, id, object{"paths": list{"src/", "go.mod"}}))
	r.put(r.with(id, object{"paths": list{"elsewhere/"}}))
	r.put(r.with(wi, object{"implementation_envelope": exact("implementation_envelope", id, 1)}))
}

func TestWhatTheSameWorkIsGiven(t *testing.T) {
	s := starts(begin(t), baseline)
	s.envelope()
	s.wants(att1, begun, "", begun)
	s.judged(1, candidate.Incomplete)
	id := s.begins(Again, att1, att1)
	s.wants(id, begun, "", begun)
}

// Nothing starts, and nothing is read, without the commit that the work began on.
func TestTheCommitIsMissing(t *testing.T) {
	s := starts(begin(t), baseline)
	s.envelope()
	s.judged(1, candidate.Incomplete)
	s.put(s.with(att1, object{"base": nil}))
	s.refuses(candidate.ErrInputs)
	if _, err := s.toldTo(att1); !errors.Is(err, candidate.ErrInputs) {
		t.Error(err)
	}
	if _, err := s.toldTo(tid("att", 99)); err == nil {
		t.Error("nobody saved it")
	}
}

// A candidate that nobody could check may have no commit, and then no folder can be made from it.
func TestItGoesOnFromNoCommit(t *testing.T) {
	s := starts(begin(t), baseline)
	s.envelope()
	s.judged(1, candidate.Incomplete)
	s.put(s.with(att1, object{"inputs": list{exact("candidate", tid("cnd", 1), 1)}}))
	if _, err := s.toldTo(att1); !errors.Is(err, candidate.ErrInputs) {
		t.Error(err)
	}
}

// failsOnce is a context that is over only when it is asked the nth time.
type failsOnce struct {
	context.Context // is over
	n               atomic.Int32
}

func (c *failsOnce) Done() <-chan struct{} {
	return map[bool]<-chan struct{}{true: c.Context.Done()}[c.n.Add(-1) == 0]
}

// A correction goes on from the candidate's commit, and is compared with the candidate's base. That isn't the one that the attempt
// before it began on, if Factory joined the candidate with a newer target.
func TestWhatACorrectionIsGiven(t *testing.T) {
	s := starts(asks(t), baseline)
	s.envelope()
	id, err := s.Start(ctx, wi)
	if err != nil {
		t.Fatal(err)
	}
	s.wants(id, hash("e"), hash("a"), hash("a"))
	// Whichever read fails, that is the error. It isn't taken for something that isn't saved, and nothing is left out.
	whole, err := s.toldTo(id)
	if err != nil {
		t.Fatal(err)
	}
	over, cancel := context.WithCancel(ctx)
	cancel()
	for c, n := (&failsOnce{Context: over}), int32(1); c.n.Load() <= 0; n++ { // until it isn't asked that often
		c.n.Store(n)
		var got Given
		err := s.Published.Read(func(v *store.View) (err error) { got, err = GivenTo(c, v, id); return err })
		if errors.Is(err, candidate.ErrInputs) || errors.Is(err, sql.ErrNoRows) || err == nil && !reflect.DeepEqual(got, whole) {
			t.Errorf("after failure %d: %+v, %v", n, got, err)
		}
	}
}

// What a step names comes first.
func TestTheCommitThatAStepNames(t *testing.T) {
	s := starts(begin(t), baseline)
	of := candidate.Candidate{Base: hash("b")}
	for want, step := range map[string]Step{hash("c"): {Target: hash("c"), Of: of, Pattern: att1}, hash("b"): {Of: of, Pattern: att1}, begun: {Pattern: att1}} {
		if _, got, err := s.planned(step); got != want || err != nil {
			t.Errorf("%q, want %q: %v", got, want, err)
		}
	}
}

// refs is what attempt 1 was given, as a step names it.
var refs = []store.Ref{{Kind: "verification_plan", ID: tid("vpl", 1), Revision: 1}, {Kind: "delivery_baseline", ID: tid("dbl", 1), Revision: 1}, {Kind: "phase_release", ID: tid("phr", 1), Revision: 1},
	{Kind: "planning_record", ID: tid("plr", 1), Revision: 1}}

// Its plan records are those of the attempt that it follows, or a step's own.
func TestThePlanOfAStep(t *testing.T) {
	s := starts(begin(t), baseline)
	for what, one := range map[string]Step{"a first attempt": {Plan: refs, Target: begun}, "a later one": {Pattern: att1}} {
		if all, on, err := s.planned(one); !slices.Equal(all, refs) || on != begun || err != nil {
			t.Error(what, all, on, err)
		}
	}
	s.put(s.with(att1, object{"inputs": list{exact(refs[0].Kind, refs[0].ID, 1), exact(refs[1].Kind, refs[1].ID, 1)}}))
	for what, one := range map[string]struct {
		Step
		want error
	}{"a first attempt without a release": {Step{Plan: refs[:2], Target: begun}, candidate.ErrNotYet}, "with a release alone": {Step{Plan: refs[:3], Target: begun}, nil},
		"with a planning record alone": {Step{Plan: append(refs[:2:2], refs[3]), Target: begun}, nil}, "a later attempt needs neither": {Step{Pattern: att1}, nil}} {
		if err := s.Published.Read(func(v *store.View) error { _, _, err := given(ctx, v, one.Step); return err }); !errors.Is(err, one.want) {
			t.Error(what, err)
		}
	}
	if err := s.Published.Read(func(v *store.View) error { _, err := Planned(ctx, v, tid("att", 99)); return err }); err == nil {
		t.Error("what nobody saved has a plan")
	}
}
