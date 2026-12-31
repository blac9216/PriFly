package routes

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/store"
)

func (r *rig) see(s Seen) error {
	return submit(r.DB, ObserveType, func(v *store.View, w *store.Write) error { return Observe(ctx, v, w, s) })
}

func TestALaterLookStays(t *testing.T) {
	if its := Types()[ObserveType]; its.Shares(ObserveType) || !its.Shares("test.change") {
		t.Error("only a look waits until the one before is published")
	}
	r := begin(t)
	used := Seen{Account: "claude-main", State: "EXHAUSTED", Source: "HARNESS", At: start, Until: start.Add(time.Hour), Detail: "weekly limit"}
	later := Seen{Account: "claude-main", State: "AVAILABLE", Source: "OWNER", At: start.Add(time.Millisecond), Detail: "said so"}
	other := Seen{Account: "codex-main", State: "AVAILABLE", Source: "OWNER", At: start.Add(-time.Hour), Detail: "said so"}
	guess := Seen{Account: "x", State: "UNKNOWN", Source: "OWNER", At: start, Detail: "x"}
	for i, c := range []struct {
		Seen
		saved bool
	}{{used, true}, {used, false}, {later, true}, {later, false}, {used, false}, {other, true}, {guess, false}} {
		if err := r.see(c.Seen); (err == nil) != c.saved {
			t.Error(i, err)
		}
	}
	if err := r.Published.Read(func(v *store.View) error {
		_, rec, err := saved(ctx, v, "claude-main")
		if err != nil || rec["state"] != "AVAILABLE" || rec["source"] != "OWNER" || rec["detail"] != "said so" || rec["until"] != nil || !moment(rec, "observed_at").Equal(later.At) {
			t.Errorf("%v %v", rec, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWhatIsKnownOfAnAccount(t *testing.T) {
	r := begin(t)
	at := func(now time.Duration) { r.Chooser.Now = func() time.Time { return start.Add(now) } }
	see := func(account, state string, seen, until time.Duration) {
		t.Helper()
		s := Seen{Account: account, State: state, Source: "OWNER", At: start.Add(seen), Detail: "said so"}
		if until != 0 {
			s.Until = start.Add(until)
		}
		if err := r.see(s); err != nil {
			t.Fatal(err)
		}
	}
	is := func(name, quota string, words ...string) {
		t.Helper()
		if c := r.is(name, words...); c.Quota != quota {
			t.Errorf("%q, not %q", c.Quota, quota)
		}
	}
	none := func(passes bool, words ...string) {
		t.Helper()
		r.is("", words...)
		if _, err := r.choose(start); errors.Is(err, candidate.ErrBusy) != passes {
			t.Errorf("it passes by itself: %t: %v", !passes, err)
		}
	}
	const unknown = "UNKNOWN: nobody has looked"
	see("claude-main", "EXHAUSTED", -time.Hour, time.Hour)
	at(time.Hour - 1)
	is("codex", unknown, "claude-main is used up until 2026-12-28T02:00:00Z")
	see("codex-main", "EXHAUSTED", 0, 0)
	none(true, "claude-main is used up until", "codex-main was used up at 2026-12-28T01:00:00Z, says OWNER, and nobody knows until when")
	at(time.Hour)
	is("claude", "UNKNOWN: it was reset at 2026-12-28T02:00:00Z", "codex-main was used up")
	see("claude-main", "EXHAUSTED", time.Minute, 0)
	none(false, "claude-main was used up", "codex-main was used up")
	see("codex-main", "AVAILABLE", time.Minute, 2*time.Hour)
	is("codex", "AVAILABLE at 2026-12-28T01:01:00Z, says OWNER", "claude-main was used up")
	at(2 * time.Hour)
	is("codex", "UNKNOWN: it was reset at 2026-12-28T03:00:00Z")
	see("claude-main", "AVAILABLE", 2*time.Minute, 0)
	is("claude", "AVAILABLE at 2026-12-28T01:02:00Z, says OWNER", "claude comes first")
}

// Waiting is enough only if everything that is in the way passes by itself, and the project allows the Route.
func TestAnAccountThatIsUsedUpAndMore(t *testing.T) {
	r := begin(t)
	reset, renewed := start.Add(time.Hour), fmt.Errorf("it is being renewed: %w", candidate.ErrBusy)
	if err := r.see(Seen{Account: "claude-main", State: "EXHAUSTED", Source: "HARNESS", At: start, Until: reset, Detail: "weekly limit"}); err != nil {
		t.Fatal(err)
	}
	r.Chooser.Now = func() time.Time { return start }
	r.Table.Jobs[build] = []string{"claude"}
	for _, c := range []struct {
		signIn error
		passes bool
		words  []string
	}{
		{nil, true, []string{"is used up until"}},
		{renewed, true, []string{"is used up until", "; it is being renewed"}},
		{errors.New("sign in again"), false, []string{"is used up until", "; sign in again"}},
	} {
		r.Lasts = func(string, time.Time) error { return c.signIn }
		r.is("", c.words...)
		if _, err := r.choose(start); errors.Is(err, candidate.ErrBusy) != c.passes {
			t.Errorf("%v: it passes by itself: %t: %v", c.signIn, !c.passes, err)
		}
	}
	r.Lasts = func(string, time.Time) error { return nil }
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("codex")})
	r.is("", "the project doesn't allow it")
	if _, err := r.choose(start); errors.Is(err, candidate.ErrBusy) {
		t.Error("the project doesn't allow the one that comes free:", err)
	}
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("claude")})
	if err := r.see(Seen{Account: "claude-main", State: "AVAILABLE", Source: "HARNESS", At: start.Add(time.Minute), Detail: "it worked"}); err != nil {
		t.Fatal(err)
	}
	if c := r.is("claude"); c.Quota != "AVAILABLE at 2026-12-28T01:01:00Z, says HARNESS" {
		t.Error("the owner didn't say it:", c.Quota)
	}
	if err := r.see(Seen{Account: "claude-main", State: "EXHAUSTED", Source: "HARNESS", At: start.Add(2 * time.Minute), Detail: "no word of a reset"}); err != nil {
		t.Fatal(err)
	}
	r.Lasts = func(string, time.Time) error { return renewed }
	if _, err := r.choose(start); err == nil || errors.Is(err, candidate.ErrBusy) {
		t.Error("nobody knows until when, whatever the renewal does:", err)
	}
}
