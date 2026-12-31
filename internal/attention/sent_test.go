package attention

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func from(actor int) Author { return sender(store.Command{Actor: tid("act", actor)}) }

const owner, pilot = 2, 3

// by is a new command of the owner or Pilot.
func (r *rig) by(actor int) store.Command {
	c := r.next()
	c.Actor = tid("act", actor)
	return c
}

func action(option string) *Action {
	return &Action{Ref{Kind: "owner_action", ID: tid("oac", 1)}, strings.Repeat("d", 64), option}
}

// asked saves the action that an item can name, with what it names in turn.
func (r *rig) asked(t *testing.T) {
	t.Helper()
	body, c := []byte("a file\n"), r.next()
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	c.Type, c.TypeVersion, c.RequestDigest = RaiseType, 1, digest
	w := store.Write{Command: c, Bodies: [][]byte{body}}
	for n, kind := range []string{"policy", "project", "planning_record", "review_package", "owner_action"} {
		b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
		if kind == "review_package" {
			b = regexp.MustCompile("c{64}|d{64}").ReplaceAll(b, []byte(digest))
		}
		var fixture struct{ Valid []map[string]any }
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err = errors.Join(err, d.Decode(&fixture)); err != nil {
			t.Fatal(err)
		}
		rec := fixture.Valid[0]
		rec["revision"] = 1
		for _, name := range []string{"provenance", "replaces", "predecessor"} {
			delete(rec, name)
		}
		switch kind {
		case "project":
			rec["baseline_policy"].(map[string]any)["revision"], rec["documentation_locations"] = 1, []any{}
		case "review_package":
			delete(rec["files"].([]any)[0].(map[string]any), "record")
		}
		w.Records = append(w.Records, rec)
		w.Events = append(w.Events, store.Event{ID: tid("evt", 900+n), Type: "t", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: rec["id"].(string), Revision: 1}})
	}
	if a, err := r.Lane.Submit(ctx, c, func(*store.View) (store.Write, error) { return w, nil }); err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
}

func TestAPackageAsksInItsProducersWords(t *testing.T) {
	r, p := begin(t), problem("package")
	r.asked(t)
	p.Action = action("go")
	a, err := r.Ask(ctx, r.next(), "planner", p, whole(planner))
	i := r.item(t, a, err)
	equal(t, []any{i.Source, i.Author, i.Condition, i.OwnerAction, i.Parts, i.Missing()}, []any{"OWNER_GATE", planner, "package", p.Action, whole(planner), []string(nil)})
	a, err = r.Ask(ctx, r.next(), "planner", p, nil) // an option to confirm, while nobody has written the options
	i = r.item(t, a, err)
	equal(t, []any{i.OwnerAction, i.Missing()}, []any{p.Action, []string{"needed", "background", "what_happened", "why_it_matters", "options", "cost"}})
	p.Action = nil
	a, err = r.Ask(ctx, r.next(), "planner", p, nil)
	equal(t, r.item(t, a, err).OwnerAction, (*Action)(nil))
	a, err = r.Ask(ctx, r.next(), "another", p, whole(Author{Producer: "another"})) // the package has a newer revision
	equal(t, r.item(t, a, err).Author, planner)
	r.refused(t, ErrAuthor.Error())(r.Ask(ctx, r.next(), "planner", p, whole(from(pilot))))
	r.refused(t, ErrAuthor.Error())(r.Ask(ctx, r.next(), "", p, nil))
	p.Action = action("other")
	r.refused(t, ErrOption.Error())(r.Ask(ctx, r.next(), "planner", p, whole(planner)))
}

func TestAnObservationIsTheSenders(t *testing.T) {
	r, p := begin(t), problem("c")
	a, err := r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, p)
	factorys := r.item(t, a, err)
	p.Answer = "NONE"
	for _, actor := range []int{owner, pilot} {
		p.Condition = fmt.Sprint(actor)
		parts := Parts{"what_happened": whole(from(actor))["what_happened"]}
		for n := range 2 {
			parts["what_happened"] = Part{Author: from(actor), Facts: fmt.Sprint(n), Evidence: []Ref{}}
			a, err := r.Observe(ctx, r.by(actor), p, parts)
			i := r.item(t, a, err)
			equal(t, []any{i.Source, i.Author, i.Condition, i.Revision, i.Parts, i.ID != factorys.ID}, []any{"OBSERVATION", from(actor), "observed: " + p.Condition, int64(n + 1), parts, true})
		}
		r.refused(t, ErrSource.Error())(r.Observe(ctx, r.by(owner+pilot-actor), p, nil)) // it would take the other's question away
		asks := p
		asks.Action = action("go")
		r.refused(t, ErrOption.Error())(r.Observe(ctx, r.by(actor), asks, whole(from(actor))))
		r.refused(t, ErrAuthor.Error())(r.Observe(ctx, r.by(actor), p, whole(planner)))
		r.refused(t, ErrAuthor.Error())(r.Observe(ctx, r.by(actor), p, whole(from(owner+pilot-actor))))
		r.refused(t, ErrBlank.Error())(r.Observe(ctx, r.by(actor), problem(" \t"), nil))
	}
	p.Condition = "c"
	a, err = r.Observe(ctx, r.by(pilot), p, nil)
	equal(t, r.item(t, a, err).ID != factorys.ID, true)
	r.refused(t, ErrSource.Error())(r.Ask(ctx, r.next(), "planner", p, nil))
	a, err = r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, p)
	equal(t, r.item(t, a, err).ID, factorys.ID)
	a, err = r.Close(ctx, r.next(), "c", "it ended")
	equal(t, r.item(t, a, err).ID, factorys.ID)
}

