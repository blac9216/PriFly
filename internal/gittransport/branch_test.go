//go:build linux

package gittransport

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

var item, source = attempttest.ID("wi", 1), store.Ref{Kind: "work_item", ID: attempttest.ID("wi", 1), Revision: 1}

type desk struct {
	*github
	b    *providerops.Broker
	d    *attempttest.DB
	base string
	n    int
}

func onDesk(t *testing.T) *desk {
	g, base := there(t)
	d := attempttest.Begin(t, providerops.Types())
	b := &providerops.Broker{Book: &providerops.Book{Lane: d.Lane, Published: d.Published, Generation: 7, Actor: "act_00000000000000000000000000000001"},
		Profiles: map[providerops.ProfileID]providerops.Profile{Branches: g.c}}
	return &desk{github: g, b: b, d: d, base: base}
}

// there runs Git in the provider's repository.
func (k *desk) there(args ...string) string { return worker{k.T, k.dir}.git(args...) }

// prepare prepares the publication of a commit as an item's branch, which is said to hold before.
func (k *desk) prepare(item, at, before string, paths ...string) (id string, err error) {
	k.n++
	return k.c.Publish(ctx, k.b.Book, store.Command{ID: attempttest.ID("cmd", 100+k.n), Actor: k.b.Actor, Correlation: "x"}, "app", item,
		source, k.tree, Candidate{Commit: at, Base: k.base, Before: before, Paths: paths})
}

// work commits a change and prepares its publication.
func (k *desk) work(before string) (id, at string) {
	k.Helper()
	at = k.commit("src/a.go", strings.Repeat("x\n", k.n+1))
	id, err := k.prepare(item, at, before, "src/")
	k.must(err)
	return id, at
}

// want says what the branch must hold, which step the obligation has, and how many changes were sent.
func (k *desk) want(id, holds, step string, pushes int32) (now providerops.Obligation) {
	k.Helper()
	at, others := "", 0
	for line := range strings.Lines(k.there("for-each-ref", "--format=%(objectname) %(refname)") + "\n") {
		if commit, ok := strings.CutSuffix(line, " refs/heads/prifly/"+item+"\n"); ok {
			at = commit
		} else if others++; line != k.base+" refs/heads/main\n" || others > 1 {
			k.Error("something else was changed:", line)
		}
	}
	err := k.b.Published.Read(func(v *store.View) error {
		raw, _, err := v.Record(ctx, id)
		return errors.Join(err, json.Unmarshal(raw, &now))
	})
	if err != nil || at != holds || now.Step != step || k.pushes.Load() != pushes {
		k.Errorf("it holds %q, not %q; it is %q, not %q; %d were sent, not %d; %v", at, holds, now.Step, step, k.pushes.Load(), pushes, err)
	}
	return now
}

func TestWhatIsPrepared(t *testing.T) {
	k := onDesk(t)
	at := k.commit("src/a.go", "x\n")
	next := k.commit("src/a.go", "y\n")
	worker{t, k.c.Dir}.git("fetch", "-q", k.tree, next+":refs/provider/next")
	for _, c := range [][3]string{{item, "", "docs/"}, {item, next, "src/"}, // not its files, or not what comes after the branch
		{"main", "", "src/"}, {"x" + item, "", "src/"}, {item + "0", "", "src/"}, {item + "/x", "", "src/"}, {"wi_" + strings.Repeat("A", 32), "", "src/"}} {
		if _, err := k.prepare(c[0], at, c[1], c[2]); err == nil || errors.Is(err, ErrRefused) != (c[0] == item) {
			t.Error(c, err)
		}
	}
	id, err := k.prepare(item, at, "", "src/")
	k.must(err)
	if _, err := k.prepare(item, at, "", "src/"); !errors.Is(err, providerops.ErrConflict) {
		t.Error("the same branch again:", err)
	}
	all, err := k.b.Open(ctx)
	k.must(err)
	var p Push
	k.must(json.Unmarshal([]byte(all[0].Payload), &p))
	want := providerops.Operation{Profile: Branches, Identity: "app", Target: k.c.Remote, Conflict: k.c.Remote + " prifly/" + item, Source: source, Payload: all[0].Payload}
	if len(all) != 1 || all[0].ID != id || all[0].Operation != want || p != (Push{Branch: "prifly/" + item, Commit: at, Pack: p.Pack}) || p.Pack < 100 {
		t.Errorf("%+v", all)
	}
	id, err = k.prepare(attempttest.ID("wi", 2), at, k.base, "src/") // another branch
	k.must(err)
	all, err = k.b.Open(ctx)
	k.must(err)
	for _, o := range all {
		if k.must(json.Unmarshal([]byte(o.Payload), &p)); o.ID == id && (p.Before != k.base || o.Source != source) {
			t.Errorf("%+v", o)
		}
	}
	if k.pushes.Load() != 0 {
		t.Error("something was sent")
	}
}

