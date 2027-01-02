package publication

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// proving is a database whose groups are proved over a stand-in for the storage, on one grant.
type proving struct {
	*rig
	*Prover
	s3    *replicatest.S3
	grant *r2transport.Account
	via   *r2transport.Transport
	n     int   // committed
	from  int64 // proved
	pubAt uint64
	image string // recorded for pubAt
}

func prove(t *testing.T, copier func(p *proving) Replica) *proving {
	p := &proving{rig: start(t), s3: &replicatest.S3{Objects: map[string][]byte{}, Page: 3}}
	back := httptest.NewServer(p.s3)
	t.Cleanup(back.Close)
	at, _ := url.Parse(back.URL)
	clients := map[string]r2transport.Client{ReaderClient: {Prefix: "db/1/"}, LitestreamClient: {Secret: r2transport.Hide("door"), Prefix: "db/1/"}, PlanClient: {Secret: r2transport.Hide("door"), Prefix: "db/1/"}, AuditClient: {Secret: r2transport.Hide("door"), Prefix: "db/1/"}, SeedClient: {Secret: r2transport.Hide("door"), Prefix: "db/1/"}, CoordinationClient: {Prefix: "coordination.json"}}
	p.via = r2transport.New(r2transport.Transport{Storage: at, Bucket: "b", Region: "auto", Clients: clients, Charge: func(c string, r r2transport.Request) (func(r2transport.Record), error) { return p.Charge(c, r) }, Done: func(r2transport.Record) {}}, &http.Transport{})
	p.Prover = &Prover{Local: p.db, Factory: p.db.Factory(), Reader: p.via.For(ReaderClient), Meter: &r2transport.Meter{}, Image: &replica.Image{Path: filepath.Join(p.dir, "image.db")}, Lineage: "db/1/", Published: func() (uint64, string, error) { return p.pubAt, p.image, nil }}
	p.renew(t)
	p.Replica = copier(p)
	return p
}

// renew charges everything to a new grant.
func (p *proving) renew(t *testing.T) {
	p.grant = granted(t, r2transport.Room{Bytes: 1 << 30, Writes: 4096, Requests: 10_000})
	for _, c := range LitestreamClients {
		p.Meter.Use(c, p.grant)
	}
}

// group commits n commands, and proves them on a part of the grant.
func (p *proving) group(t *testing.T, n int) (g Group, r *Receipt, err error) {
	t.Helper()
	g.First, g.Last = p.from+1, p.from
	for range n {
		p.next(t)
	}
	for ; g.Last < int64(p.n); g.Last++ {
		g.Commands = append(g.Commands, tid("cmd", int(g.Last+1)))
	}
	if r, err = p.round(t, g); err == nil {
		p.from, p.pubAt, p.image = g.Last, p.Image.At, r.Image
	}
	return g, r, err
}

func (p *proving) next(t *testing.T) {
	p.n++
	p.commit(t, p.n)
}

func (p *proving) round(t *testing.T, g Group) (*Receipt, error) {
	t.Helper()
	part, err := p.grant.Reserve(r2transport.Room{Bytes: 100 << 20, Writes: 100, Requests: 200}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer part.Release()
	return p.Prove(t.Context(), g, part, part)
}

// copier copies the database's file as Litestream does: one file for each position, with the pages that changed.
type copier struct {
	*proving
	db     *sql.DB
	pages  []byte
	at     uint64
	syncs  int
	fails  error
	before func() error // may fail before anything is stored
	extra  bool         // it stores one more position, with nothing in it
	says   uint64       // once, in place of the position
	whole  bool
	was    map[uint64][]byte // of each position
	seeds  []uint64
	stock  func(b []byte) ([]byte, error) // in place of what a restore gives
}

func (c *copier) Sync(ctx context.Context) (uint64, error) {
	if c.syncs++; c.fails != nil {
		return 0, c.fails
	}
	if c.before != nil {
		if err := c.before(); err != nil {
			return 0, err
		}
	}
	// While somebody else has the database open, it may move less, or nothing (-1), and says so without an error.
	for busy, logged, moved := 0, -1, 0; logged < 0 || moved != logged; {
		if err := c.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logged, &moved); err != nil {
			return 0, err
		}
	}
	next, err := os.ReadFile(filepath.Join(c.dir, "factory.db"))
	for more := true; more && err == nil; more, c.extra = c.extra, false {
		if c.whole {
			c.pages = nil
		}
		c.at++
		b, key := replicatest.File(c.at, c.pages, next), "db/1/"+replicatest.Name(c.at)
		var ended func(r2transport.Record)
		if ended, err = c.Charge(LitestreamClient, r2transport.Request{Method: "PUT", Key: key, Body: b}); err == nil {
			ended(r2transport.Record{Status: 200})
			c.s3.Objects[key], c.pages, c.was[c.at] = b, next, next
		}
	}
	if at := c.says; at != 0 {
		c.says = 0
		return at, err
	}
	return c.at, err
}