// Whichever comes first, an observation and an item of Factory's have different conditions.
func TestOnlyAnObservationHasItsCondition(t *testing.T) {
	r, p := begin(t), problem("observed: y")
	factorys := func() {
		t.Helper()
		r.refused(t, ErrSource.Error())(r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, p))
		r.refused(t, ErrSource.Error())(r.Ask(ctx, r.next(), "planner", p, nil))
	}
	factorys()
	a, err := r.Raise(ctx, r.next(), "factory_check", map[string]string{"found": "f"}, nil, problem("not observed: y"))
	r.item(t, a, err)
	for _, condition := range []string{"y", "observed: y"} {
		a, err := r.Observe(ctx, r.by(pilot), problem(condition), nil)
		equal(t, r.item(t, a, err).Condition, "observed: "+condition)
		factorys()
	}
}

// unpublished sends one command while nothing can be published, and again under its ID once that works.
func unpublished(t *testing.T, r *rig, send func(context.Context) (publication.Answer, error)) Item {
	t.Helper()
	r.port.fails = errors.New("the storage fails")
	r.open(t)
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if a, err := send(short); err != nil || a.Disposition != publication.Unresolved || a.Changed != nil {
		t.Errorf("not published: %+v %v", a, err)
	}
	r.db.Close()
	r.port = &port{}
	r.open(t)
	if err := r.Lane.Retry(ctx); err != nil {
		t.Fatal(err)
	}
	a, err := send(ctx)
	return r.item(t, a, err)
}

func TestWhatOthersWriteIsReportedOncePublished(t *testing.T) {
	r, p := begin(t), problem("c")
	ask, observe := r.next(), r.by(pilot)
	i := unpublished(t, r, func(ctx context.Context) (publication.Answer, error) {
		return r.Ask(ctx, ask, "planner", p, whole(planner))
	})
	equal(t, []any{i.Source, i.Revision}, []any{"OWNER_GATE", int64(1)})
	i = unpublished(t, r, func(ctx context.Context) (publication.Answer, error) {
		return r.Observe(ctx, observe, p, whole(from(pilot)))
	})
	equal(t, []any{i.Source, i.Revision}, []any{"OBSERVATION", int64(1)})
	r.refused(t, publication.ErrConflict.Error())(r.Observe(ctx, observe, p, nil))
	reworded := whole(planner)
	reworded["needed"] = Part{Author: planner, Text: "other words"}
	r.refused(t, publication.ErrConflict.Error())(r.Ask(ctx, ask, "planner", p, reworded))
	r.refused(t, publication.ErrConflict.Error())(r.Ask(ctx, ask, "another", p, whole(Author{Producer: "another"})))
	bare := r.next()
	a, err := r.Ask(ctx, bare, "planner", p, nil)
	r.item(t, a, err)
	r.refused(t, publication.ErrConflict.Error())(r.Ask(ctx, bare, "another", p, nil))
}

func TestOnlyWhoeverWroteAPartIsItsAuthor(t *testing.T) {
	authors := []Author{planner, {Producer: "another"}, {Template: "factory_check", Version: 1}, {Template: "factory_check", Version: 2}, from(owner), from(pilot)}
	for _, by := range authors {
		for _, other := range append([]Author{{}}, authors...) {
			for _, l := range layout {
				parts := whole(by)
				parts[l.name] = whole(other)[l.name]
				if err := signed(parts, by); (other == by) != (err == nil) || err != nil && (!errors.Is(err, ErrAuthor) || !strings.HasPrefix(err.Error(), l.name)) {
					t.Errorf("%s of %+v from %+v: %v", l.name, other, by, err)
				}
			}
		}
	}
}

func TestOptionsAgree(t *testing.T) {
	part := func(i *Item, name string, change func(*Part)) {
		p := i.Parts[name]
		change(&p)
		i.Parts[name] = p
	}
	for name, change := range map[string]func(*Item){
		"another is confirmed":   func(i *Item) { i.OwnerAction.Option = "other" },
		"another is recommended": func(i *Item) { part(i, "options", func(p *Part) { p.Recommendation.Option = "other" }) },
		"one is offered twice":   func(i *Item) { i.Parts["options"].Offered[1].Option = "go"; delete(i.Parts, "cost") },
		"a later one twice": func(i *Item) {
			part(i, "options", func(p *Part) { p.Offered = append(p.Offered, p.Offered[1]) })
			delete(i.Parts, "cost")
		},
		"the first one again": func(i *Item) {
			part(i, "options", func(p *Part) { p.Offered = append(p.Offered, p.Offered[0]) })
			delete(i.Parts, "cost")
		},
		"another costs something":    func(i *Item) { i.Parts["cost"].Options[1].Option = "other" },
		"one has no cost":            func(i *Item) { part(i, "cost", func(p *Part) { p.Options = p.Options[:1] }) },
		"costs in another order":     func(i *Item) { slices.Reverse(i.Parts["cost"].Options) },
		"costs of nothing offered":   func(i *Item) { delete(i.Parts, "options") },
		"fits: not written yet":      func(i *Item) { delete(i.Parts, "options"); delete(i.Parts, "cost") },
		"fits: differ in case":       func(i *Item) { i.Parts["options"].Offered[1].Option = "Go"; i.Parts["cost"].Options[1].Option = "Go" },
		"fits: the last confirmed":   func(i *Item) { i.OwnerAction.Option = "wait" },
		"fits: the last recommended": func(i *Item) { part(i, "options", func(p *Part) { p.Recommendation.Option = "wait" }) },
	} {
		i := open(planner)
		i.OwnerAction = action("go")
		change(&i)
		if _, err := i.record(); strings.HasPrefix(name, "fits") != (err == nil) || err != nil && !errors.Is(err, ErrOption) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