// A Worker chooses the names of its files, and the reason that is saved can hold one before anything was looked for in it.
func TestAReasonThatIsASecret(t *testing.T) {
	k := onDesk(t)
	at := k.commit("docs/"+secret, "x\n")
	hidden := "the reason itself looks like a secret, such as a file's name"
	for _, c := range []struct{ tree, scanner, why string }{{"", k.c.Scanner, NotTaken + "refused: " + hidden}, {"", "/none", NotTaken + "refused: nobody could look for secrets in the reason, so it isn't told: "}, {"/" + secret, k.c.Scanner, NotChecked + hidden}} {
		k.tree += c.tree // the third isn't there
		k.c.Scanner = c.scanner
		_, err := k.prepare(item, at, "", "src/")
		var all []providerops.Obligation
		k.must(k.b.Published.Read(func(v *store.View) (err error) {
			all, err = providerops.History(ctx, v, Scope(k.c.Remote, item))
			return err
		}))
		if want := providerops.NeverArmed + c.why; err == nil || strings.Contains(err.Error(), secret) || errors.Is(err, ErrRefused) != (c.tree == "") || len(all) == 0 || !strings.HasPrefix(all[0].Evidence, want) || strings.Contains(all[0].Evidence, secret) || strings.Contains(all[0].Evidence, "/none") != (c.scanner == "/none") {
			t.Errorf("%v\n%+v\nwant %s", err, all, want)
		}
	}
}

func TestABranchIsPublished(t *testing.T) {
	k := onDesk(t)
	id, one := k.work("")
	k.want(id, "", providerops.Prepared, 0)
	k.write("../copy.git/hooks/pre-push", "#!/bin/sh\nexit 1\n") // Git's own hooks have no say
	k.must(k.b.Send(ctx, id))
	if o := k.want(id, one, providerops.Succeeded, 1); o.Evidence != "prifly/"+item+" holds "+one {
		t.Error(o.Evidence)
	}
	id, two := k.work(one) // a correction
	k.must(k.b.Send(ctx, id))
	k.want(id, two, providerops.Succeeded, 2)
	id, _ = k.work("") // it is said not to exist
	k.must(k.b.Send(ctx, id))
	k.want(id, two, providerops.Failed, 2)
}

func TestAPushWithNoAnswer(t *testing.T) {
	for _, mode := range []string{"no reply", "half a reply", "lost"} {
		k := onDesk(t)
		id, at := k.work("")
		k.mode.Store(mode)
		token := k.c.Token
		k.c.Token = func(c context.Context) (string, error) {
			if k.pushes.Load() > 0 { // nor can anybody ask what became of it
				return "", errors.New("gone")
			}
			return token(c)
		}
		k.must(errors.Join(k.b.Send(ctx, id), k.b.Reconcile(ctx)))
		holds := map[string]string{"no reply": at, "half a reply": at}[mode]
		if o := k.want(id, holds, providerops.Unknown, 1); !strings.Contains(o.Unknown, "gone") || !strings.Contains(k.c.Look(ctx, o).Why, "gone") {
			t.Error("it doesn't say why:", o.Unknown)
		}
		k.c.Token = token
		k.must(k.b.Reconcile(ctx))
		if mode != "lost" { // it is there
			k.want(id, at, providerops.Succeeded, 1)
			continue
		}
		if k.want(id, "", providerops.Unknown, k.pushes.Load()); k.pushes.Load() == 1 {
			t.Error("it was not sent again")
		}
		k.mode.Store("")
		k.must(k.b.Reconcile(ctx))
		k.want(id, at, providerops.Succeeded, k.pushes.Load())
	}
}

