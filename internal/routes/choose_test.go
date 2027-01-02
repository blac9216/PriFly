package routes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

var (
	ctx   = context.Background()
	start = attempttest.Start
	tid   = attempttest.ID
)

func submit(db *attempttest.DB, kind string, how func(*store.View, *store.Write) error) error {
	a, err := db.Lane.Submit(ctx, store.Command{ID: candidate.NewID("cmd"), Type: kind, TypeVersion: 1, Actor: tid("act", 1), Correlation: "test",
		RequestDigest: strings.Repeat("b", 64)}, func(v *store.View) (w store.Write, err error) { return w, how(v, &w) })
	if err == nil && a.Disposition != publication.Released {
		err = errors.New("not published")
	}
	return err
}

// rig has a project that allows both Routes.
type rig struct {
	*testing.T
	*attempttest.DB
	Chooser
}

func begin(t *testing.T) *rig {
	types := map[string]publication.Type{"test.change": {Needs: []string{"test.change"}}}
	r := &rig{T: t, DB: attempttest.Begin(t, types)}
	var err error
	if r.Table, err = Read([]byte(table)); err != nil {
		t.Fatal(err)
	}
	r.Chooser.Now = func() time.Time { return start.In(time.FixedZone("", 3600)) }
	r.Lasts = func(string, time.Time) error { return nil }
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("claude"), r.ref("codex")})
	for n := range 2 {
		r.change(tid("att", n+1), "state", "TERMINATED")
	}
	return r
}

func (r *rig) ref(name string) map[string]any {
	return map[string]any{"kind": "route", "id": r.Table.ID(name)}
}

func (r *rig) change(id, key string, to any) {
	r.Helper()
	if err := submit(r.DB, "test.change", func(v *store.View, w *store.Write) error {
		rec, err := candidate.Record(ctx, v, id)
		if err == nil {
			rec[key] = to
			candidate.Save(w, rec)
		}
		return err
	}); err != nil {
		r.Fatal(err)
	}
}

func (r *rig) choose(until time.Time) (c Choice, err error) {
	if e := r.Published.Read(func(v *store.View) error { c, err = r.Choose(ctx, v, tid("prj", 1), build, until); return nil }); e != nil {
		r.Fatal(e)
	}
	return c, err
}

// is checks what is chosen, and that what is said of the others, or of none, has each of the words.
func (r *rig) is(name string, words ...string) Choice {
	r.Helper()
	c, err := r.choose(start.Add(90 * time.Minute))
	said, _ := json.Marshal(c.Others)
	if name == "" && (!errors.Is(err, candidate.ErrNotYet) || c.Route != "") || name != "" && (err != nil || c.Route != r.Table.ID(name)) || c.Name != name {
		r.Errorf("not %q: %+v, %v", name, c, err)
	}
	for _, word := range words {
		if !strings.Contains(string(said), word) || name == "" && !strings.Contains(err.Error(), word) {
			r.Errorf("nothing says %q: %s, %v", word, said, err)
		}
	}
	return c
}

func TestTheFirstThatCan(t *testing.T) {
	r := begin(t)
	c := r.is("claude", "claude comes first")
	if c.Policy != "p1" || c.Job != build || c.At != start || c.Account != "claude-main" || !strings.HasPrefix(c.Quota, "UNKNOWN") {
		t.Errorf("%+v", c)
	}
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("codex")})
	r.is("codex", "the project doesn't allow it")
	r.change(tid("prj", 1), "allowed_routes", []any{})
	r.is("", "the project doesn't allow it")
	if _, err := r.choose(start); !strings.Contains(err.Error(), build+" now: claude: the project doesn't allow it; codex: the project") {
		t.Error(err)
	}
	r.Table.Jobs = nil
	if _, err := r.choose(start); err == nil || !strings.Contains(err.Error(), "none is admitted") {
		t.Error(err)
	}
}

// used saves what ties Routes' IDs to their content, as an attempt does.
func (r *rig) used(names ...store.Name) error {
	return submit(r.DB, "test.change", func(v *store.View, w *store.Write) error {
		rec, err := candidate.Record(ctx, v, tid("prj", 1))
		rec["name"] = rec["name"].(string) + "."
		candidate.Save(w, rec)
		w.Names = names
		return err
	})
}

