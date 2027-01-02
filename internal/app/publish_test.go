//go:build linux

package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/github"
	"github.com/blac9216/PriFly/internal/github/githubtest"
	"github.com/blac9216/PriFly/internal/gittransport"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

// No test waits as long as a refusal does at GitHub.
func init() { providerops.Later = func(context.Context, time.Duration) error { return nil } }

// published is a delivery with a stand-in for GitHub, whose branch holds what the hub's stand-in pushed.
type published struct {
	*delivery
	g      *githubtest.GitHub
	secret error // what the scanner says
}

func publishing(t *testing.T) *published {
	k := &published{delivery: deliveries(t), g: githubtest.Open(t)}
	k.h.pushed = func(commit string) { k.g.Do(func() { k.g.SHA = commit }) }
	begin := k.begin
	k.begin = func() *Deliveries {
		d := begin()
		d.Repo = &github.Repo{API: k.g.URL, Name: githubtest.Name, Login: githubtest.Login, Remote: d.Remote, Scan: func(context.Context, string) error { return k.secret },
			Token: func(context.Context) (string, error) { return "the token", nil }}
		d.Broker.Profiles[github.Pulls] = github.PullProfile{Repo: d.Repo}
		return d
	}
	k.Deliveries = k.begin()
	return k
}

func ready(n int) Accepted {
	a := accepted(n)
	a.Target, a.Title, a.Text = "main", fmt.Sprintf("Change %d", n), fmt.Sprintf("What %d does.", n)
	return a
}

// gives asks for a result, and says what must come of it, and how many branches and pull requests were asked for by then.
func (k *published) gives(what string, a Accepted, fails error, sent, asked int) error {
	k.Helper()
	made, err := k.Deliver(k.Context(), a)
	good := fails == nil && err == nil && made == github.Pull{Number: 1, Head: a.Commit} || fails != nil && errors.Is(err, fails) && made == github.Pull{}
	if k.g.Do(func() { good = good && k.h.sent == sent && len(k.g.Asked) == asked }); !good {
		k.Errorf("%s: %+v %v; %d were sent, not %d, and %v", what, made, err, k.h.sent, sent, k.g)
	}
	return err
}

func (k *published) mode(mode string) { k.g.Do(func() { k.g.Mode = mode }) }

func (k *published) reconcile() {
	k.Helper()
	k.ok(k.Broker.Reconcile(k.Context()))
}

func TestACandidateGetsItsPullRequest(t *testing.T) {
	k := publishing(t)
	a, b, done, merges := ready(2), ready(3), k.h.got, -1
	k.h.got = providerops.Outcome{Why: "no reply"}
	k.gives("a branch without an answer", a, ErrWaits, 1, 0)
	k.gives("a later one", b, ErrWaits, 1, 0)
	k.gives("an old one", ready(1), ErrOld, 1, 0)
	k.h.got = done
	k.reconcile()
	k.h.pushed(a.Commit)
	k.mode("no reply")
	k.gives("a pull request without an answer", a, ErrWaits, 1, 1)
	k.Deliveries = k.begin()
	k.gives("after a restart", a, ErrWaits, 1, 1)
	k.mode("")
	k.reconcile()
	k.gives("found", a, nil, 1, 1)
	k.gives("a correction", b, nil, 2, 1) // to the same branch, and so to the same pull request
	k.gives("the old one is asked for again", a, nil, 2, 1)
	k.gives("an old one that never was there", ready(1), ErrOld, 2, 1)
	k.ok(k.Broker.Published.Read(func(v *store.View) error {
		all, err := v.Merges(t.Context(), a.Item)
		had, err2 := providerops.History(t.Context(), v, k.Repo.PullScope(gittransport.Branch(a.Item)))
		if merges = len(all); len(had) != 1 || had[0].Identity != "app" {
			t.Errorf("as whom it was made: %+v", had)
		}
		return errors.Join(err, err2)
	}))
	if p := k.g.Pulls; merges != 0 || len(p) != 1 || p[0].Title != a.Title || !strings.HasPrefix(p[0].Body, a.Text+"\n") || p[0].Head != gittransport.Branch(a.Item) || p[0].Base != "main" || p[0].SHA != b.Commit {
		t.Errorf("%+v, and %d merges", p, merges)
	}
	if got := strings.Join(k.h.before, " "); got != " "+a.Commit || strings.Join(k.h.read, " ") != "main main" {
		t.Errorf("what the branch held: %q, and what was read: %q", got, k.h.read)
	}
	k.g.Do(func() { k.g.SHA = strings.Repeat("e", 40) })
	k.gives("somebody else pushed", b, github.ErrHolds, 2, 1)
	k.g.Do(func() { k.g.SHA, k.g.Pulls[0].State = b.Commit, "closed" })
	k.gives("somebody closed it", b, github.ErrHolds, 2, 1)
}