// Something on the way sends the request twice, and only the answer to the second comes back: refused.
func TestAPushThatIsRepeated(t *testing.T) {
	k := onDesk(t)
	id, at := k.work("")
	k.mode.Store("sent twice")
	k.must(k.b.Send(ctx, id))
	k.want(id, at, providerops.Succeeded, 1)
	id, _ = k.work(at)
	k.mode.Store("half a reply, and lost") // it doesn't say that the branch was refused
	k.must(k.b.Send(ctx, id))
	if o := k.want(id, at, providerops.Unknown, 2); !strings.Contains(o.Unknown, at) || !strings.Contains(o.Unknown, "exit status") {
		t.Error("it doesn't say why:", o.Unknown)
	}
}

// A request that arrives late changes nothing any more, once the branch has gone on. Else it couldn't be sent again.
func TestALateRequest(t *testing.T) {
	k := onDesk(t)
	id, one := k.work("")
	k.mode.Store("lost")
	k.must(k.b.Send(ctx, id))
	k.mode.Store("")
	late := k.late.Load().(func())
	k.must(k.b.Reconcile(ctx))
	id, two := k.work(one)
	k.must(k.b.Send(ctx, id))
	late()
	k.want(id, two, providerops.Succeeded, k.pushes.Load())
	k.there("update-ref", "-d", "refs/heads/prifly/"+item)
	late() // as a control: it is a whole request
	k.want(id, one, providerops.Succeeded, k.pushes.Load())
}

func TestSomebodyElseChangedIt(t *testing.T) {
	k := onDesk(t)
	id, _ := k.work("")
	k.there("update-ref", "refs/heads/prifly/"+item, k.base)
	k.must(k.b.Send(ctx, id))
	k.want(id, k.base, providerops.Failed, 0) // refused before it was sent
	id, _ = k.work(k.base)
	k.mode.Store("lost")
	k.must(k.b.Send(ctx, id))
	k.mode.Store("")
	k.there("update-ref", "-d", "refs/heads/prifly/"+item)
	k.must(k.b.Reconcile(ctx))
	if k.want(id, "", providerops.Unknown, 1); k.asked.Load() != 2 { // one for each that was sent
		t.Error("it holds neither the new commit nor the old one, and it was tried again")
	}
}

// large is more than Git keeps before it sends. It asks first then, with a request that changes nothing.
func TestALargePush(t *testing.T) {
	k := onDesk(t)
	content := make([]byte, 3<<20)
	_, _ = rand.Read(content)
	at := k.commit("src/a", string(content))
	id, err := k.prepare(item, at, "", "src/")
	k.must(errors.Join(err, k.b.Send(ctx, id)))
	k.want(id, at, providerops.Succeeded, 1)
}

func TestGitHubRefuses(t *testing.T) {
	for how, want := range map[string]string{"": providerops.Failed, "nobody can ask then": providerops.Unknown, "the second time": providerops.Unknown} {
		k := onDesk(t)
		id, _ := k.work("")
		pushes, token := int32(1), k.c.Token
		if how == "the second time" { // that says nothing of the first, which may still arrive
			pushes = 2
			k.mode.Store("lost")
			k.must(k.b.Send(ctx, id))
			k.mode.Store("")
		}
		k.write("../there/repository.git/hooks/pre-receive", "#!/bin/sh\necho no; exit 1\n")
		k.c.Token = func(c context.Context) (string, error) {
			if how == "nobody can ask then" && k.pushes.Load() > 0 {
				return "", errors.New("gone")
			}
			return token(c)
		}
		if k.b.Send(ctx, id); how == "the second time" { // it isn't sent this way
			k.must(k.b.Reconcile(ctx))
		}
		if o := k.want(id, "", want, pushes); how == "" && !strings.Contains(o.Evidence, "pre-receive hook declined") {
			t.Error("it doesn't say why:", o.Evidence)
		}
	}
}