func TestOtherContentNeedsAnotherID(t *testing.T) {
	for name, of := range map[string]struct {
		id, other string // other is chosen once this one's ID isn't allowed
		changes   [][2]string
	}{
		"claude": {one, "codex", [][2]string{{`"effort": "high"`, `"effort": "low"`}, {`"overage": "off"`, `"overage": "not offered"`}}}, // of the Route, and of its account
		"codex":  {two, "claude", [][2]string{{`"effort": "xhigh"`, `"effort": "low"`}}},                                                 // and no attempt used the Route before it
	} {
		r := begin(t)
		if err := r.used(r.Table.Name(name)); err != nil {
			t.Fatal(err)
		}
		r.is("claude")
		for _, change := range of.changes {
			now := strings.Replace(table, change[0], change[1], 1)
			var err error
			if r.Table, err = Read([]byte(now)); err != nil {
				t.Fatal(err)
			}
			if c, err := r.choose(start); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), "ran on "+name+" with other content") || c.Name != "" {
				t.Error(name, change, c, err)
			}
			if err := r.used(r.Table.Name(name)); err == nil {
				t.Error("one ID stands for two Routes")
			}
			if r.Table, err = Read([]byte(strings.Replace(now, of.id, "rte_"+strings.Repeat("d", 32), 1))); err != nil {
				t.Fatal(err)
			}
			r.is(of.other, "the project doesn't allow it") // it is a new Route
		}
	}
}

// TestAllAlteredRoutesAreNamed always finds the same words, and an unused Route isn't among them.
func TestAllAlteredRoutesAreNamed(t *testing.T) {
	r := begin(t)
	raw := strings.Replace(table, `"routes": {`, `"routes": {"spare": {"id": "rte_`+strings.Repeat("e", 32)+`", "harness": "codex-cli", "version": "0.177.4", "image": "sha256:`+strings.Repeat("a", 64)+`", "model": "gpt-5.6-sol", "effort": "low", "account": "codex-main", "evidence": "x"}, `, 1)
	var err error
	if r.Table, err = Read([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := r.used(r.Table.Name("codex"), r.Table.Name("claude")); err != nil {
		t.Fatal(err)
	}
	for id, route := range r.Table.Routes {
		route.Effort = "medium"
		r.Table.Routes[id] = route
	}
	for range 20 {
		if err := r.Published.Read(func(v *store.View) error { return r.Table.Kept(ctx, v) }); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), "ran on claude, codex with other") {
			t.Fatal(err)
		}
	}
}

func TestASignInHasToLast(t *testing.T) {
	r := begin(t)
	r.Lasts = func(account string, until time.Time) error {
		if account == "claude-main" && until.Equal(start.Add(90*time.Minute)) {
			return errors.New("its sign-in ends before")
		}
		return nil
	}
	r.is("codex", "ends before")
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("claude")})
	r.is("", "ends before", "the project doesn't allow it")
	r.change(tid("prj", 1), "allowed_routes", []any{r.ref("codex")})
	r.Lasts = func(account string, _ time.Time) error { t.Error("nobody may use", account); return nil }
	r.Table.Jobs[build] = []string{"claude"}
	r.is("", "the project doesn't allow it")
}

func TestUnreadableStateChoosesNothing(t *testing.T) {
	r := begin(t)
	var err error
	if e := r.Published.Read(func(v *store.View) error { _, err = r.Choose(ctx, v, tid("prj", 9), build, start); return nil }); e != nil || err == nil || !strings.Contains(err.Error(), "no such record") || errors.Is(err, candidate.ErrNotYet) {
		t.Error(e, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if e := r.Published.Read(func(v *store.View) error { err = r.Table.Kept(gone, v); return nil }); e != nil || !errors.Is(err, context.Canceled) {
		t.Error(e, err)
	}
}

func TestARouteIsWhatItSays(t *testing.T) {
	a, _ := Read([]byte(table))
	for _, change := range [][2]string{{"claude-opus-5-6", "claude-opus-5-7"}, {`"overage": "off"`, `"overage": "not offered"`}, {"run 1", "run 3"}} {
		b, err := Read([]byte(strings.Replace(table, change[0], change[1], 1)))
		if err != nil || string(a.Content("claude")) == string(b.Content("claude")) || string(a.Content("codex")) != string(b.Content("codex")) {
			t.Error(change, err)
		}
	}
	until := func(day string) Table {
		b, err := Read([]byte(strings.Replace(table, `"harness": "claude-code"`, `"until": "`+day+`T00:00:00Z", "harness": "claude-code"`, 1)))
		if err != nil || b.Accounts["claude-main"].Until == nil {
			t.Fatal(err)
		}
		return b
	}
	if string(until("2027-11-27").Content("claude")) != string(until("2027-11-28").Content("claude")) {
		t.Error("a new token of Claude Code makes another Route")
	}
}