// Restore is a stock restore. It reads other files than the proof does.
func (c *copier) Restore(ctx context.Context, client string, at uint64, path string) (err error) {
	ended, err := c.Meter.Charge(client, r2transport.Request{Method: "GET", Key: "db/1/0009/x.ltx"})
	if err != nil {
		return err
	}
	ended(r2transport.Record{Status: 200})
	if _, limited := ctx.Deadline(); !limited {
		return errors.New("the restore has no limit")
	}
	if _, err := os.Lstat(path); err == nil {
		return errors.New("a restore writes only a new file")
	}
	c.seeds = append(c.seeds, at)
	b := slices.Clone(c.was[at])
	if c.stock != nil {
		b, err = c.stock(b)
	}
	return errors.Join(err, os.WriteFile(path, b, 0o600))
}

func (c *copier) Digests() (string, string) { return replica.Pinned, digest("its settings") }

// copied is a proving over a copier, with the image at the first position.
func copied(t *testing.T) (*proving, *copier) {
	c := &copier{was: map[uint64][]byte{}}
	p := prove(t, func(p *proving) Replica { c.proving = p; return c })
	var err error
	if c.db, err = sql.Open("sqlite", filepath.Join(p.dir, "factory.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.db.Close() })
	if _, err := c.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.seed(t, 1, c.pages)
	return p, c
}

func (p *proving) seed(t *testing.T, at uint64, b []byte) {
	t.Helper()
	if err := os.WriteFile(p.Image.Path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	p.Image.At, p.Image.SHA256 = at, digest(string(b))
	p.pubAt, p.image = at, p.Image.SHA256
}

func TestAGroupIsProvedByWhatTheStorageHolds(t *testing.T) {
	p, c := copied(t)
	for n := range 6 { // the first has no command: what is published is proved again after a restart
		c.extra = n == 3 // the position is the one that the sync reports, and not the one expected
		before := len(p.s3.Seen)
		g, r, err := p.group(t, n)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != "INCREMENTAL" || r.First != g.First || r.Last != g.Last || r.TXID != fmt.Sprintf("%016x", c.at) || r.Image != digest(string(c.pages)) || r.Image != p.Image.SHA256 || r.Lineage != "db/1/" || len(r.Members) != n {
			t.Fatalf("group %+v: %+v", g, r)
		}
		for i, m := range r.Members {
			if s, _, _ := p.db.Result(t.Context(), g.Commands[i]); m.Command != g.Commands[i] || m.Result != digest(string(s.Result)) {
				t.Errorf("member %d: %+v", i, m)
			}
		}
		if r.Tools != (Tools{replica.Pinned, digest("its settings"), "github.com/superfly/ltx v0.5.3"}) {
			t.Errorf("%+v", r.Tools)
		}
		syncs := c.syncs
		if again, err := p.round(t, g); err != nil || again.Image != r.Image || c.syncs != syncs {
			t.Errorf("asked again: %+v, %v", again, err)
		}
		if read := len(p.s3.Seen) - before; read != 1 && !(n == 3 && read == 2) && n > 0 {
			t.Errorf("%d files were read", read)
		}
	}
}

func TestAnotherDatabaseProvesNothing(t *testing.T) {
	for what, damage := range map[string]func(p *proving, c *copier, g Group){
		"missing":             func(p *proving, c *copier, _ Group) { delete(p.s3.Objects, "db/1/"+replicatest.Name(c.at)) },
		"an earlier position": func(p *proving, c *copier, _ Group) { c.at = 0; p.at = 0 },
		"a later command":     func(p *proving, c *copier, _ Group) { p.next(t); p.synced = 0 },
		"another Factory":     func(p *proving, c *copier, _ Group) { p.Factory = tid("fac", 2) },
		"another result":      func(p *proving, _ *copier, g Group) { p.Local = other{p.Local, g, " "} }, // the first one's is right
		"another order":       func(p *proving, _ *copier, g Group) { slices.Reverse(g.Commands); p.Local = other{p.Local, g, ""} },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p, c := copied(t)
			if _, _, err := p.group(t, 1); err != nil {
				t.Fatal(err)
			}
			published := p.Image.At
			p.s3.Answer = func(*http.Request) int { return 403 }
			g, _, err := p.group(t, 2)
			if err == nil || errors.Is(err, replica.ErrDoubt) || p.Image.At != published {
				t.Fatal("a refused read is no doubt:", err)
			}
			seen := len(p.s3.Seen)
			for _, wrong := range []Group{{g.First - 1, g.Last - 1, g.Commands}, {g.First, g.Last, []string{g.Commands[0], tid("cmd", 99)}}, {g.First, g.Last, g.Commands[:1]}} {
				if _, err := p.round(t, wrong); err == nil || len(p.s3.Seen) != seen {
					t.Errorf("%+v is not what was committed: %v", wrong, err)
				}
			}
			p.s3.Answer = nil
			damage(p, c, g)
			if r, err := p.round(t, g); !errors.Is(err, replica.ErrDoubt) || r != nil {
				t.Fatalf("%+v, %v", r, err)
			}
			if _, err := os.Stat(p.Image.Path); !errors.Is(err, os.ErrNotExist) || p.Image.At != 0 {
				t.Error("the image is still there")
			}
		})
	}
}

// other is a database whose results are not what the storage holds.
type other struct {
	Local
	g     Group // has its commands in this order
	space string
}

func (o other) Result(ctx context.Context, c string) (store.Stored, bool, error) {
	s, found, err := o.Local.Result(ctx, c)
	i := slices.Index(o.g.Commands, c)
	s.Sequence, s.Result = o.g.First+int64(i), append(s.Result, strings.Repeat(o.space, i)...)
	return s, found, err
}

// leaving is a context that ends once the image is written.
type leaving struct {
	context.Context
	*replica.Image
}

func (l leaving) Err() error {
	if b, _ := os.ReadFile(l.Path); digest(string(b)) != l.SHA256 {
		return context.Canceled
	}
	return nil
}

func (l leaving) Done() <-chan struct{} {
	done := make(chan struct{})
	if l.Err() != nil {
		close(done)
	}
	return done
}

func TestACallerWhoGivesUpIsNoDoubt(t *testing.T) {
	p, c := copied(t)
	p.next(t)
	ctx := leaving{t.Context(), &replica.Image{Path: p.Image.Path, SHA256: p.Image.SHA256}}
	if r, err := p.Prove(ctx, Group{1, 1, []string{tid("cmd", 1)}}, p.grant, p.grant); ctx.Err() == nil || err != nil || r.Last != 1 || p.Image.At != c.at {
		t.Errorf("%+v, %v; the image is at %d", r, err, p.Image.At)
	}
}

func TestARoundGoesOnWhereTheLastOneEnded(t *testing.T) {
	t.Parallel()
	p, c := copied(t)
	var told []string
	p.Restored = func(at uint64, image string, err error) {
		told = append(told, fmt.Sprint(at, image == p.image, errors.Is(err, replica.ErrMismatch)))
	}
	c.fails = errors.New("away")
	g, _, err := p.group(t, 1)
	if !errors.Is(err, c.fails) {
		t.Fatal(err)
	}
	c.fails, c.extra = nil, true
	asked := 0
	p.s3.Answer = func(*http.Request) int { // the second file can't be read for a whole round
		if asked++; asked > 1 {
			return 503
		}
		return 0
	}
	if _, err := p.round(t, g); !errors.Is(err, storage.ErrRanOut) || p.Image.At != 1 || c.syncs != 3 {
		t.Fatalf("%v, image at %d, %d syncs", err, p.Image.At, c.syncs)
	}
	p.s3.Answer, p.s3.Seen = nil, nil
	if r, err := p.round(t, g); err != nil || r.TXID != "0000000000000003" || c.syncs != 3 || len(p.s3.Seen) != 1 {
		t.Fatalf("%+v, %v, %d syncs, read %v", r, err, c.syncs, p.s3.Seen)
	}
	c.whole = true
	if g, _, err = p.group(t, 1); err != nil || p.Image.At != 4 {
		t.Errorf("a file with every page: %v, image at %d", err, p.Image.At)
	}
	rot(t, p)
	g, _, err = p.group(t, 1)
	image, _ := os.ReadFile(p.Image.Path)
	if !errors.Is(err, replica.ErrMismatch) || errors.Is(err, replica.ErrDoubt) || p.Image.At != 4 || digest(string(image)) != p.Image.SHA256 || fmt.Sprint(told) != fmt.Sprintf("[%d true true]", p.pubAt) {
		t.Errorf("a damaged row in it: %v, image at %d, told %q", err, p.Image.At, told)
	}
	p.Restored = nil
	if _, err := p.round(t, g); !errors.Is(err, replica.ErrMismatch) || c.syncs != 6 {
		t.Errorf("with nobody to tell, and with a new copy: %v, %d syncs", err, c.syncs)
	}
}

// rot changes the result of the first command, as damage on the disk would.
func rot(t *testing.T, p *proving) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(p.dir, "factory.db"))
	if err == nil {
		_, err = db.Exec("UPDATE command_result SET disposition = 'REJECTED' WHERE id = (SELECT command_id FROM application_transaction ORDER BY sequence LIMIT 1)")
	}
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestWhoIsCharged(t *testing.T) {
	p, _ := copied(t)
	round, _ := p.grant.Reserve(r2transport.Room{Bytes: 1 << 20, Writes: 5, Requests: 5}, 0)
	p.next(t)
	g := Group{1, 1, []string{tid("cmd", 1)}}
	if _, err := p.Prove(t.Context(), g, round, round); err != nil || len(round.Ends()) != 2 {
		t.Errorf("the round's account sent %v, %v", round.Ends(), err)
	}
	// A round with no room sends nothing, and Litestream is back on the grant after it.
	none, _ := p.grant.Reserve(r2transport.Room{}, 0)
	p.next(t)
	g = Group{2, 2, []string{tid("cmd", 2)}}
	if _, err := p.Prove(t.Context(), g, none, none); !errors.Is(err, r2transport.ErrNoRoom) {
		t.Error(err)
	}
	put := r2transport.Request{Method: "PUT", Key: "db/1/0000/x"}
	if ended, err := p.Charge(LitestreamClient, put); err != nil {
		t.Errorf("Litestream after a round: %v", err)
	} else {
		ended(r2transport.Record{Status: 200})
	}
	if _, err := p.Reader.Send(t.Context(), storage.Request{Key: "db/1/0000/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Errorf("the reader after a round: %v", err)
	}
	p.Meter.Use(CompactionClient, nil)
	if _, err := p.Charge(LitestreamClient, put); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Errorf("Litestream without a grant: %v", err)
	}
}

