//go:build linux

package candidate

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// court is a Judge whose caller gives what the test says.
type court struct {
	*rig
	*Judge
	body       object // the example, for a test to change
	given      Given
	size       string
	lost, wait error
}

func commit(c string) string { return strings.Repeat(c, 40) }

func sits(t *testing.T) *court {
	t.Parallel()
	r := &court{rig: start(t, Types()), body: example(t)}
	reg, job := &results.Registry{}, r.Who(t, 1).Job
	r.ok(Register(reg, job))
	schema, _ := reg.Contents(job)
	r.given = Given{Commit: gittransport.Candidate{Base: commit("c")}, Contents: hash(schema)}
	r.Judge = &Judge{Lane: r.DB.Lane, Published: r.DB.Published, Actor: tid("act", 1), Results: reg,
		Given: func(context.Context, *store.View, string) (Given, error) { return r.given, r.lost },
		Size:  func(context.Context, *store.View, string) (string, error) { return r.size, r.wait }}
	return r
}

func TestAnIncompleteOneIsSaved(t *testing.T) {
	with := func(path string, value any) func(*court) { return func(r *court) { set(r.body, path, value) } }
	for name, one := range map[string]struct {
		how  func(*court)
		want []string
	}{
		"an outcome not met": {with("contents/outcomes/0/status", "NOT_MET"), []string{`outcome "O1" is not met: ` + example(t)["contents"].(object)["outcomes"].([]any)[0].(object)["how"].(string)}},
		"three checks for one ID": {func(r *court) {
			m := r.body["contents"].(object)
			m["checks"] = append(m["checks"].([]any), m["checks"].([]any)[0], m["checks"].([]any)[0])
		}, []string{`check "e1" is there twice`}},
		"no contents": {with("contents/checks", nil), []string{"the result can't be read: " + results.WrongContents.Error()}},
		"another base, and too large": {func(r *court) { r.size = "it is too large"; set(r.body, "contents/candidate/base", commit("9")) },
			[]string{"it is too large", "the work began on " + commit("c")}},
	} {
		t.Run(name, func(t *testing.T) {
			r := sits(t)
			one.how(r)
			attempt := r.handed(3, r.body)
			v, err := r.Judge.Judge(ctx, attempt)
			if err != nil || v.Verdict != Incomplete || v.Evidence.ID != "" || v.Item != (store.Ref{Kind: "work_item", ID: tid("wi", 3), Revision: 2}) || !slices.Equal(v.Missing, one.want) {
				t.Errorf("%+v %v", v, err)
			}
			if i := r.now(tid("wi", 3)); i["state"] != "IMPLEMENTING" || i["revision"] != json.Number("2") {
				t.Error(i)
			}
			second := r.handed(24, r.body)
			r.waiting(second)
			if next, err := r.Judge.Judge(ctx, second); err != nil || next.ID == v.ID || !slices.Equal(next.Missing, one.want) {
				t.Errorf("%+v %v", next, err)
			}
			r.lost = errors.New("this must not be asked again")
			if again, err := r.Judge.Judge(ctx, attempt); err != nil || !reflect.DeepEqual(again, v) {
				t.Errorf("%+v %v", again, err)
			}
			r.waiting()
		})
	}
}

func TestWhatSaysNothingOfTheResult(t *testing.T) {
	broken, other := errors.New("the disk fails"), errors.New("any other")
	for name, one := range map[string]struct {
		how  func(r *court, attempt string)
		want error
	}{
		"the size waits":        {func(r *court, _ string) { r.wait = ErrNotYet }, ErrNotYet},
		"what was given fails":  {func(r *court, _ string) { r.lost = broken }, broken},
		"another schema":        {func(r *court, _ string) { r.given.Contents = hash(nil) }, other},
		"the item is elsewhere": {func(r *court, _ string) { r.change(tid("wi", 1), "state", "CANCELLED") }, ErrNotYet},
		"it is no Implementer":  {func(r *court, attempt string) { r.reviews(attempt) }, ErrNotYet},
		"it failed":             {func(r *court, attempt string) { r.change(attempt, "terminal_result", "FAILED") }, ErrNotYet},
		"it is complete":        {func(r *court, _ string) { r.size = "" }, errComplete},
		"it isn't published": {func(r *court, _ string) {
			r.Judge.Lane = lane(func(store.Command, publication.Decide) (a publication.Answer, _ error) { return a, nil })
		}, ErrNotYet},
		"the item changes meanwhile": {func(r *court, _ string) {
			r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
				r.change(tid("wi", 1), "state", "CANCELLED")
				return r.DB.Lane.Submit(ctx, c, d)
			})
		}, ErrNotYet},
	} {
		t.Run(name, func(t *testing.T) {
			r := sits(t)
			r.size = "none"
			attempt := r.handed(1, r.body)
			one.how(r, attempt)
			if v, err := r.Judge.Judge(ctx, attempt); err == nil || errors.Is(err, one.want) == (one.want == other) || errors.Is(err, ErrNotYet) != (one.want == ErrNotYet) || v.ID != "" {
				t.Errorf("%+v %v", v, err)
			}
			if _, known, err := Of(ctx, r.DB.Published, attempt); known || err != nil {
				t.Error("it is saved", err)
			}
		})
	}
}

// lane is a lane that does what a test says.
type lane func(store.Command, publication.Decide) (publication.Answer, error)

func (l lane) Submit(_ context.Context, c store.Command, d publication.Decide) (publication.Answer, error) {
	return l(c, d)
}

func TestManyAskAtOnce(t *testing.T) {
	r := sits(t)
	r.size = "none"
	attempt := r.handed(1, r.body)
	var read, done sync.WaitGroup
	read.Add(8)
	r.Judge.Lane = lane(func(c store.Command, d publication.Decide) (publication.Answer, error) {
		read.Done()
		read.Wait() // nobody saves before all have judged
		return r.DB.Lane.Submit(ctx, c, d)
	})
	for range 8 {
		done.Go(func() {
			v, err := r.Judge.Judge(ctx, attempt)
			if saved, _, _ := Of(ctx, r.DB.Published, attempt); err != nil || v.ID == "" || !reflect.DeepEqual(v, saved) {
				t.Errorf("%+v %v, and %+v is saved", v, err, saved)
			}
		})
	}
	done.Wait()
	if !slices.Contains(Types()[JudgeType].Needs, JudgeType) {
		t.Error("two verdicts could be published together")
	}
}
