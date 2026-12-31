package github

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/store"
)

const (
	squashed = "cccccccccccccccccccccccccccccccccccccccc"
	app      = "app[bot]"
	compared = "/compare/" + squashed + "...main"
)

// merged makes GitHub's answers those after somebody's merge with message.
func merged(all map[string]string, message, by string) {
	all[pr] = strings.Replace(strings.Replace(all[pr], "open", "closed", 1), `"merged":false`, `"merged":true,"merged_by":{"login":"`+by+`"},"merge_commit_sha":"`+squashed+`"`, 1)
	all["/commits/"+squashed] = `{"commit":{"message":"` + message + `"}}`
	all[compared] = `{"behind_by":0}`
}

func merging(t *testing.T) (k *desk, p *MergeProfile, all map[string]string, prepare func() string) {
	was := providerops.Later
	t.Cleanup(func() { providerops.Later = was })
	providerops.Later = func(context.Context, time.Duration) error { return nil }
	r, all, _ := rules(t)
	admitted, _, err := r.ReadPolicy(ctx, "main")
	k = open(t)
	k.ok(err)
	made := providerops.Obligation{ID: "x", Evidence: `{"pull_request":3}`, Payload: `{"title":"Add a thing"}`}
	p = &MergeProfile{r, admitted, func(context.Context, *store.View, Merge) error { return nil }}
	k.b.Profiles[Merges] = p
	return k, p, all, func() string {
		t.Helper()
		id, err := p.Prepare(ctx, k.b.Book, k.cmd(), "app", source, made, here)
		k.ok(err)
		return id
	}
}

func TestAMerge(t *testing.T) {
	k, p, all, prepare := merging(t)
	id := prepare()
	made := providerops.Obligation{Evidence: `{"pull_request":3}`, Payload: `{"title":"x"}`}
	if _, err := p.Prepare(ctx, k.b.Book, k.cmd(), "app", source, made, here); !errors.Is(err, providerops.ErrConflict) {
		t.Error("two at once:", err)
	}
	_, err := k.b.Prepare(ctx, k.cmd(), providerops.Operation{Profile: Merges, Identity: "app", Target: "x", Conflict: p.MergeScope("other"), Source: source, Payload: "{}"})
	k.ok(err) // a merge into another branch isn't held up
	_, err = k.b.Prepare(ctx, k.cmd(), providerops.Operation{Profile: Merges, Identity: "app", Target: "x", Conflict: (&Repo{Name: "one/three"}).MergeScope("main"), Source: source, Payload: "{}"})
	k.ok(err) // nor one in another repository
	p.Accepted = func(context.Context, *store.View, Merge) error { return errors.New("held") }
	if err := k.b.Send(ctx, id); err == nil || k.record(id).Step != providerops.Prepared || all["asked"] != "" {
		t.Error("not wanted any more:", err, all["asked"])
	}
	if _, err := p.Prepare(ctx, k.b.Book, k.cmd(), "app", source, made, here); err == nil || err.Error() != "held" {
		t.Error("not wanted at all:", err)
	}
	p.Accepted = func(_ context.Context, _ *store.View, m Merge) error {
		if m.Certificate != source || m.Seen.Head != here || m.Seen.Base != main {
			t.Errorf("%+v", m)
		}
		return nil
	}
	providerops.Later = func(context.Context, time.Duration) error { return errors.New("only a refusal is waited for") }
	k.ok(k.b.Send(ctx, id))
	if o := k.record(id); o.Identity != "app" || o.Step != providerops.Succeeded || o.Evidence != `{"pull_request":3,"head":"`+here+`","merged":"`+squashed+`"}` {
		t.Errorf("%s %s%s", o.Step, o.Evidence, o.Unknown)
	}
	if want := `{"commit_message":"PriFly-Operation: ` + id + `","commit_title":"Add a thing (#3)","merge_method":"squash","sha":"` + here + `"}`; all["asked"] != want {
		t.Error(all["asked"])
	}
}

// A refusal can be the answer to a second copy of the request, while GitHub still merges for the first.
func TestARefusedMergeWaitsForTheFirst(t *testing.T) {
	k, _, all, prepare := merging(t)
	for _, how := range []error{nil, errors.New("gone")} {
		maps.Copy(all, answers())
		id, asked := prepare(), 0 // for how many seconds
		all["PUT"] = "405"
		providerops.Later = func(_ context.Context, wait time.Duration) error {
			if asked += int(wait / time.Second); how == nil {
				merged(all, trailer(id), app)
			}
			return how
		}
		k.ok(k.b.Send(ctx, id))
		if o := k.record(id); asked != 15 || (o.Step == providerops.Succeeded) != (how == nil) || how != nil && (o.Step != providerops.Unknown || !strings.Contains(o.Unknown, "gone") || !strings.Contains(o.Unknown, "405")) {
			t.Errorf("%v, %d: %s %s%s", how, asked, o.Step, o.Evidence, o.Unknown)
		}
	}
}