// A compacted file or a snapshot that comes during a proof takes nothing from the round, and is the grant's in full.
func TestLargeFilesAreTheGrants(t *testing.T) {
	p, _ := copied(t)
	round, _ := p.grant.Reserve(r2transport.Room{Bytes: 100, Writes: 1, Requests: 2}, 0)
	p.Meter.Use(LitestreamClient, round) // as during a proof
	send := func(client, method, key string, size int) error {
		_, err := p.Charge(client, r2transport.Request{Method: method, Key: key, Query: url.Values{"prefix": {"db/1/"}}, Body: make([]byte, size)})
		return err
	}
	for _, level := range []string{"0001", "0002", "0003", "0009"} {
		if err := errors.Join(send(LitestreamClient, "GET", "db/1/0000/x.ltx", 0), send(LitestreamClient, "PUT", "db/1/"+level+"/x.ltx", 1000)); err != nil {
			t.Errorf("level %s: %v", level, err)
		}
	}
	if err := errors.Join(send(LitestreamClient, "PUT", "db/1/0000/x.ltx", 100), send(LitestreamClient, "GET", "", 0)); err != nil {
		t.Errorf("the group's own file and a list have no room left: %v", err)
	}
	if list, plan := send(LitestreamClient, "GET", "", 0), send(PlanClient, "GET", "db/1/0000/x.ltx", 0); !errors.Is(list, r2transport.ErrNoRoom) || !errors.Is(plan, r2transport.ErrNoGrant) {
		t.Errorf("one list more: %v; another client: %v", list, plan)
	}
}

