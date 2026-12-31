package recovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/superfly/ltx"
)

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// factory is a database, and the storage that its files are copied to as Litestream does.
type factory struct {
	db    *store.DB
	path  string
	s3    *replicatest.S3
	tr    *r2transport.Transport
	meter *r2transport.Meter
	grant *r2transport.Account
	at    uint64
	n     int
	was   map[uint64][]byte // the database at each position
	good  map[string]string // the digest of each file as it was stored
	snaps []uint64          // the positions with a snapshot
	lies  bool              // a stock restore gives another state, and no error
	fails bool              // a stock restore fails, whatever is stored
	plan  error             // and so does its plan
}

func begin(t *testing.T) *factory {
	f := &factory{path: filepath.Join(t.TempDir(), "factory.db"), s3: &replicatest.S3{Objects: map[string][]byte{}, Page: 1000}, meter: &r2transport.Meter{}, was: map[uint64][]byte{0: nil}, good: map[string]string{}}
	must(t, store.Create(t.Context(), f.path, tid("fac", 1), "v-test", time.Now))
	var err error
	f.db, err = store.Open(t.Context(), f.path)
	must(t, err)
	t.Cleanup(func() { f.db.Close() })
	back := httptest.NewServer(f.s3)
	t.Cleanup(back.Close)
	at, _ := url.Parse(back.URL)
	secret := r2transport.Hide("door")
	f.tr = r2transport.New(r2transport.Transport{Storage: at, Bucket: "b", Region: "auto", Clients: map[string]r2transport.Client{"writer": {Secret: secret, Prefix: "db/1/"}, "recovery": {Secret: secret, Prefix: "db/1/"}, publication.CoordinationClient: {Secret: secret, Prefix: "coordination.json"}, "roots": {Prefix: RootsPrefix}},
		Charge: func(c string, q r2transport.Request) (func(r2transport.Record), error) { return f.meter.Charge(c, q) }, Done: func(r2transport.Record) {}}, &http.Transport{})
	f.open(t, r2transport.Room{Bytes: 768 << 20, Writes: 3072, Requests: 24576}, "db/1/", RootsPrefix)
	return f
}

// open charges everything to a new grant.
func (f *factory) open(t *testing.T, room r2transport.Room, folders ...string) {
	t.Helper()
	var err error
	f.grant, err = (&r2transport.Adapter{Name: "x", Generation: 1}).Open(r2transport.Grant{ID: "g", Generation: 1, Adapter: "x", Class: r2transport.Control, Prefixes: folders, Room: room, Until: time.Now().Add(9 * time.Minute)})
	must(t, err)
	for _, c := range []string{"writer", "recovery", "roots", publication.CoordinationClient} {
		f.meter.Use(c, f.grant)
	}
}

// commit saves a change of one project, with what w adds.
func (f *factory) commit(t *testing.T, w store.Write) {
	t.Helper()
	f.n++
	w.Command = store.Command{ID: tid("cmd", f.n), Type: "project.change", TypeVersion: 1, Actor: tid("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}
	w.Records = append(w.Records, map[string]any{"kind": "project", "schema_version": 1, "id": tid("prj", 1), "revision": int64(f.n), "name": "p", "system_boundary": "b",
		"owner": map[string]any{"kind": "actor", "id": tid("act", 1)}, "baseline_policy": map[string]any{"kind": "policy", "id": tid("pol", 1), "revision": 1},
		"allowed_routes": []any{}, "documentation_locations": []any{}, "validation_environments": []any{}, "standards_profiles": []any{}})
	w.Events = append(w.Events, store.Event{ID: tid("evt", f.n), Type: "project.changed", TypeVersion: 1, Subject: store.Ref{Kind: "project", ID: tid("prj", 1), Revision: int64(f.n)}})
	if f.n == 1 {
		w.Records = append(w.Records, map[string]any{"kind": "policy", "schema_version": 1, "id": tid("pol", 1), "revision": 1, "project": map[string]any{"kind": "project", "id": tid("prj", 1)}, "statement": "s"})
	}
	_, err := f.db.Write(t.Context(), w)
	must(t, err)
}

// copy stores one more position. whole is what Litestream does after a restart.
func (f *factory) copy(t *testing.T, whole bool) {
	t.Helper()
	db, err := sql.Open("sqlite", f.path)
	must(t, err)
	_, err = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	must(t, errors.Join(err, db.Close()))
	next, err := os.ReadFile(f.path)
	must(t, err)
	prev := f.was[f.at]
	if whole {
		prev = nil
	}
	f.at++
	f.put(replicatest.Name(f.at), replicatest.File(f.at, prev, next))
	f.was[f.at] = next
}

func (f *factory) put(name string, b []byte) {
	f.s3.Objects["db/1/"+name], f.good["db/1/"+name] = b, digest(b)
}

func snap(at uint64) string { return fmt.Sprintf("0009/%016x-%016x.ltx", 1, at) }

// snapshot stores one file with the whole database at the last position.
func (f *factory) snapshot() {
	f.put(snap(f.at), replicatest.Encode(ltx.Header{PageSize: 4096, MinTXID: 1, MaxTXID: ltx.TXID(f.at)}, nil, f.was[f.at]))
	f.snaps = append(f.snaps, f.at)
}

// Files is the stock tool's plan: the last snapshot, and every file after it.
func (f *factory) Files(_ context.Context, _ string, at uint64) (out []replica.Part, err error) {
	from := uint64(0)
	for _, s := range f.snaps {
		if s <= at {
			from = s
		}
	}
	if from > 0 {
		out = append(out, replica.Part{Level: 9, Name: filepath.Base(snap(from))})
	}
	for n := from + 1; n <= at; n++ {
		out = append(out, replica.Part{Level: 0, Name: filepath.Base(replicatest.Name(n))})
	}
	return out, f.plan
}

// Restore is a stock restore. It fails without a reason if a file is not what was stored.
func (f *factory) Restore(ctx context.Context, client string, at uint64, path string) error {
	files, _ := f.Files(ctx, client, at)
	for _, p := range files {
		key := fmt.Sprintf("db/1/%04x/%s", p.Level, p.Name)
		if b, err := storage.Read(ctx, f.tr.For(client), key, 1<<30); err != nil || digest(b) != f.good[key] {
			return errors.New("exit status 1")
		}
	}
	if f.fails {
		return errors.New("exit status 2")
	}
	b := bytes.Clone(f.was[at])
	if f.lies {
		b[len(b)-1]++
	}
	return os.WriteFile(path, b, 0o600)
}

func (f *factory) rebuild() *Rebuild {
	return &Rebuild{Stock: f, Client: "recovery", Files: f.tr.For("recovery"), Lineage: "db/1/", Manifests: f.tr.For("roots"), List: f.list}
}

// root stores a manifest, as Roots does.
func (f *factory) root(lineage string, at uint64, image []byte) (key string) {
	b, _ := json.Marshal(Manifest{Version: 1, Lineage: lineage, Position: at, Image: digest(image)})
	f.s3.Lock() // a real program may be asking
	defer f.s3.Unlock()
	f.s3.Objects[RootsPrefix+digest(b)] = b
	return RootsPrefix + digest(b)
}