func TestAMergeWithoutAnAnswer(t *testing.T) {
	k, _, all, prepare := merging(t)
	for _, c := range []struct {
		mode, step string // what becomes of the request, and what is known then
		then       func(a map[string]string, id string)
		after      string
	}{
		{"no reply", providerops.Succeeded, nil, ""},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "x\\n\\n"+trailer(id), app) }, providerops.Succeeded},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, trailer(id)+"\\n\\nCo-authored-by: x", app) }, providerops.Succeeded},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "by hand", "x") }, providerops.Failed},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "by hand", app) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "by hand", "") }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, trailer(id), "x") }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "see "+trailer(id), app) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) {
			merged(a, trailer(id), app)
			a[pr] = strings.Replace(a[pr], here, main, 1)
		}, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { a[pr] = strings.Replace(a[pr], here, main, 1) }, providerops.Failed},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { a[pr] = strings.Replace(a[pr], "open", "closed", 1) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { delete(a, pr) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { a[pr] = strings.Replace(a[pr], here, "", 1) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "", "x") }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { a[pr] = strings.Replace(a[pr], `"merged"`, `"x"`, 1) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, "by hand", "x"); delete(a, "/commits/"+squashed) }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, trailer(id), app); a[compared] = `{"behind_by":1}` }, providerops.Unknown},
		{"lost", providerops.Unknown, func(a map[string]string, id string) { merged(a, trailer(id), app); a[compared] = `{}` }, providerops.Unknown},
		{"405", providerops.Failed, nil, ""}, {"409", providerops.Failed, nil, ""}, {"403", providerops.Failed, nil, ""}, {"500", providerops.Unknown, nil, ""},
		{"400", providerops.Failed, nil, ""}, {"401", providerops.Failed, nil, ""}, {"404", providerops.Failed, nil, ""}, {"410", providerops.Failed, nil, ""}, {"422", providerops.Failed, nil, ""}, {"429", providerops.Failed, nil, ""}, {"408", providerops.Unknown, nil, ""},
		{"sent twice", providerops.Succeeded, nil, ""}, // and the answer is the refusal of the second
		{"sent twice, unread " + pr, providerops.Unknown, nil, ""}, {"sent twice, unread /commits/" + squashed, providerops.Unknown, nil, ""}, {"405, unread " + pr, providerops.Unknown, nil, ""},
	} {
		maps.DeleteFunc(all, func(string, string) bool { return true })
		maps.Copy(all, answers())
		id := prepare()
		all["PUT"], all["then"], _ = strings.Cut(c.mode, ", unread ")
		k.ok(k.b.Send(ctx, id))
		if o := k.record(id); o.Step != c.step || strings.Count(all["asked"], "sha") != 1 {
			t.Errorf("%s: %s %s%s", c.mode, o.Step, o.Evidence, o.Unknown)
		}
		if c.then != nil {
			c.then(all, id)
			k.ok(k.b.Reconcile(ctx))
		}
		if o := k.record(id); c.then != nil && o.Step != c.after || strings.Count(all["asked"], "sha") != 1 {
			t.Errorf("then %s, not %s: %s%s", o.Step, c.after, o.Evidence, o.Unknown)
		}
		maps.Copy(all, answers()) // and somebody else's merge frees the branch for the next case
		merged(all, "by hand", "x")
		k.ok(k.b.Reconcile(ctx))
		if o := k.record(id); strings.Contains(o.Evidence, "merged it") && o.Evidence != "x merged it with "+here+", as "+squashed {
			t.Error("who merged it, and as what:", o.Evidence)
		}
	}
}

func TestAMergeThatIsNotReadyAnyMore(t *testing.T) {
	k, p, all, prepare := merging(t)
	for _, c := range []change{{"the target moved", "/compare/" + main + "..." + here, `"behind_by":0`, `"behind_by":1`, ""}, {"a rule went", set, "non_fast_forward", "creation", ""}} {
		id, was := prepare(), all[c.path]
		c.in(t, all)
		k.ok(k.b.Send(ctx, id))
		if o := k.record(id); o.Step != providerops.Failed || !strings.HasPrefix(o.Evidence, providerops.Unsent) || all["asked"] != "" {
			t.Errorf("%s: %s %s %s", c.what, o.Step, o.Evidence, all["asked"])
		}
		all[c.path] = was
	}
	signs := 0 // how often it signs in
	p.Token = func(context.Context) (string, error) {
		if signs--; signs == 0 {
			return "", errors.New("signed out")
		}
		return "the token", nil
	}
	_, err := p.Ready(ctx, p.Admitted, 3, here)
	k.ok(err)
	id := prepare()
	signs = 1 + signs/-2 // for the merge itself, once it was ready
	k.ok(k.b.Send(ctx, id))
	if o := k.record(id); o.Step != providerops.Failed || o.Evidence != providerops.Unsent+"signed out" || all["asked"] != "" {
		t.Error("signed out:", o.Step, o.Evidence, all["asked"])
	}
	signs, id = 0, prepare()
	p.Admitted.Branch = "other"
	if err := k.b.Send(ctx, id); err == nil || k.record(id).Step != providerops.Prepared {
		t.Error("under another policy:", err)
	}
	p.Admitted.Branch, p.Name = "main", "one/three"
	if err := k.b.Send(ctx, id); err == nil || k.record(id).Step != providerops.Prepared {
		t.Error("another repository:", err)
	}
	if o := p.Look(ctx, k.record(id)); o.Done || o.Evidence != "" || !strings.Contains(o.Why, "not for this repository") {
		t.Errorf("read in another repository: %+v", o)
	}
}
