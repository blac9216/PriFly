package publication

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
)

// waiting has one group published, and the next one copied but not proved, because its file was refused.
func waiting(t *testing.T, status int) (*proving, *copier, Group) {
	t.Helper()
	p, c := copied(t)
	if _, _, err := p.group(t, 1); err != nil {
		t.Fatal(err)
	}
	p.s3.Answer = func(*http.Request) int { return status }
	g, _, err := p.group(t, 2)
	if err == nil || errors.Is(err, replica.ErrDoubt) || len(c.seeds) != 0 || p.Image.At != 2 {
		t.Fatal("a refused read is no doubt:", err, c.seeds)
	}
	p.s3.Answer = nil
	return p, c, g
}

// V03e (D4): the storage is sound, and what is here is not.
func TestADoubtSeedsTheImageAnew(t *testing.T) {
	for what, damage := range map[string]func(p *proving){
		"another byte": func(p *proving) {
			b, _ := os.ReadFile(p.Image.Path)
			b[len(b)-1]++
			os.WriteFile(p.Image.Path, b, 0o600)
		},
		"no file":    func(p *proving) { os.Remove(p.Image.Path) },
		"cut short":  func(p *proving) { os.Truncate(p.Image.Path, 4096) },
		"a restart":  func(p *proving) { p.Image = &replica.Image{Path: p.Image.Path} },
		"a discard":  func(p *proving) { p.Discard() },
		"left aside": func(p *proving) { p.Discard(); os.WriteFile(p.Image.Path+".new", []byte("half"), 0o600) },
	} {
		t.Run(what, func(t *testing.T) {
			p, c, g := waiting(t, 403)
			damage(p)
			p.s3.Answer = func(*http.Request) int { return 403 }
			if _, err := p.round(t, g); !errors.Is(err, storage.ErrFinal) || errors.Is(err, ErrDamaged) {
				t.Fatal("a refused read is no damage:", err)
			}
			var read []string
			p.s3.Answer = func(r *http.Request) int { read = append(read, r.URL.Path); return 0 }
			r, err := p.round(t, g)
			for _, r := range read {
				if strings.Contains(r, replicatest.Name(1)) || strings.Contains(r, replicatest.Name(2)) {
					t.Error("read again after the seed:", r)
				}
			}
			if err != nil || r.Kind != "INCREMENTAL" || r.Image != digest(string(c.pages)) || !slices.Equal(c.seeds, []uint64{2}) {
				t.Fatalf("%+v, %v, seeds %v", r, err, c.seeds)
			}
			if files, _ := filepath.Glob(p.Image.Path + "*"); len(files) != 1 {
				t.Error(files)
			}
		})
	}
}

// The position of the last sync may itself be the reason for the doubt, so a new image comes with a new sync.
func TestADoubtAsksForANewSync(t *testing.T) {
	for what, says := range map[string]uint64{"before the image's": 1, "without the last command": 4} {
		for _, restart := range []bool{false, true} {
			p, c := copied(t)
			_, _, first := p.group(t, 1)
			_, _, second := p.group(t, 1)
			if at, err := c.Sync(t.Context()); errors.Join(first, second, err) != nil || at != 4 { // with nothing new in it
				t.Fatal(first, second, err, at)
			}
			if restart {
				p.Discard()
			}
			before := c.syncs
			c.says = says
			g, r, err := p.group(t, 1)
			if restart { // the first image of the round was already a new one
				if !errors.Is(err, ErrDamaged) {
					t.Fatal(what, err)
				}
				r, err = p.round(t, g)
			}
			if err != nil || r.Last != 3 || r.Image != digest(string(c.pages)) || c.syncs != before+2 {
				t.Errorf("%s, restart %t: %+v, %v after %d syncs", what, restart, r, err, c.syncs-before)
			}
		}
	}
}