// The real grants pay for a compacted file, and a new grant that opens during a proof takes nothing of it over.
func TestSavedGrantsPayForCompaction(t *testing.T) {
	p, _ := copied(t)
	g := grants(always(fits))
	g.Meter, g.Clients = p.Meter, LitestreamClients
	opens := func(n int) *r2transport.Account {
		w := issue(n, 1<<30)
		w.Records[0]["prefixes"] = []any{"db/1/"}
		p.saves(t, w)
		if err := p.opens(g, n); err != nil {
			t.Fatal(err)
		}
		return g.live.Load().Account
	}
	sends := func(level string, from *r2transport.Account, bytes int64) {
		t.Helper()
		left := func() int64 { return reflect.ValueOf(from).Elem().FieldByName("left").Field(0).Int() }
		before := left()
		ended, err := p.Charge(LitestreamClient, r2transport.Request{Method: "PUT", Key: "db/1/" + level + "/x.ltx", Body: make([]byte, bytes)})
		if err != nil {
			t.Fatal(err)
		}
		ended(r2transport.Record{Status: 200})
		if left() != before-bytes {
			t.Errorf("level %s left %d of %d bytes", level, left(), before)
		}
	}
	first := opens(1)
	sends("0001", first, 1000)
	round, _ := p.grant.Reserve(r2transport.Room{Bytes: 100, Writes: 1, Requests: 1}, 0)
	p.Meter.Use(LitestreamClient, round) // as during a proof
	second := opens(2)
	sends("0000", round, 100)
	sends("0002", second, 1000)
}