func TestNoOtherBranch(t *testing.T) {
	k := onDesk(t)
	at, own := k.commit("src/a.go", "x\n"), worker{t, k.c.Dir}
	for i, c := range []struct{ target, taken, payload string }{
		{k.c.Remote, at, `"branch":"main","commit":"` + at + `"`},
		{k.c.Remote, at, `"branch":"prifly/main","commit":"` + at + `"`},
		{"https://example.com/x.git", at, `"branch":"prifly/` + item + `","commit":"` + at + `"`},
		{k.c.Remote, "x", `"branch":"prifly/` + item + `","commit":"x"`},
		{k.c.Remote, at, `"branch":"prifly/` + item + `","commit":"` + at + `","before":"main"`},
		{k.c.Remote, "x", `"branch":"prifly/` + item + `","commit":"` + at + `"`}, // it was never checked
	} {
		id, err := k.b.Prepare(ctx, store.Command{ID: attempttest.ID("cmd", 100+i), Actor: k.b.Actor, Correlation: "x"},
			providerops.Operation{Profile: Branches, Identity: "app", Target: c.target, Conflict: c.target + c.taken + c.payload, Source: source, Payload: "{" + c.payload + "}"})
		k.must(err)
		own.git("fetch", "-q", k.tree, at+":refs/taken/"+c.taken)
		if err := k.b.Send(ctx, id); err == nil {
			t.Error("it was sent:", c)
		}
		o := k.want(id, "", providerops.Prepared, 0)
		if _, err := k.c.what(o); err != nil { // the profile alone would refuse it too
			if sent, seen := k.c.Send(ctx, o), k.c.Look(ctx, o); sent.Done || sent.Evidence != "nothing was sent: "+err.Error() || seen.Evidence != "" || seen.Why != err.Error() {
				t.Error(sent, seen)
			}
		} else if i != 5 {
			t.Error("it is taken for one of ours:", c)
		}
		own.git("update-ref", "-d", "refs/taken/"+c.taken)
	}
}

// waits makes every wait of the profile short, and calls do in it.
func waits(do func(time.Duration) error) {
	providerops.Later = func(_ context.Context, wait time.Duration) error { return do(wait) }
}

func init() { waits(func(time.Duration) error { return nil }) }

// Something on the way sends the push twice, and the second is refused while the first is still being carried out.
func TestARefusalWaitsForTheFirst(t *testing.T) {
	defer func(was func(context.Context, time.Duration) error) { providerops.Later = was }(providerops.Later)
	for how, want := range map[string]string{"it arrives": providerops.Succeeded, "it never comes": providerops.Failed, "the caller goes": providerops.Unknown} {
		k := onDesk(t)
		id, at := k.work("")
		hook, asked := "../there/repository.git/hooks/pre-receive", 0
		k.write(hook, "#!/bin/sh\nexit 1\n")
		k.mode.Store("the first is late")
		waits(func(wait time.Duration) error {
			if asked++; wait != time.Minute || asked > 1 {
				t.Error(how, wait, asked)
			}
			switch how {
			case "it arrives":
				k.write(hook, "#!/bin/sh\nexit 0\n")
				k.late.Load().(func())()
			case "the caller goes":
				return context.Canceled
			}
			return nil
		})
		k.must(k.b.Send(ctx, id))
		if want != providerops.Succeeded {
			at = ""
		}
		if o := k.want(id, at, want, 1); asked != 1 || want == providerops.Unknown && !strings.Contains(o.Unknown, context.Canceled.Error()) {
			t.Error(how, asked, o.Unknown)
		}
	}
	waits(func(time.Duration) error { t.Error("it waits for nothing"); return nil })
	k := onDesk(t)
	id, one := k.work("")
	k.must(k.b.Send(ctx, id))
	k.there("update-ref", "refs/heads/prifly/"+item, k.base)
	id, _ = k.work(one) // Git here sees that the branch holds something else
	k.must(k.b.Send(ctx, id))
	k.want(id, k.base, providerops.Failed, 1)
	id, _ = k.work(one)
	token, reads := k.c.Token, 0
	k.c.Token = func(c context.Context) (string, error) {
		if reads++; reads == 2 { // after that no the branch is set back
			k.there("update-ref", "refs/heads/prifly/"+item, one)
		}
		return token(c)
	}
	k.must(k.b.Send(ctx, id))
	k.want(id, one, providerops.Failed, 1)
	k.c.Token = token
	k.there("update-ref", "refs/heads/prifly/"+item, k.base)
	k.write("../there/repository.git/hooks/pre-receive", "#!/bin/sh\nenv -u GIT_QUARANTINE_PATH git update-ref refs/heads/prifly/"+item+" "+one+"\nexit 1\n")
	id, _ = k.work(k.base) // it changes while the push is on its way
	k.must(k.b.Send(ctx, id))
	k.want(id, one, providerops.Failed, 2)
}