// V03c and V03g after a reseed: a new file is damaged, so nothing accepts the group until it is sound.
func TestDamagedFilesStayUnresolved(t *testing.T) {
	key := "db/1/" + replicatest.Name(3)
	for what, damage := range map[string]func(o map[string][]byte){
		"missing":      func(o map[string][]byte) { delete(o, key) },
		"truncated":    func(o map[string][]byte) { o[key] = o[key][:len(o[key])/2] },
		"another byte": func(o map[string][]byte) { o[key] = bytes.Clone(o[key]); o[key][len(o[key])-1]++ },
		"swapped":      func(o map[string][]byte) { o[key] = o["db/1/"+replicatest.Name(2)] },
	} {
		t.Run(what, func(t *testing.T) {
			p, c, g := waiting(t, 403)
			sound := p.s3.Objects[key]
			damage(p.s3.Objects)
			for n := 1; n <= 2; n++ {
				if r, err := p.round(t, g); r != nil || !errors.Is(err, ErrDamaged) || !errors.Is(err, replica.ErrDoubt) || !strings.Contains(err.Error(), "explicit recovery") || len(c.seeds) != n {
					t.Fatalf("%+v, %v, seeds %v", r, err, c.seeds)
				}
			}
			p.s3.Objects[key] = sound
			if r, err := p.round(t, g); err != nil || r.Image != digest(string(c.pages)) || slices.Max(c.seeds) != 2 {
				t.Fatalf("%+v, %v, seeds %v", r, err, c.seeds)
			}
		})
	}
}

func TestOnlyTheRecordedCopyIsASeed(t *testing.T) {
	t.Parallel()
	p, c, g := waiting(t, 503) // a brief error, which is no doubt either
	p.Discard()
	away := errors.New("away")
	c.stock = func([]byte) ([]byte, error) { return nil, away }
	if _, err := p.round(t, g); !errors.Is(err, away) || errors.Is(err, replica.ErrMismatch) || errors.Is(err, ErrDamaged) {
		t.Error("a restore that failed:", err)
	}
	for what, b := range map[string][]byte{"another byte": append(bytes.Clone(c.was[2]), 0), "the unpublished position": c.was[3]} {
		c.stock = func([]byte) ([]byte, error) { return b, nil }
		if r, err := p.round(t, g); r != nil || !errors.Is(err, replica.ErrMismatch) || errors.Is(err, replica.ErrDoubt) || p.Image.At != 0 {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
		if files, _ := filepath.Glob(p.Image.Path + "*"); len(files) != 0 {
			t.Error(what, files)
		}
	}
	c.stock = nil
	left := filepath.Join(p.Image.Path+"-wal", "x") // what can't be removed would belong to the next image
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	if r, err := p.round(t, g); err == nil || errors.Is(err, ErrDamaged) || p.Image.At != 0 {
		t.Errorf("%+v, %v beside what an earlier image left", r, err)
	}
	os.RemoveAll(filepath.Dir(left))
	none, _ := p.grant.Reserve(r2transport.Room{}, 0)
	if _, err := p.Prove(t.Context(), g, none, none); !errors.Is(err, r2transport.ErrNoRoom) {
		t.Error("the restore isn't the round's:", err)
	}
	if err := p.restore(p.grant)(t.Context(), 1, filepath.Join(p.dir, "x")); err != nil {
		t.Error(err)
	}
	if err := c.Restore(t.Context(), SeedClient, 1, filepath.Join(p.dir, "x")); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Error("a restore outside a round:", err)
	}
}

// D4 amendment 1: a restore is tried again only while the ticket has room for a whole one.
func TestTheReseedRoom(t *testing.T) {
	p, c, g := waiting(t, 503)
	p.Discard()
	away := errors.New("away")
	c.stock = func([]byte) ([]byte, error) { return nil, away }
	p.Whole = func() r2transport.Room { return r2transport.Room{Requests: 2} }
	restores, err := p.grant.Reserve(r2transport.Room{Requests: 3}, 0) // each here takes one request
	if err != nil {
		t.Fatal(err)
	}
	told := 0 // an auditor learns of a restore that failed, and nothing from one that didn't begin
	p.Restored = func(_ uint64, _ string, err error) {
		if told++; !errors.Is(err, away) || errors.Is(err, ErrNoRestore) {
			t.Error("told:", err)
		}
	}
	for i, want := range [][2]bool{{true, false}, {true, true}, {false, true}} {
		if _, err := p.Prove(t.Context(), g, p.grant, restores); errors.Is(err, away) != want[0] || errors.Is(err, ErrNoRestore) != want[1] || len(c.seeds) != min(i+1, 2) || told != len(c.seeds) {
			t.Errorf("try %d: %v, %d restores", i, err, len(c.seeds))
		}
	}
}

