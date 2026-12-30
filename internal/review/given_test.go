//go:build linux

package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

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
	given := func() (g Given, err error) {
		r.DB.Published.Read(func(v *store.View) (err error) { holds, err = v.Unsettled(ctx, wi); return err })
		err = r.DB.Published.Read(func(v *store.View) (err error) { g, err = reader.Given(ctx, v, attempt); return err })
		return g, err
	}
	g, err := given()
	want := Given{Contents: "x", Subject: r.given.Subject, Branch: "prifly/wi-1", Obligations: []string{"O1", "O2", tid("req", 1), tid("cst", 1)}, Conditions: conditions,
		Evidence: []store.Ref{{Kind: "verification_evidence", ID: tid("evd", 1), Revision: 1}}, Prior: []store.Ref{{Kind: "finding", ID: tid("fnd", 1), Revision: 2}}, Again: []string{"the suite", "internal/store/record_test.go", "internal/store/testdata/"}}
	want.Quality, want.Attacks, _, _ = Checklists()
	if err != nil || len(holds) != 0 || len(g.Conditions) != 3 || !reflect.DeepEqual(g, want) {
		t.Errorf("%v %s\n%+v\nand not\n%+v", err, holds, g, want)
	}
	for _, name := range []string{"Shown", "Protected", "Contents"} {
		fails = map[string]error{name: errors.New(name + " is away")}
		if _, err := given(); !errors.Is(err, fails[name]) {
			t.Error(name, err)
		}
	}
	// Judge asks for all of it.
	reader.Contents = func(context.Context, *store.View, string) (string, error) { return r.given.Contents, nil }
	r.Judge.Given = reader.Given
	v, err := r.Judge.Judge(ctx, attempt)
	if err != nil || !slices.Contains(v.Missing, fmt.Sprintf("nothing is said of condition %q", conditions[1])) || !slices.Contains(v.Missing, `the Reviewer has to run "the suite" itself`) {
		t.Errorf("%+v %v", v, err)
	}
}