// litestream is the real program for p's database, which PRIFLY_LITESTREAM names.
func litestream(t *testing.T, p *proving, config string) *replica.Litestream {
	program := os.Getenv("PRIFLY_LITESTREAM")
	if program == "" {
		t.Skip("PRIFLY_LITESTREAM names no Litestream")
	}
	dir, err := os.MkdirTemp("", "ls")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := replica.Start(t.Context(), replica.Setup{Program: program, SHA256: replica.Pinned, Dir: dir, Database: filepath.Join(p.dir, "factory.db"), Bucket: "b", Prefix: "db/1/", Door: p.via,
		Client: LitestreamClient, Config: config, Secret: "door", Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Stop() })
	return l
}

// withLitestream is a proving over the real program, with the image at the first position.
func withLitestream(t *testing.T, config string) (*proving, *replica.Litestream) {
	var l *replica.Litestream
	p := prove(t, func(p *proving) Replica { l = litestream(t, p, config); return l })
	first, err := l.Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.seed(t, first, p.stock(t, l, first))
	return p, l
}

// stock is the database as Litestream itself restores it.
func (p *proving) stock(t *testing.T, l *replica.Litestream, at uint64) []byte {
	t.Helper()
	out := filepath.Join(l.Dir, "stock.db")
	os.Remove(out)
	p.Meter.Use(PlanClient, granted(t, r2transport.Room{Requests: 5000}))
	defer p.Meter.Use(PlanClient, nil)
	if err := l.Restore(t.Context(), PlanClient, at, out); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	return b
}