// begins is a database with three commands and no lineage yet, and a source copy that nobody else opens.
func begins(t *testing.T) (p *proving, c *copier, writer, source string) {
	t.Helper()
	c = &copier{was: map[uint64][]byte{}}
	p = prove(t, func(p *proving) Replica { c.proving = p; return c })
	writer, source = filepath.Join(p.dir, "factory.db"), filepath.Join(p.dir, "source.db")
	var err error
	if c.db, err = sql.Open("sqlite", writer); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.db.Close() })
	for range 3 {
		p.next(t)
	}
	_, err = c.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	b, e := os.ReadFile(writer)
	if err := errors.Join(err, e, os.WriteFile(source, b, 0o600)); err != nil {
		t.Fatal(err)
	}
	return p, c, writer, source
}

func TestALineageStarts(t *testing.T) {
	p, c, writer, source := begins(t)
	p.synced, p.at = 5, 9 // of an earlier lineage
	r, err := p.Start(t.Context(), p.grant, writer, source)
	if err != nil {
		t.Fatal(err)
	}
	if p.at != 0 {
		t.Error("the new lineage goes on with position", p.at)
	}
	if r.Kind != "FULL" || r.First != 3 || r.Last != 3 || len(r.Members) != 0 || r.TXID != "0000000000000001" || r.Image != digest(string(c.pages)) || p.Image.At != 1 {
		t.Errorf("%+v", r)
	}
	if _, err := p.Reader.Send(t.Context(), storage.Request{Key: "db/1/0000/x"}); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Error("the reader after the start:", err)
	}
	on := p.coordinates
	first := begun()
	first.Factory, first.Sequence, first.Lineage, first.TXID, first.Receipt = p.Factory, 3, "db/1/", r.TXID, r
	open := func(put int) error { // the answers to the write that creates the record
		p.s3.Answer = func(r *http.Request) int {
			answer := 0
			if r.Method == "PUT" {
				answer, put = put, 0
			}
			return answer
		}
		defer func() { p.s3.Answer = nil }()
		if err := Begin(t.Context(), on(p.grant), "coordination.json", first); err != nil {
			return err
		}
		f, err := OpenFrontier(t.Context(), "coordination.json", 7, p.Prover, on, p.grant)
		if err == nil {
			p.Published = f.Proven
		}
		return err
	}
	if err := open(403); err == nil || p.s3.Objects["coordination.json"] != nil {
		t.Fatal("the lineage opened without its record")
	}
	if err := open(1503); err != nil {
		t.Fatal(err)
	}
	if want, _ := first.encode(); !bytes.Equal(p.s3.Objects["coordination.json"], want) {
		t.Error("another record")
	}
	p.from = 3
	p.Discard()
	if _, r, err := p.group(t, 2); err != nil || r.First != 4 || !slices.Equal(c.seeds, []uint64{1, 1}) {
		t.Fatalf("%+v, %v, seeds %v", r, err, c.seeds)
	}
}

