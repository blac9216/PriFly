package github

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/github/githubtest"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	source   = store.Ref{Kind: "work_item", ID: attempttest.ID("wi", 1), Revision: 1}
	branches = providerops.ProfileID{Name: "github.candidate_branch", Version: 1}
	odd      = providerops.ProfileID{Name: "odd", Version: 1}
)

// published is a stand-in for the branch's profile, which says what done says.
type published struct{ done bool }

func (published) Allowed(context.Context, *store.View, providerops.Obligation) error { return nil }
func (p published) Send(context.Context, providerops.Obligation) providerops.Outcome {
	return providerops.Outcome{Done: p.done, Evidence: "as told"}
}
func (published) Look(context.Context, providerops.Obligation) providerops.Outcome {
	return providerops.Outcome{}
}

type desk struct {
	t *testing.T
	g *githubtest.GitHub
	r *Repo
	b *providerops.Broker
	n int // of commands

	head string // the Work Item's branch
}

func open(t *testing.T) *desk {
	g, d := githubtest.Open(t), attempttest.Begin(t, providerops.Types())
	r := &Repo{API: g.URL, Name: githubtest.Name, Remote: "the remote", Login: githubtest.Login, Token: func(context.Context) (string, error) { return "the token", nil }, Scan: func(_ context.Context, text string) error {
		if strings.Contains(text, "SECRET") {
			return errors.New("a secret")
		}
		return nil
	}}
	return &desk{head: "prifly/one", t: t, g: g, r: r, b: &providerops.Broker{Book: &providerops.Book{Lane: d.Lane, Published: d.Published, Generation: 7, Actor: attempttest.ID("act", 1)},
		Profiles: map[providerops.ProfileID]providerops.Profile{Pulls: PullProfile{r}, branches: published{true}}}}
}

func (k *desk) cmd() store.Command {
	k.n++
	return store.Command{ID: attempttest.ID("cmd", 100+k.n), Actor: k.b.Actor, Correlation: "x"}
}

func (k *desk) ok(err error) {
	k.t.Helper()
	if err != nil {
		k.t.Fatal(err)
	}
}

func (k *desk) record(id string) (o providerops.Obligation) {
	k.t.Helper()
	k.g.Do(func() {}) // its last answer is over, so its state can be read
	k.ok(k.b.Published.Read(func(v *store.View) (err error) { o, err = providerops.Record(ctx, v, id); return err }))
	return o
}

func (k *desk) branch(done bool) providerops.Obligation {
	k.t.Helper()
	k.b.Profiles[branches] = published{done}
	id, err := k.b.Prepare(ctx, k.cmd(), providerops.Operation{Profile: branches, Identity: "app", Target: "the remote", Conflict: "b", Source: source, Payload: `{"branch":"` + k.head + `","commit":"` + strings.Repeat("a", 40) + `"}`})
	k.ok(errors.Join(err, k.b.Send(ctx, id)))
	return k.record(id)
}

func (k *desk) pull(title string) string {
	k.t.Helper()
	id, err := k.r.PreparePull(ctx, k.b.Book, k.cmd(), "app", source, k.branch(true), "main", title, "What it does.")
	k.ok(err)
	return id
}

// want says which step an obligation has, and how many changes GitHub got.
func (k *desk) want(id, step string, asked int) (o providerops.Obligation) {
	k.t.Helper()
	if o = k.record(id); o.Step != step || len(k.g.Asked) != asked {
		k.t.Errorf("%s (%s%s), not %s, and %d changes: %s", o.Step, o.Evidence, o.Unknown, step, asked, k.g)
	}
	return o
}