func TestTwoWantTheSamePullRequest(t *testing.T) {
	k := publishing(t)
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() {
			if made, err := k.Deliver(t.Context(), ready(1)); err != nil || made.Number != 1 {
				t.Error(made, err)
			}
		})
	}
	all.Wait()
	k.gives("all have asked", ready(1), nil, 1, 1)
}

// A branch can have its answer while its pull request has none, and then a later result comes.
func TestALaterOneBeforeThePullRequest(t *testing.T) {
	k := publishing(t)
	k.mode("500")
	if k.gives("GitHub is away", ready(1), ErrWaits, 1, 1); t.Failed() {
		return
	}
	k.mode("")
	k.reconcile() // it isn't there, and may still come
	k.gives("a later one waits for it", ready(2), ErrWaits, 2, 1)
	k.gives("the older one gives way", ready(1), ErrOld, 2, 1)
}

func TestATextThatCantBePublished(t *testing.T) {
	k := publishing(t)
	nothing := func(what string) {
		t.Helper()
		k.ok(k.Broker.Published.Read(func(v *store.View) error {
			had, err := providerops.History(t.Context(), v, gittransport.Scope(k.Remote, attempttest.ID("wi", 1)))
			if len(had) != 0 {
				t.Errorf("%s: %+v is saved", what, had)
			}
			return err
		}))
	}
	for _, text := range []string{"Closes #3", "Thanks to @someone", "<!-- x -->", "&#64;someone", strings.Repeat("x", 61000)} {
		a, b := ready(1), ready(1)
		a.Title, b.Text = text, text
		k.gives("a title", a, github.ErrText, 0, 0)
		k.gives("a text", b, github.ErrText, 0, 0)
	}
	nothing("a refused text")
	k.secret = errors.New("a secret")
	k.gives("a secret", ready(1), k.secret, 0, 0)
	k.secret, k.h.away = nil, errors.New("no sign-in")
	for range tries + 1 {
		k.gives("the target can't be read", ready(1), k.h.away, 0, 0)
	}
	nothing("an outage")
	k.h.away = nil
	k.gives("it goes on", ready(1), nil, 1, 1)
	k.h.away = errors.New("no sign-in")
	k.gives("the target can't be read for a correction", ready(2), k.h.away, 1, 1)
	k.h.away = nil
	k.secret = errors.New("a rule that is new")
	k.gives("no text is sent for a correction", ready(2), nil, 2, 1)
}

func TestARefusedPullRequestStops(t *testing.T) {
	k := publishing(t)
	k.h.got.Evidence = "GitHub says no"
	k.h.got.Done = false
	for range tries {
		if _, err := k.Deliver(t.Context(), ready(1)); err == nil || errors.Is(err, ErrStopped) || !strings.HasPrefix(err.Error(), "the branch: ") {
			t.Error(err)
		}
	}
	k.gives("no pull request without the branch", ready(1), ErrStopped, tries, 0)
	k.h.got = providerops.Outcome{Done: true, Evidence: "it holds it"}
	k.mode("422")
	for range tries {
		if _, err := k.Deliver(t.Context(), ready(2)); err == nil || errors.Is(err, ErrStopped) || !strings.HasPrefix(err.Error(), "the pull request: ") {
			t.Error(err)
		}
	}
	k.gives("the pull request", ready(2), ErrStopped, tries+1, tries)
	k.mode("")
	k.gives("a later one", ready(3), nil, tries+2, tries+1)
}