func TestWithLitestream(t *testing.T) {
	p, l := withLitestream(t, "")
	groups := func(n int) {
		t.Helper()
		for i := range n {
			if _, _, err := p.group(t, 1+i%3); err != nil {
				t.Fatalf("group %d: %v", i, err)
			}
		}
		if p.Image.SHA256 != digest(string(p.stock(t, l, p.Image.At))) {
			t.Fatalf("position %d: the image is not the stock restore", p.Image.At)
		}
	}
	groups(30)
	plan := &Planner{Plan: l.Plan, Meter: p.Meter, Position: func() uint64 { return p.Image.At }}
	part, _ := p.grant.Reserve(planRoom, 0)
	if err := plan.Measure(t.Context(), part); err != nil || plan.files == 0 || plan.lists == 0 {
		t.Errorf("a plan of %d files and %d lists: %v", plan.files, plan.lists, err)
	}
	away := func(status int) {
		p.s3.Lock()
		defer p.s3.Unlock()
		p.s3.Answer = func(*http.Request) int { return status }
	}
	away(503)
	g, _, err := p.group(t, 1)
	if err == nil {
		t.Fatal("proved while the storage was away")
	}
	away(0)
	round, _ := p.grant.Reserve(r2transport.Room{Bytes: 100 << 20, Writes: 100, Requests: 200}, 0)
	r, err := p.Prove(t.Context(), g, round, round)
	if err != nil {
		t.Fatal(err)
	}
	sent := false
	for asked, end := range round.Ends() {
		sent = sent || asked.Method == "PUT" && asked.Key == "db/1/0000/"+r.TXID+"-"+r.TXID+".ltx" && asked.Query == "x-id=PutObject" && end == r2transport.Succeeded
	}
	if p.from = g.Last; !sent {
		t.Errorf("the round doesn't say that it sent the group's file: %v", round.Ends())
	}
	exec.Command("pkill", "-KILL", "-f", l.Dir).Run()
	time.Sleep(200 * time.Millisecond)
	groups(1) // it is started again
	p.s3.Lock()
	defer p.s3.Unlock()
	for _, k := range p.s3.Seen {
		if !strings.HasPrefix(k, "GET ") && !strings.HasPrefix(k, "PUT ") {
			t.Errorf("sent %s", k)
		}
	}
}

// V03d (D4): 500 publications across compactions at every level and a snapshot, and at every position the stock restore.
// Only the intervals differ from the approved settings, so that this takes a minute and not days.
func TestFiveHundredGroupsWithLitestream(t *testing.T) {
	approved, sum := replica.Settings()
	p, l := withLitestream(t, approved+"snapshot:\n  interval: 9s\nlevels:\n  - interval: 1s\n  - interval: 3s\n  - interval: 7s\n")
	p.s3.Page = 1000
	images := map[uint64]string{}
	for i := range 500 {
		if i%50 == 0 { // a grant is too small for all
			p.renew(t)
		}
		_, rec, err := p.group(t, 1)
		if err != nil {
			t.Fatalf("group %d: %v", i, err)
		} else if rec.Tools.Config == sum {
			t.Fatal("a receipt names settings that were not used")
		}
		images[p.Image.At] = rec.Image
	}
	for at, image := range images {
		if digest(string(p.stock(t, l, at))) != image {
			t.Errorf("position %d is not the stock restore", at)
		}
	}
	levels := map[string]int{}
	for k := range p.s3.Objects {
		levels[strings.Split(strings.TrimPrefix(k, "db/1/"), "/")[0]]++
	}
	for _, l := range []string{"0000", "0001", "0002", "0003", "0009"} {
		if levels[l] == 0 {
			t.Errorf("no file at level %s: %v", l, levels)
		}
	}
	t.Log(len(images), "positions,", levels)
}

// checked asks SQLite whether something of the file is damaged.
func checked(path string) error {
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	says := ""
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&says); says != "ok" {
		return errors.Join(err, errors.New("damaged: "+says))
	}
	return nil
}

