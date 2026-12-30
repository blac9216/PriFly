package publication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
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
}

func prove(t *testing.T, copier func(p *proving) Replica) *proving {
	p := &proving{rig: start(t), s3: &replicatest.S3{Objects: map[string][]byte{}, Page: 3}}
	back := httptest.NewServer(p.s3)
	t.Cleanup(back.Close)
	at, _ := url.Parse(back.URL)
	clients := map[string]r2transport.Client{ReaderClient: {Prefix: "db/1/"}, LitestreamClient: {Secret: r2transport.Hide("door"), Prefix: "db/1/"}}
	p.via = r2transport.New(r2transport.Transport{Storage: at, Bucket: "b", Region: "auto", Clients: clients, Charge: func(c string, r r2transport.Request) (func(r2transport.Record), error) { return p.Meter.Charge(c, r) }, Done: func(r2transport.Record) {}}, &http.Transport{})
	p.Prover = &Prover{Local: p.db, Factory: p.db.Factory(), Reader: p.via.For(ReaderClient), Meter: &r2transport.Meter{}, Image: &replica.Image{Path: filepath.Join(p.dir, "image.db")}, Lineage: "db/1/"}
	p.grant = granted(t, r2transport.Room{Bytes: 1 << 30, Writes: 4096, Requests: 10_000})
	p.Replica = copier(p)
	return p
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
		p.from = g.Last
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
	return p.Prove(t.Context(), g, part)
}

// copier copies the database's file as Litestream does: one file for each position, with the pages that changed.
type copier struct {
	*proving
	db    *sql.DB
	pages []byte
	at    uint64
	extra bool // it stores one more position, with nothing in it
}

func (c *copier) Sync(context.Context) (uint64, error) {
	if _, err := c.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return 0, err
	}
	next, err := os.ReadFile(filepath.Join(c.dir, "factory.db"))
	for more := true; more && err == nil; more, c.extra = c.extra, false {
		c.at++
		b, key := replicatest.File(c.at, c.pages, next), "db/1/"+replicatest.Name(c.at)
		var ended func(r2transport.Record)
		if ended, err = c.Meter.Charge(LitestreamClient, r2transport.Request{Method: "PUT", Key: key, Body: b}); err == nil {
			ended(r2transport.Record{Status: 200})
			c.s3.Objects[key], c.pages = b, next
		}
	}
	return c.at, err
}

func (c *copier) Digests() (string, string) { return replica.Pinned, digest("its settings") }

// copied is a proving over a copier, with the image at the first position.
func copied(t *testing.T) (*proving, *copier) {
	c := &copier{}
	p := prove(t, func(p *proving) Replica { c.proving = p; return c })
	var err error
	if c.db, err = sql.Open("sqlite", filepath.Join(p.dir, "factory.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.db.Close() })
	p.Meter.Use(LitestreamClient, p.grant)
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
		if read := len(p.s3.Seen) - before; read != 1 && !(n == 3 && read == 2) && n > 0 {
			t.Errorf("%d files were read", read)
		}
	}
	for _, c := range []string{LitestreamClient, ReaderClient} { // no round runs
		if _, err := p.Meter.Charge(c, r2transport.Request{Method: "GET", Key: "db/1/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
			t.Errorf("%s: %v", c, err)
		}
	}
}

func TestAnotherDatabaseProvesNothing(t *testing.T) {
	for what, damage := range map[string]func(p *proving, c *copier, g Group){
		"missing":             func(p *proving, c *copier, _ Group) { delete(p.s3.Objects, "db/1/"+replicatest.Name(c.at)) },
		"an earlier position": func(p *proving, c *copier, _ Group) { c.at = 0 },
		"a later command":     func(p *proving, c *copier, _ Group) { p.next(t) },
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
			for _, wrong := range []Group{{g.First - 1, g.Last - 1, g.Commands}, {g.First, g.Last, []string{g.Commands[0], tid("cmd", 99)}}} {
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
	if r, err := p.Prove(ctx, Group{1, 1, []string{tid("cmd", 1)}}, p.grant); ctx.Err() == nil || err != nil || r.Last != 1 || p.Image.At != c.at {
		t.Errorf("%+v, %v; the image is at %d", r, err, p.Image.At)
	}
}