func TestAPullRequest(t *testing.T) {
	k := open(t)
	id := k.pull("Add a thing")
	k.want(id, providerops.Prepared, 0)
	k.g.Do(func() { k.g.SHA = strings.Repeat("e", 40) }) // somebody else pushed: that is not what PriFly published
	k.ok(k.b.Send(ctx, id))
	o := k.want(id, providerops.Succeeded, 1)
	if made, err := Made(o); !strings.Contains(o.Evidence, "\nGitHub answers 201 ") || err != nil || made != (Pull{Number: 1, Head: strings.Repeat("a", 40)}) {
		t.Error(o.Evidence, err)
	}
	if p := k.g.Pulls[0]; p.Title != "Add a thing" || p.Head != k.head || p.Base != "main" || p.Body != "What it does.\n\n"+marker(id) {
		t.Errorf("%+v", p)
	}
	second := k.pull("Add a thing")
	k.ok(k.b.Send(ctx, second))
	k.want(second, providerops.Failed, 2) // there is one already
	var had []providerops.Obligation
	k.ok(k.b.Published.Read(func(v *store.View) (err error) {
		had, err = providerops.History(ctx, v, k.r.PullScope(k.head))
		return err
	}))
	if len(had) != 2 || had[0].ID != second || had[1].ID != id || k.r.PullScope("x") == k.r.PullScope("y") {
		t.Error("what changed last is not the first:", had)
	}
	for what, evidence := range map[string]string{"decided by the owner": `{"decided":{"happened":true}}`, "no number": `{"pull_request":0}`, "odd": `{"pull_request":1,"head":2}`} {
		if _, err := Made(providerops.Obligation{Evidence: evidence}); err == nil {
			t.Error("which one is not known:", what)
		}
	}
}

func TestNotPublished(t *testing.T) {
	k := open(t)
	good := k.record(k.pull("Add a thing"))
	allowed := func(r Repo, o providerops.Obligation) error {
		return k.b.Published.Read(func(v *store.View) error { return PullProfile{&r}.Allowed(ctx, v, o) })
	}
	k.ok(allowed(*k.r, good))
	elsewhere, foreign, other := *k.r, *k.r, func(from, to string) providerops.Obligation {
		o := good
		o.Payload = strings.ReplaceAll(o.Payload, from, to)
		return o
	}
	elsewhere.Remote, foreign.Name = "another", "x/two"
	var p pull
	k.ok(json.Unmarshal([]byte(good.Payload), &p))
	k.b.Profiles[odd] = published{true}
	id, err := k.b.Prepare(ctx, k.cmd(), providerops.Operation{Profile: odd, Identity: "app", Target: "the remote", Conflict: "odd", Source: source, Payload: k.record(p.Branch).Payload})
	k.ok(errors.Join(err, k.b.Send(ctx, id)))
	for what, err := range map[string]error{"it failed": allowed(*k.r, other(p.Branch, k.branch(false).ID)), "another commit": allowed(*k.r, other(p.Commit, strings.Repeat("b", 40))), "another branch": allowed(*k.r, other(k.head, "prifly/x")),
		"another kind of change": allowed(*k.r, other(p.Branch, id)), "another remote": allowed(elsewhere, good), "another repository": allowed(foreign, good)} {
		if err == nil {
			t.Error("it may be sent:", what)
		}
	}
}

func TestWhatATextMayNotDo(t *testing.T) {
	k := open(t)
	b := k.branch(true)
	k.head = "prifly/SECRET"
	named := k.branch(true)
	if _, err := k.r.PreparePull(ctx, k.b.Book, k.cmd(), "app", source, named, "main", "x", "x"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Error("the branch's name:", err)
	}
	if _, err := k.r.PreparePull(ctx, k.b.Book, k.cmd(), "app", source, b, "SECRET", "x", "x"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Error("the base:", err)
	}
	for _, text := range [][2]string{{"x", "fine\nSECRET"}, {"SECRET", "x"}, {"x\xff", "x"}, {"x", "x\xff"}, {"", "x"}, {"a\nb", "x"}, {strings.Repeat("x", 201), "x"}} {
		if _, err := k.r.PreparePull(ctx, k.b.Book, k.cmd(), "app", source, b, "main", text[0], text[1]); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%.20q: %v", text, err)
		}
	}
	if all, err := k.b.Open(ctx); err != nil || len(all) != 0 {
		t.Error("something was saved:", len(all), err)
	}
}