// As when the owner decided that it was made: nobody knows its number.
func TestAPullRequestWithoutANumber(t *testing.T) {
	k := publishing(t)
	k.Broker.Profiles[github.Pulls] = k.h // whose evidence names none
	for _, n := range []int{1, 2, 1} {    // the last time as an older one
		if made, err := k.Deliver(t.Context(), ready(n)); err == nil || !strings.Contains(err.Error(), "names no pull request") || made != (github.Pull{}) || len(k.g.Asked) != 0 {
			t.Errorf("%d: %+v %v, %v", n, made, err, k.g)
		}
	}
}

func TestWhichPullRequestShowsACommit(t *testing.T) {
	k := publishing(t)
	a, b := ready(1), ready(2)
	shows := func(what string, of Accepted, number int64, fails error) {
		t.Helper()
		var is int64
		branch := ""
		err := k.Broker.Published.Read(func(v *store.View) (err error) {
			is, branch, err = k.Shown(t.Context(), v, of.Item, of.Commit)
			return err
		})
		if is != number || !errors.Is(err, fails) || (branch == gittransport.Branch(of.Item)) != (fails == nil) {
			t.Errorf("%s: %d %q %v", what, is, branch, err)
		}
	}
	shows("nothing is there", a, 0, candidate.ErrNotYet)
	k.want("the branch", a.branchOnly(), nil, 1)
	shows("only the branch", a, 0, candidate.ErrNotYet)
	k.gives("the pull request", a, nil, 1, 1)
	shows("both", a, 1, nil)
	other := a
	other.Item = attempttest.ID("wi", 2)
	shows("another Work Item", other, 0, candidate.ErrNotYet)
	k.prepared(900, b)
	shows("a later one was never sent", a, 1, nil)
	shows("a later one that was never sent", b, 0, candidate.ErrNotYet)
	k.h.got = providerops.Outcome{Evidence: "GitHub says no"}
	if _, err := k.Deliver(t.Context(), b); err == nil {
		t.Error("it was refused")
	}
	shows("a later one was refused", a, 1, nil)
	k.h.got = providerops.Outcome{Why: "no reply"}
	k.gives("a later one without an answer", b, ErrWaits, 3, 1)
	shows("nobody knows what is there", a, 0, candidate.ErrNotYet)
	k.h.got = providerops.Outcome{Done: true, Evidence: "it holds it"}
	k.reconcile()
	shows("the later one", b, 1, nil)
	shows("the older one", a, 0, candidate.ErrNotYet)
}

func (a Accepted) branchOnly() Accepted { a.Title, a.Text = "", ""; return a }