// All pushes since a release may take 1 GiB together (C4). A release forgets only what is settled.
func TestAllPushesHaveOneLimit(t *testing.T) {
	k, from := onDesk(t), int64(0)
	k.c.Since = func(context.Context, *store.View) (int64, error) { return from, nil }
	release := func() { k.must(k.b.Published.Read(func(v *store.View) error { from = v.Sequence(); return nil })) }
	first, at := k.work("")
	k.must(k.b.Withdraw(ctx, first, "x"))
	for n, o := range []providerops.Operation{{Profile: providerops.ProfileID{Name: "x", Version: 1}, Target: k.c.Remote}, {Profile: Branches, Target: "https://example.com/another"}} {
		o.Identity, o.Conflict, o.Source, o.Payload = "app", fmt.Sprint(n), source, `{"pack":0}` // neither is a push to this repository
		_, err := k.b.Prepare(ctx, store.Command{ID: attempttest.ID("cmd", 50+n), Actor: k.b.Actor, Correlation: "x"}, o)
		k.must(err)
	}
	push := func(pack any) string {
		k.n++
		branch := fmt.Sprintf("prifly/wi_%032x", 100+k.n)
		id, err := k.b.Prepare(ctx, store.Command{ID: attempttest.ID("cmd", 100+k.n), Actor: k.b.Actor, Correlation: "x"}, providerops.Operation{Profile: Branches, Identity: "app", Target: k.c.Remote,
			Conflict: branch, Source: source, Payload: fmt.Sprintf(`{"branch":%q,"commit":%q,"before":"","pack":%v}`, branch, at, pack)})
		k.must(err)
		return id
	}
	send := func(what, id string, room bool) {
		t.Helper()
		if err := k.b.Send(ctx, id); room && err != nil || !room && !errors.Is(err, ErrRoom) {
			t.Errorf("%s: %v", what, err)
		}
	}
	send("half of it", push(allPushes/2), true)
	large, small := push(allPushes/2+1), push(1)
	send("a byte too much", large, false)
	send("a small one beside it", small, false)
	k.must(k.b.Withdraw(ctx, large, "x"))
	send("once that is withdrawn", small, true)
	odd, small := push(`"many"`), push(1)
	send("beside one that says no number", small, false)
	k.must(errors.Join(k.b.Withdraw(ctx, odd, "x"), k.b.Withdraw(ctx, small, "x")))
	unknown := push(0)
	send("one whose size nobody knows", unknown, false)
	release()
	send("the same after a release", unknown, false)
	small = push(1)
	send("another beside it", small, false)
	k.must(k.b.Withdraw(ctx, unknown, "x"))
	send("once that is settled", small, true)
	release()
	k.mode.Store("half a reply, and lost")
	large = push(allPushes)
	send("all of it, after a release", large, true)
	if all, err := k.b.Open(ctx); err != nil || !slices.ContainsFunc(all, func(o providerops.Obligation) bool { return o.ID == large && o.Step == providerops.Unknown }) {
		t.Error(all, err)
	}
	k.mode.Store("")
	release()
	small = push(1)
	send("beside one that may have arrived", small, false)
	k.must(k.b.Reconcile(ctx))
	send("once it is known that it did", small, true)
	over, stop := context.WithCancel(ctx)
	stop()
	if err := k.b.Published.Read(func(v *store.View) error { return k.c.room(over, v) }); err == nil || errors.Is(err, ErrRoom) {
		t.Error("the pushes can't be read:", err)
	}
	k.c.Since = func(context.Context, *store.View) (int64, error) { return 0, errors.New("not known") }
	if err := k.b.Send(ctx, push(1)); err == nil || errors.Is(err, ErrRoom) {
		t.Error("nobody knows since when:", err)
	}
}

// A checkpoint says when its files were copied, and its commit can be published once more by the same attempt.
func TestACheckpointIsPublished(t *testing.T) {
	k := onDesk(t)
	k.n++
	c := Candidate{Commit: k.commit("src/a.go", "x\n"), Base: k.base, Paths: []string{"src/"}, At: time.Date(2026, 12, 30, 1, 0, 0, 0, time.FixedZone("x", 3600))}
	for pushes := range int32(2) {
		id, err := k.c.Publish(ctx, k.b.Book, store.Command{ID: attempttest.ID("cmd", int(10+pushes)), Actor: k.b.Actor, Correlation: "x"}, "app", item, source, k.tree, c)
		k.must(errors.Join(err, k.b.Send(ctx, id)))
		p, err := Pushed(k.want(id, c.Commit, providerops.Succeeded, 1))
		if err != nil || p.At != time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC) || p.Before != c.Before {
			t.Errorf("%+v %v", p, err)
		}
		c.Before, c.Own = c.Commit, true
	}
}
