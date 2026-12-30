package publication

import (
	"bytes"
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
			if _, err := p.round(t, g); err == nil || errors.Is(err, ErrDamaged) {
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
		"another byte": func(o map[string][]byte) { o[key] = bytes.Clone(o[key]); o[key][len(o[key])/2]++ },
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
	if _, err := p.Prove(t.Context(), g, none); !errors.Is(err, r2transport.ErrNoRoom) {
		t.Error("the restore isn't the round's:", err)
	}
	if err := p.restore(p.grant)(t.Context(), 1, filepath.Join(p.dir, "x")); err != nil {
		t.Error(err)
	}
	if err := c.Restore(t.Context(), SeedClient, 1, filepath.Join(p.dir, "x")); !errors.Is(err, r2transport.ErrNoGrant) {
		t.Error("a restore outside a round:", err)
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