// TestWhatIsAccepted compares a candidate's text with the one of the example that its evidence keeps.
func TestWhatIsAccepted(t *testing.T) {
	k := publishing(t)
	example, err := os.ReadFile("../../schemas/worker/examples/implementer.1.json")
	k.ok(err)
	message := fmt.Appendf(nil, `{"body":%s}`, example)
	first := map[string]any{"revision": json.Number("0")}
	plan, proof := attempttest.Fixture(t, "verification_plan", 0, attempttest.ID("vpl", 1), first), attempttest.Fixture(t, "verification_evidence", 1, attempttest.ID("evd", 2), first)
	exact := func(kind, prefix string) map[string]any {
		return map[string]any{"kind": kind, "id": attempttest.ID(prefix, 1), "revision": 1}
	}
	maps.Copy(proof["subject"].(map[string]any), map[string]any{"work_item": exact("work_item", "wi"), "verification_plan": exact("verification_plan", "vpl"), "baselines": []any{exact("delivery_baseline", "dbl")}})
	proof["scope"].(map[string]any)["requirements"] = []any{exact("requirement", "req")}
	far, odd := maps.Clone(proof), maps.Clone(proof) // the artifact of one isn't here, and the other's is no message
	far["id"], far["artifact"] = attempttest.ID("evd", 1), maps.Clone(proof["artifact"].(map[string]any))
	odd["id"], odd["artifact"] = attempttest.ID("evd", 3), maps.Clone(proof["artifact"].(map[string]any))
	bodies := [][]byte{message, []byte("no message")}
	for i, rec := range []map[string]any{proof, odd} {
		digest := fmt.Sprintf("%x", sha256.Sum256(bodies[i]))
		maps.Copy(rec["artifact"].(map[string]any), map[string]any{"digest": digest, "location": "sqlite:artifact_blob/" + digest, "size": len(bodies[i])})
	}
	_, err = k.db.Lane.Submit(t.Context(), attempttest.Command(4000), func(*store.View) (w store.Write, _ error) {
		for _, rec := range []map[string]any{plan, proof, far, odd} {
			candidate.Save(&w, rec)
		}
		w.Bodies, w.Proofs = bodies, w.Needs()
		return w, nil
	})
	k.ok(err)
	c := candidate.Candidate{Ref: store.Ref{Kind: "candidate", ID: attempttest.ID("cnd", 1), Revision: 1}, Verdict: candidate.Admitted, Item: store.Ref{Kind: "work_item", ID: attempttest.ID("wi", 1), Revision: 4},
		Commit: strings.Repeat("a", 40), Base: strings.Repeat("c", 40), Evidence: store.Ref{ID: attempttest.ID("evd", 2)}}
	given := candidate.Given{Tree: "/work", Commit: gittransport.Candidate{Before: "x", Paths: []string{"src/"}}}
	accept := func() (a Accepted, err error) {
		err = k.Broker.Published.Read(func(v *store.View) (err error) { a, err = Accept(t.Context(), v, c, given, "main"); return err })
		return a, err
	}
	a, err := accept()
	k.ok(err)
	for _, part := range []string{"Example: the name is checked first.", "- Example: a limit of this change.", "Made by PriFly for `" + c.Item.ID + "` (work_item, revision 4), at " + c.Commit} {
		if !strings.Contains(a.Text, part) {
			t.Errorf("no %q in %s", part, a.Text)
		}
	}
	want := Accepted{Item: c.Item.ID, Source: c.Ref, Tree: "/work", Candidate: gittransport.Candidate{Commit: c.Commit, Base: c.Base, Paths: []string{"src/"}}, Target: "main", Title: "Example: refuse an empty name", Text: a.Text}
	if !reflect.DeepEqual(a, want) {
		t.Errorf("%+v", a)
	}
	k.ok(json.Unmarshal([]byte(`{"updates":{"id":"cnd_2"}}`), &c)) // as it is saved
	if a, err := accept(); err != nil || a.Tree != "" {
		t.Error("PriFly made it itself:", a.Tree, err)
	}
	c.Evidence.ID = attempttest.ID("evd", 3) // its artifact is no message
	if _, err := accept(); err == nil || errors.Is(err, github.ErrText) {
		t.Error("a text that can't be read:", err)
	}
	c.Evidence.ID = attempttest.ID("evd", 1) // its artifact isn't there
	if _, err := accept(); !errors.Is(err, sql.ErrNoRows) {
		t.Error("a text that isn't there:", err)
	}
	c.Verdict = candidate.Incomplete
	if _, err := accept(); err == nil || !strings.Contains(err.Error(), "INCOMPLETE") {
		t.Error("one that wasn't admitted:", err)
	}
}
