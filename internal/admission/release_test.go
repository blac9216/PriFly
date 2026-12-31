package admission

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func (r *releases) ask(t *testing.T, a Ask) Asked {
	t.Helper()
	r.n++
	out, err := r.Ask(ctx, command(r.n), a)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// why is a refusal's reason and detail.
func why(a publication.Answer) string {
	if a.Rejection == nil {
		return string(a.Disposition)
	}
	return a.Rejection.Reason + ": " + a.Rejection.Detail
}

func refuses(t *testing.T, a publication.Answer, want string) {
	t.Helper()
	if got := why(a); a.Disposition != publication.Rejected || !strings.Contains(got, want) {
		t.Errorf("%s, want %s", got, want)
	}
}

// events are the types of all events of releases.
func (r *releases) events(t *testing.T) (out []string) {
	t.Helper()
	if err := r.Releaser.Published.Read(func(v *store.View) error {
		list, err := v.Events(ctx, 0, 1000)
		for _, b := range list {
			var e struct {
				Type string `json:"event_type"`
			}
			if err = errors.Join(err, json.Unmarshal(b, &e)); strings.HasPrefix(e.Type, "release.") {
				out = append(out, e.Type)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTheExactActionIsSaved(t *testing.T) {
	r, pkg := ready(t)
	a := r.ask(t, Ask{pkg, "EXECUTION", Budget{10, 900}})
	if a.Action == "" {
		t.Fatal(why(a.Answer))
	}
	of, got := r.published(t, pkg), r.published(t, a.Action)
	want := object{"action": "PHASE_RELEASE", "project": of["project"], "initiative": bundletest.ID("ini", 1), "package": exact(store.Ref{Kind: "review_package", ID: pkg, Revision: 1}),
		"source": of["source"], "bundle": of["bundle"], "planning_record": r.finding(t, pkg, 1, store.Ref{})["scopes"].([]any)[0], "phase": "EXECUTION", "scope": "s", "budget": object{"attempts": 10, "worker_minutes": 900}, "spent": object{"attempts": 3, "worker_minutes": 270}, "expires_at": "2026-12-29T12:15:00Z"}
	for name, w := range want {
		if fmt.Sprint(got[name]) != fmt.Sprint(w) {
			t.Errorf("%s: %v, want %v", name, got[name], w)
		}
	}
	r.ask(t, Ask{pkg, "EXECUTION", Budget{}})
	if got := r.events(t); !slices.Equal(got, []string{"release.asked", "release.ask.refused"}) {
		t.Error(got)
	}
}

// The ID of a command that asked stands for exactly that.
func TestACommandIsOneRequest(t *testing.T) {
	r, pkg := ready(t)
	first := Ask{pkg, "EXECUTION", Budget{10, 900}}
	a, err := r.Ask(ctx, command(80), first)
	if again, e := r.Ask(ctx, command(80), first); err != nil || e != nil || again.Action != a.Action {
		t.Fatal(err, e, again)
	}
	for _, other := range []Ask{{bundletest.ID("pkg", 9), "EXECUTION", first.Budget}, {pkg, "ARCHITECTURE", first.Budget}, {pkg, "EXECUTION", Budget{11, 900}}, {pkg, "EXECUTION", Budget{10, 901}}} {
		if _, err := r.Ask(ctx, command(80), other); !errors.Is(err, publication.ErrConflict) {
			t.Errorf("%+v: %v", other, err)
		}
	}
}

// What is asked relies on what was imported and asked before.
func TestAReleaseFindsEarlierCommandsPublished(t *testing.T) {
	if got := Types()[AskType].Needs; !slices.Equal(got, []string{ImportType, AskType}) {
		t.Error(got)
	}
}

func TestWhatCannotBeAskedFor(t *testing.T) {
	r, pkg := ready(t)
	ask := Ask{pkg, "EXECUTION", Budget{10, 900}}
	for name, c := range map[string]struct {
		ask  Ask
		want string
	}{
		"no such package": {Ask{bundletest.ID("pkg", 9), "EXECUTION", ask.Budget}, "holds no package"},
		"another phase":   {Ask{pkg, "ARCHITECTURE", ask.Budget}, "proposes EXECUTION"},
		"no attempts":     {Ask{pkg, "EXECUTION", Budget{0, 9}}, "at least one"},
		"no minutes":      {Ask{pkg, "EXECUTION", Budget{9, 0}}, "at least one"},
	} {
		t.Run(name, func(t *testing.T) { refuses(t, r.ask(t, c.ask).Answer, c.want) })
	}
	spent := r.Spent
	r.Spent = func(context.Context, *store.View, string) (Budget, error) { return Budget{}, errors.New("unread") }
	if _, err := r.Ask(ctx, command(80), ask); err == nil {
		t.Error("nobody knows what is spent")
	}
	f := r.finding(t, pkg, 70, store.Ref{Kind: "work_item", ID: bundletest.ID("wi", 1), Revision: 1})
	f["proposal"], f["work_item"], r.Spent = "CURRENT_CORRECTION", named("work_item", bundletest.ID("wi", 1)), spent
	r.write(t, 50, f)
	refuses(t, r.ask(t, ask).Answer, "isn't resolved")
	if slices.Contains(r.events(t), "release.asked") {
		t.Error("an action is saved")
	}
}

// Each part of an action is of the revision that it names, also when Factory holds a newer one.
func TestTheScopeIsThePackagesOwn(t *testing.T) {
	r, pkg := ready(t)
	plan := r.published(t, text(r.finding(t, pkg, 1, store.Ref{})["scopes"].([]any)[0].(object)["id"]))
	of := r.published(t, pkg)
	plan["revision"], plan["scope"], of["revision"] = json.Number("2"), "wider", json.Number("2")
	r.write(t, 90, plan, of)
	got := r.published(t, r.ask(t, Ask{pkg, "EXECUTION", Budget{10, 900}}).Action)
	if fmt.Sprint(at(got, "planning_record", "revision"), got["scope"], at(got, "package", "revision")) != "1s2" {
		t.Error(got)
	}
}