// V10e (D4): both rebuilds agree on what the writer's own file holds, so only the source copy shows that it is wrong.
func TestAWrongLineageDoesNotStart(t *testing.T) {
	for what, damage := range map[string]func(t *testing.T, p *proving, c *copier, writer string, source *string){
		"rotted": func(t *testing.T, _ *proving, c *copier, _ string, _ *string) {
			res, err := c.db.Exec("UPDATE ledger_event SET event_type_version = 2 WHERE application_sequence = 2")
			if err != nil {
				t.Fatal(err)
			} else if n, _ := res.RowsAffected(); n != 1 {
				t.Fatal(n)
			}
		},
		"one command more":      func(t *testing.T, p *proving, _ *copier, _ string, _ *string) { p.next(t) },
		"the writer's own file": func(_ *testing.T, _ *proving, _ *copier, writer string, source *string) { *source = writer },
		"a link to it": func(t *testing.T, p *proving, _ *copier, writer string, source *string) {
			if *source = filepath.Join(p.dir, "link.db"); os.Link(writer, *source) != nil {
				t.Fatal("no link")
			}
		},
		"another Factory": func(_ *testing.T, p *proving, _ *copier, _ string, _ *string) { p.Factory = tid("fac", 2) },
		"another restore": func(_ *testing.T, _ *proving, c *copier, _ string, _ *string) {
			c.stock = func(b []byte) ([]byte, error) { return append(b, 0), nil }
		},
		"a restore that stops": func(_ *testing.T, p *proving, c *copier, _ string, _ *string) {
			c.stock = func(b []byte) ([]byte, error) {
				return b, errors.Join(errors.New("away"), os.WriteFile(p.Image.Path+".new.tmp", b, 0o600))
			}
		},
		"a missing file": func(_ *testing.T, p *proving, c *copier, _ string, _ *string) {
			c.stock = func(b []byte) ([]byte, error) { clear(p.s3.Objects); return b, nil }
		},
	} {
		t.Run(what, func(t *testing.T) {
			p, c, writer, source := begins(t)
			damage(t, p, c, writer, &source)
			r, err := p.Start(t.Context(), p.grant, writer, source)
			if err == nil || r != nil || p.Image.At != 0 {
				t.Fatalf("%+v, %v", r, err)
			}
			if files, _ := filepath.Glob(p.Image.Path + "*"); len(files) != 0 {
				t.Error(files)
			}
			t.Log(err)
		})
	}
}

// The same with the program itself: a lineage begins, a restart seeds the image, and a rotted database begins none.
func TestALineageWithLitestream(t *testing.T) {
	for _, rotted := range []bool{false, true} {
		b, _, writer, source := begins(t)
		if rotted {
			db, _ := sql.Open("sqlite", writer)
			if _, err := db.Exec("UPDATE ledger_event SET event_type_version = 2 WHERE application_sequence = 2"); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
		l := litestream(t, b, "")
		b.Replica = l
		r, err := b.Start(t.Context(), b.grant, writer, source)
		if rotted {
			if err == nil || !strings.Contains(err.Error(), "ledger_event") {
				t.Fatalf("%+v, %v", r, err)
			}
			return
		} else if err != nil {
			t.Fatal(err)
		}
		b.from, b.pubAt, b.image = 3, b.Image.At, r.Image
		for range 4 {
			b.Discard()
			if _, _, err := b.group(t, 2); err != nil {
				t.Fatal(err)
			}
		}
		b.Discard()
		b.image = r.Image
		if _, _, err := b.group(t, 1); !errors.Is(err, replica.ErrMismatch) {
			t.Fatal(err)
		}
	}
}

// After an update that was not simply answered, the next proof begins with what the storage holds.
func TestAnUnclearUpdateDiscardsTheImage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			do       []string
			rounds   int
			discards int
		}{{nil, 1, 0}, {strings.Fields("ok 503 503 503 503"), 2, 1}, {strings.Fields("ok untagged"), 2, 1}, {strings.Fields("ok lost"), 1, 0}} {
			o := &one{}
			f := frontier(t, o)
			o.do = c.do
			err := error(nil)
			for range c.rounds {
				err = f.Publish(t.Context(), members(5, 5), o.t)
			}
			if err != nil || o.discards != c.discards {
				t.Errorf("%v: %v, discarded %d times", c.do, err, o.discards)
			}
			if at, image, err := f.Proven(); err != nil || at != 105 || image != o.record(t).Receipt.Image {
				t.Errorf("position %d, %s, %v", at, image, err)
			}
			if err := f.Publish(t.Context(), members(6, 6), o.t); err != nil || o.discards != c.discards {
				t.Errorf("the next group: %v, discarded %d times", err, o.discards)
			}
			// an earlier process of this generation published it
			o.discards = 0
			g := frontier(t, o)
			if err := g.Publish(t.Context(), members(6, 6), o.t); err != nil || o.discards != 1 {
				t.Errorf("after a restart: %v, discarded %d times", err, o.discards)
			}
		}
		none := &Frontier{now: &Coordination{TXID: "01"}}
		if _, _, err := none.Proven(); err == nil {
			t.Error("a lineage without a receipt has a proven position")
		}
	})
}