// commit saves one more command, which nobody publishes. The grants were the first.
func (h *halted) commit(t *testing.T) {
	t.Helper()
	h.n++
	if _, err := h.db.Write(t.Context(), project(h.n, int64(h.n-1))); err != nil {
		t.Fatal(err)
	}
}

func TestTheServedCopyIsTheOnlyOne(t *testing.T) {
	const long = "what the owner reads. "
	for name, damage := range map[string]func(t *testing.T, path string, h *halted){
		"sound": func(*testing.T, string, *halted) {},
		"cut":   func(t *testing.T, path string, _ *halted) { os.Truncate(path, 5*4096) },
		"torn": func(t *testing.T, path string, _ *halted) { // it still opens, and has the right sequence
			b, _ := os.ReadFile(path)
			os.WriteFile(path, append(b[:len(b)-4096], make([]byte, 4096)...), 0o600)
		},
		"a page is empty": func(t *testing.T, path string, _ *halted) { // the last of the long record. SQLite's check passes it
			whole, _ := os.ReadFile(path)
			for at := 0; at < len(whole); at += 4096 {
				b := bytes.Clone(whole)
				if clear(b[at : at+4096]); !bytes.Contains(whole[at:at+4096], []byte(long)) {
					continue
				}
				os.WriteFile(path, b, 0o600)
				if v, err := store.OpenView(t.Context(), path); err == nil {
					b, _, err := v.Record(t.Context(), tid("prj", 1))
					if err = errors.Join(err, v.Close(), checked(path)); err == nil && bytes.Count(b, []byte(long)) < 1000 {
						return
					}
				}
			}
			t.Fatal("no page is missed by the check")
		},
		"gone": func(t *testing.T, path string, _ *halted) { os.Remove(path) },
		"of another sequence": func(t *testing.T, path string, h *halted) {
			os.Remove(path)
			if err := h.db.Copy(t.Context(), path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _ := copied(t)
			h := halt(t, p, func(w *store.Write) {
				more := project(1, 1)
				more.Records[0]["system_boundary"] = strings.Repeat(long, 1000)
				w.Records, w.Events = append(w.Records, more.Records...), append(w.Events, more.Events...)
			})
			if _, err := h.db.Write(t.Context(), project(2, 2)); err != nil { // it is ahead of what readers may see
				t.Fatal(err)
			}
			path := filepath.Join(h.dir, "published-1.db")
			damage(t, path, h)
			for _, n := range []string{"published-0.db", "published-2.db", "published-2.db-journal", "published-x.db", "my-published-2.db", "published-2.db.bak", "other"} {
				os.WriteFile(filepath.Join(h.dir, n), []byte("x"), 0o600)
			}
			stays, want := 0, "[my-published-2.db other published-1.db published-2.db.bak published-x.db]"
			if name == "gone" { // and one can't be deleted
				os.MkdirAll(filepath.Join(h.dir, "published-9.db", "x"), 0o700)
				stays, want = 1, "[my-published-2.db other published-1.db published-2.db.bak published-9.db published-x.db]"
			}
			var left []error
			v, err := serve(t.Context(), h.dir, h.Image.Path, 1, func(err error) { left = append(left, err) })
			if err != nil {
				t.Fatal(err)
			}
			defer v.Discard()
			b, _, err := v.Record(t.Context(), tid("prj", 1))
			if err = errors.Join(err, checked(path)); err != nil || bytes.Count(b, []byte(long)) != 1000 || v.Sequence() != 1 || len(left) != stays {
				t.Error(err, len(b), v.Sequence(), left)
			}
			files, _ := filepath.Glob(filepath.Join(h.dir, "*"))
			for i := range files {
				files[i] = filepath.Base(files[i])
			}
			files = slices.DeleteFunc(files, func(n string) bool { return n != "other" && !strings.Contains(n, "published-") })
			if fmt.Sprint(files) != want {
				t.Error(files)
			}
			if _, err := serve(t.Context(), h.dir, h.Image.Path, 2, func(error) {}); err == nil {
				t.Error("an image of another position is served")
			}
		})
	}
}
