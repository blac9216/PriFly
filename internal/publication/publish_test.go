package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/query"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

// remote is a port whose answers the test chooses.
type remote struct {
	mu     sync.Mutex
	groups []Group
	answer func(Group) error
	paid   []*r2transport.Ticket
	ends   bool // the last caller may end it
}

func (r *remote) Publish(ctx context.Context, g Group, k *r2transport.Ticket) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	r.groups, r.paid, r.ends = append(r.groups, g), append(r.paid, k), ctx.Done() != nil
	answer := r.answer
	r.mu.Unlock()
	if answer == nil {
		return nil
	}
	return answer(g)
}

func (r *remote) all() []Group {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.groups)
}

func (r *remote) set(answer func(Group) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answer = answer
}

// purse has a new ticket for everyone, or answers with take.
type purse struct {
	mu    sync.Mutex
	take  func() (*r2transport.Ticket, <-chan struct{}, error)
	out   map[*r2transport.Ticket]int // how often each was given back
	size  store.Size                  // of the last group that asked
	limit func(store.Size) (<-chan struct{}, error)
}

func (p *purse) Take(_ context.Context, _ *store.View, writes store.Size, had *r2transport.Ticket) (t *r2transport.Ticket, wait <-chan struct{}, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.size = writes
	if p.limit != nil {
		if wait, err := p.limit(writes); wait != nil || err != nil {
			return nil, wait, err
		}
	}
	a, _ := (&r2transport.Adapter{Name: "x", Generation: 7}).Open(r2transport.Grant{ID: "g", Generation: 7, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"a/"}, Room: r2transport.Room{Bytes: 1 << 30, Writes: 4096, Requests: 10_000}, Until: time.Now().Add(time.Minute)})
	if t, _ = a.Ticket(r2transport.Room{Bytes: 100, Writes: 10, Requests: 10}); p.take != nil {
		t, wait, err = p.take()
	}
	if had != nil && t != nil {
		t = had
	} else if t != nil {
		p.out[t] = 0
	}
	return t, wait, err
}

func (p *purse) Give(t *r2transport.Ticket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.out[t]++
}

// back checks that n tickets were taken, and each was given back once.
func (p *purse) back(t *testing.T, n int) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, times := range p.out {
		if times != 1 || len(p.out) != n {
			t.Fatalf("tickets given back: %v, want each of %d once", p.out, n)
		}
	}
}

type rig struct {
	db   *store.DB
	snap *query.Snapshot
	port *remote
	pub  *publisher
	dir  string
	*purse
}

// open opens a publisher on dir, which holds the database and a copy of its published position.
func open(t *testing.T, dir string, port *remote) *rig {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	view, err := store.OpenView(ctx, filepath.Join(dir, "seed.db"))
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{db: db, snap: query.New(view), port: port, dir: dir, purse: &purse{out: map[*r2transport.Ticket]int{}}}
	if r.pub, err = newPublisher(ctx, db, port, r.snap, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return r
}

func start(t *testing.T) *rig {
	t.Helper()
	ctx, dir := context.Background(), t.TempDir()
	path := filepath.Join(dir, "factory.db")
	if err := store.Create(ctx, path, tid("fac", 1), "v-test", time.Now); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Copy(ctx, filepath.Join(dir, "seed.db")), db.Close()); err != nil {
		t.Fatal(err)
	}
	return open(t, dir, &remote{})
}

func command(n int, kind, body string) store.Command {
	return store.Command{ID: tid("cmd", n), Type: kind, TypeVersion: 1, Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat(body, 64)}
}

// project writes revision of a project.
func project(n int, revision int64) store.Write {
	rec := map[string]any{"kind": "project", "schema_version": 1, "id": tid("prj", 1), "revision": revision, "name": "p", "system_boundary": "b",
		"owner": map[string]any{"kind": "actor", "id": tid("act", 1)}, "baseline_policy": map[string]any{"kind": "policy", "id": tid("pol", 1), "revision": 1},
		"allowed_routes": []any{}, "documentation_locations": []any{}, "validation_environments": []any{}, "standards_profiles": []any{}}
	records := []map[string]any{rec}
	if revision == 1 { // it names a policy
		records = append(records, map[string]any{"kind": "policy", "schema_version": 1, "id": tid("pol", 1), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "statement": "no paid API"})
	}
	return store.Write{Command: command(n, "project.change", "a"), Records: records, Events: []store.Event{{ID: tid("evt", n), Type: "project.changed", TypeVersion: 1,
		Subject: store.Ref{Kind: "project", ID: tid("prj", 1), Revision: revision}}}}
}

