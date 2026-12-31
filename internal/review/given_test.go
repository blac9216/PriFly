//go:build linux

package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

// breaks is a context that is over the n-th time that it is asked, and only then. So one read fails, and the next ones don't.
type breaks struct {
	context.Context
	n atomic.Int32
}

func (b *breaks) Err() error { return context.Canceled }

func (b *breaks) Done() <-chan struct{} {
	over := make(chan struct{})
	if b.n.Add(-1) == 0 {
		close(over)
	}
	return over
}

func TestWhatAReviewIsGiven(t *testing.T) {
	t.Parallel()
	r := sits(t)
	follow := r.with(tid("fnd", 1), object{"id": tid("fnd", 2), "revision": json.Number("0"), "proposal": "FOLLOW_UP"})
	r.put(follow, r.with(tid("fnd", 1), object{"proposal": "PLANNING_CHANGE", "links": list{exact("work_item", wi, 1)}}))
	c := r.with(tid("cnd", 1), nil)
	fails, holds := map[string]error{}, [][]byte{} // the certificate
	is := func(name string, have, want any) error {
		if have != want {
			t.Errorf("%s is asked about %v", name, have)
		}
		return fails[name]
	}
	attempt := r.handed()
	reader := Reader{
		Shown: func(_ context.Context, _ *store.View, item, commit string) (int64, string, error) {
			return 12, "prifly/wi-1", is("Shown", item+commit, wi+c["commit"].(string))
		},
		Protected: func(_ context.Context, _ *store.View, of candidate.Candidate) ([]string, error) {
			return []string{"the suite"}, is("Protected", of.ID+of.Tree, tid("cnd", 1)+c["tree"].(string))
		},
		Contents: func(_ context.Context, _ *store.View, id string) (string, error) {
			return "x", is("Contents", id, attempt)
		},
	}
	given := func(ctx context.Context) (g Given, err error) {
		r.DB.Published.Read(func(v *store.View) (err error) { holds, err = v.Unsettled(ctx, wi); return err })
		err = r.DB.Published.Read(func(v *store.View) (err error) { g, err = reader.Given(ctx, v, attempt); return err })
		return g, err
	}
	g, err := given(ctx)
	want := Given{Contents: "x", Subject: r.given.Subject, Branch: "prifly/wi-1", Obligations: []string{"O1", "O2", tid("req", 1), tid("cst", 1)}, Conditions: conditions,
		Evidence: []store.Ref{{Kind: "verification_evidence", ID: tid("evd", 1), Revision: 1}}, Prior: []store.Ref{{Kind: "finding", ID: tid("fnd", 1), Revision: 2}}, Again: []string{"the suite", "internal/store/record_test.go", "internal/store/testdata/"}}
	want.Quality, want.Attacks, _, _ = Checklists()
	if err != nil || len(holds) != 0 || len(g.Conditions) != 3 || !reflect.DeepEqual(g, want) {
		t.Errorf("%v %s\n%+v\nand not\n%+v", err, holds, g, want)
	}
	for n, done := int32(1), false; !done; n++ { // what a read would have shown isn't left out if it fails
		c := &breaks{Context: ctx}
		c.n.Store(n)
		g, err := given(c)
		if done = c.n.Load() > 0; err == nil && !reflect.DeepEqual(g, want) {
			t.Errorf("read %d: %+v", n, g)
		}
	}
	for _, name := range []string{"Shown", "Protected", "Contents"} {
		fails = map[string]error{name: errors.New(name + " is away")}
		if _, err := given(ctx); !errors.Is(err, fails[name]) {
			t.Error(name, err)
		}
	}
	// Judge asks for all of it.
	reader.Contents = func(context.Context, *store.View, string) (string, error) { return r.given.Contents, nil }
	shown, looks := reader.Shown, 0
	reader.Shown = func(ctx context.Context, v *store.View, item, commit string) (int64, string, error) {
		if looks++; looks == 1 {
			return 0, "", fmt.Errorf("no pull request on record: %w", candidate.ErrNotYet)
		}
		return shown(ctx, v, item, commit)
	}
	r.Judge.Given = reader.Given
	if _, err := r.Judge.Judge(ctx, attempt); !errors.Is(err, candidate.ErrNotYet) { // which app.Results asks again
		t.Error("it is judged at once:", err)
	}
	v, err := r.Judge.Judge(ctx, attempt)
	if looks != 2 {
		t.Error("it is judged after", looks, "looks")
	}
	if err != nil || !slices.Contains(v.Missing, fmt.Sprintf("nothing is said of condition %q", conditions[1])) || !slices.Contains(v.Missing, `the Reviewer has to run "the suite" itself`) {
		t.Errorf("%+v %v", v, err)
	}
}