// shows is what a reader sees: the sequence, the project's revision, and the events.
func (r *rig) shows(t *testing.T) (s string) {
	t.Helper()
	ctx := context.Background()
	if err := r.snap.Read(func(v *store.View) error {
		b, _, err := v.Record(ctx, tid("prj", 1))
		if err != nil {
			return err
		}
		var rec struct{ Revision int }
		_ = json.Unmarshal(b, &rec)
		events, err := v.Events(ctx, 0, 100)
		s = fmt.Sprintf("sequence %d, project %d, %d events", v.Sequence(), rec.Revision, len(events))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// commit saves a project's revision n as command n, and returns the group that this leaves.
func (r *rig) commit(t *testing.T, n int) Group {
	t.Helper()
	if _, err := r.db.Write(context.Background(), project(n, int64(n))); err != nil {
		t.Fatal(err)
	}
	g, err := r.pub.committed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestShowsOnlyWhatIsPublished(t *testing.T) {
	r, ctx, lost := start(t), context.Background(), errors.New("no reply")
	if g, err := r.pub.committed(ctx); err != nil || g.Last != 0 {
		t.Fatalf("a group of nothing: %+v %v", g, err)
	}
	for n := 1; n <= 3; n++ {
		g := r.commit(t, n)
		if g.First != int64(n) || g.Last != int64(n) || len(g.Commands) != 1 || g.Commands[0] != tid("cmd", n) {
			t.Fatalf("group %d is %+v", n, g)
		}
		before := r.shows(t)
		r.port.set(func(Group) error { return lost })
		for range 2 {
			if err := r.pub.publish(ctx, g, nil); !errors.Is(err, lost) || r.shows(t) != before {
				t.Fatalf("not published: %v, readers see %s", err, r.shows(t))
			}
		}
		r.port.set(nil)
		// Published, but the copy can't be made. It is not published twice.
		r.pub.dir = filepath.Join(r.dir, "missing")
		for range 2 {
			if err := r.pub.publish(ctx, g, nil); !errors.Is(err, os.ErrNotExist) || r.shows(t) != before {
				t.Fatalf("not shown: %v, readers see %s", err, r.shows(t))
			}
		}
		r.pub.dir = r.dir
		if err := r.pub.publish(ctx, g, nil); err != nil || r.shows(t) != fmt.Sprintf("sequence %d, project %d, %d events", n, n, n) {
			t.Fatalf("%v, readers see %s", err, r.shows(t))
		}
		if len(r.port.groups) != 3*n || !reflect.DeepEqual(r.port.groups[3*n-1], g) {
			t.Fatalf("published %+v", r.port.groups)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "published-*")); len(left) != 1 {
		t.Errorf("copies left: %v", left)
	}
	if err := r.pub.publish(ctx, Group{First: 3, Last: 3}, nil); err != nil || len(r.port.groups) != 9 {
		t.Errorf("a group that is shown already: %v", err)
	}
	if _, err := newPublisher(ctx, r.db, r.port, r.snap, r.dir); err != nil {
		t.Errorf("a database at the published position: %v", err)
	}
	other := start(t)
	other.commit(t, 1)
	other.commit(t, 2) // one less than published
	if _, err := newPublisher(ctx, other.db, other.port, r.snap, other.dir); !errors.Is(err, ErrBehind) {
		t.Fatalf("a database behind the published position: %v", err)
	}
	other.db.Close()
	_, closed := newPublisher(ctx, other.db, other.port, other.snap, other.dir)
	if _, err := other.pub.committed(ctx); err == nil || closed == nil || errors.Is(closed, ErrBehind) {
		t.Errorf("a database that can't be read gives %v and %v", err, closed)
	}
}

// odd is a database whose copies go wrong.
type odd struct {
	Local
	copy func(path string) error
}

func (o odd) Copy(_ context.Context, path string) error { return o.copy(path) }

func TestABadCopyIsNotShown(t *testing.T) {
	r, ctx := start(t), context.Background()
	if err := r.pub.publish(ctx, r.commit(t, 1), nil); err != nil {
		t.Fatal(err)
	}
	old, before, g := filepath.Join(r.dir, "published-1.db"), r.shows(t), r.commit(t, 2)
	stale := func(path string) error {
		b, err := os.ReadFile(old)
		return errors.Join(err, os.WriteFile(path, b, 0o600))
	}
	for want, copy := range map[string]func(string) error{
		"open copy":            func(path string) error { return os.WriteFile(path, []byte("cut short"), 0o600) },
		"at sequence 1, not 2": stale,
	} {
		r.pub.db = odd{r.db, copy}
		if err := r.pub.publish(ctx, g, nil); err == nil || !strings.Contains(err.Error(), want) || r.shows(t) != before {
			t.Errorf("a copy that must fail with %q: %v, readers see %s", want, err, r.shows(t))
		}
	}
	r.pub.db = r.db
	both := r.commit(t, 3) // against the rule: something is committed meanwhile
	if err := r.pub.publish(ctx, g, nil); err == nil || !strings.Contains(err.Error(), "at sequence 3, not 2") || r.shows(t) != before {
		t.Errorf("a command that is not published is copied: %v, readers see %s", err, r.shows(t))
	}
	if left, _ := filepath.Glob(filepath.Join(r.dir, "published-*")); len(left) != 1 || left[0] != old || len(r.port.groups) != 2 {
		t.Errorf("copies left: %v, published %+v", left, r.port.groups)
	}
	two, three := tid("cmd", 2), tid("cmd", 3)
	for _, g := range []Group{{3, 3, []string{three}}, {3, 3, []string{two, three}}, {2, 3, []string{three}}, {1, 3, []string{two, three}}, {2, 3, []string{two, three, three}}} {
		if err := r.pub.publish(ctx, g, nil); err == nil || len(r.port.groups) != 2 || r.shows(t) != before {
			t.Errorf("group %+v, where %+v is committed: %v, readers see %s", g, both, err, r.shows(t))
		}
	}
	// A leftover has the name of the next copy, and readers get that copy before this change.
	next := filepath.Join(r.dir, "published-3.db")
	if err := os.WriteFile(next, []byte("left"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.pub.db = odd{r.db, func(path string) error {
		first := filepath.Join(r.dir, "first.db")
		err := errors.Join(r.db.Copy(ctx, path), r.db.Copy(ctx, first))
		v, e := store.OpenView(ctx, first)
		return errors.Join(err, e, r.snap.Swap(v))
	}}
	if err := r.pub.publish(ctx, both, nil); err == nil || !reflect.DeepEqual(both, Group{2, 3, []string{two, three}}) || !strings.Contains(err.Error(), "not a later one") {
		t.Errorf("a refused change: %v", err)
	}
	if _, err := os.Stat(next); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused copy is kept: %v", err)
	}
}
