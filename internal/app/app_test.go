//go:build linux

package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/api"
	"github.com/blac9216/PriFly/internal/bundle/bundletest"
	"github.com/blac9216/PriFly/internal/controller"
	"github.com/blac9216/PriFly/internal/launcher"
	"github.com/blac9216/PriFly/internal/owner"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/recovery"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/store"
)

var id = bundletest.ID

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// machine is one on which a Program can run.
type machine struct {
	*testing.T
	Settings
	every time.Duration
	s3    *replicatest.S3
	cut   atomic.Pointer[http.HandlerFunc] // answers in place of the storage

	mu  sync.Mutex
	log []string
}

func on(t *testing.T) *machine {
	short, err := os.MkdirTemp("", "app") // a socket's path has a limit
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(short) })
	m := &machine{T: t, every: 2 * time.Second, s3: &replicatest.S3{Objects: map[string][]byte{}, Page: 1000}}
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut := m.cut.Load(); cut != nil {
			cut.ServeHTTP(w, r)
		} else if r.Header.Get("X-Amz-Security-Token") == "t" { // the key's. Without it the answer is empty
			m.s3.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(storage.Close)
	key := filepath.Join(short, "key.json")
	must(t, os.WriteFile(key, []byte(`{"id": "i", "secret": "s", "token": "t"}`), 0o600))
	me := uint32(os.Getuid())
	m.Settings = Settings{Dir: filepath.Join(short, "d"), Short: short, Owner: filepath.Join(short, "o"), Work: filepath.Join(short, "w"), User: me, OwnerActor: id("act", 1), Actor: id("act", 2), Actors: map[uint32]string{me: id("act", 3)},
		Storage: storage.URL, Bucket: "b", Region: "auto", Key: key, Litestream: os.Getenv("PRIFLY_LITESTREAM")}
	return m
}

func (m *machine) program() *Program {
	return &Program{Settings: m.Settings, Every: m.every, Log: func(s string) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.log = append(m.log, s)
	}}
}

// start runs a new process.
func (m *machine) start() *Program {
	m.Helper()
	p := m.program()
	must(m.T, p.Start())
	m.Cleanup(func() { p.Stop(context.Background()) })
	return p
}

// exchange is what cmd/prifly sends and gets.
func exchange(socket string, request, reply any) error {
	c, err := net.Dial("unix", socket)
	if err != nil {
		return err
	}
	defer c.Close()
	_ = launcher.Send(c, wait, request) // a user who may ask nothing is answered before this is read
	_, err = launcher.ReceiveUpTo(1<<24, c, wait, reply, uint32(os.Getuid()))
	return err
}

func ask[T any](t *testing.T, socket string, request any) (out T) {
	t.Helper()
	must(t, exchange(socket, request, &out))
	return out
}

// becomes waits until the owner sees this state, with all parts, and returns all of what they see.
func (m *machine) becomes(state string, parts ...string) (text string) {
	m.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r := ask[owner.Reply](m.T, m.Owner, owner.Request{Operation: "status"})
		if text = r.Text; strings.HasPrefix(text, "state: "+state+"\n") && !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(text, part) }) {
			if state != owner.Active && (!strings.Contains(text, "\nwhy: ") || !strings.Contains(text, "\nwhat helps: ")) {
				m.Error(text)
			}
			return text
		}
	}
	m.Fatalf("it doesn't become %s %q, but is %s", state, parts, text)
	return ""
}

// goesOn waits until the program by itself begins to take up what written made, for which there is no Litestream.
func (m *machine) goesOn() {
	m.Helper()
	const on = owner.Broken + ": the local state can't be opened as the published one: the Litestream program"
	last := ""
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !strings.HasPrefix(last, on); time.Sleep(20 * time.Millisecond) {
		m.mu.Lock()
		last = m.log[len(m.log)-1]
		m.mu.Unlock()
	}
	if !strings.HasPrefix(last, on) {
		m.Fatal("it doesn't go on: ", last)
	}
}

// stored does something with the storage, and returns what is stored and what was asked then.
func (m *machine) stored(do func(objects map[string][]byte)) (map[string][]byte, []string) {
	m.s3.Lock()
	defer m.s3.Unlock()
	do(m.s3.Objects)
	return maps.Clone(m.s3.Objects), slices.Clone(m.s3.Seen)
}

func none(map[string][]byte) {}

// local are the files of this machine's own state.
func (m *machine) local() map[string][]byte {
	m.Helper()
	files := map[string][]byte{}
	must(m.T, filepath.WalkDir(m.Dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && d.Name() != "lock" {
			files[path], err = os.ReadFile(path)
		} else if err == nil && d.Name() != "lock" {
			files[path] = nil
		}
		return err
	}))
	return files
}

func change(n int, kind, prefix string) store.Event {
	return store.Event{ID: id("evt", n), Type: "test.changed", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: id(prefix, 1), Revision: 1}}
}

func command(n int, of string) store.Write {
	return store.Write{Command: store.Command{ID: id("cmd", n), Type: of, TypeVersion: 1, Actor: id("act", 1), Correlation: "test", RequestDigest: strings.Repeat("a", 64)}}
}

// factory makes a Factory here, as its first start will: one published command, a standby grant and the record.
func (m *machine) factory() {
	t := m.T
	t.Helper()
	if m.Litestream == "" {
		t.Skip("needs the real Litestream, at PRIFLY_LITESTREAM")
	}
	dir := recovery.Local(m.Dir, 1)
	path, source := m.program().database(1), filepath.Join(t.TempDir(), "source.db")
	must(t, os.MkdirAll(dir, 0o700))
	must(t, store.Create(t.Context(), path, id("fac", 1), "v-test", time.Now))
	db, err := store.Open(t.Context(), path)
	must(t, err)
	prefixes := []string{"db/1/", Record, Artifacts, Manifests}
	first := publication.StandbyGrant(id("stg", 2), 1, prefixes)
	first["class"], first["adapter"], first["bytes"], first["writes"], first["requests"] = string(r2transport.Ordinary), "adp_first", int64(1<<30), int64(4096), int64(10_000)
	none, project := []any{}, map[string]any{"kind": "project", "id": id("prj", 1)}
	_, err = db.Write(t.Context(), store.Write{Command: command(1, "factory.create").Command, Records: []map[string]any{
		{"kind": "project", "schema_version": 1, "id": id("prj", 1), "revision": 1, "name": "p", "system_boundary": "b", "owner": map[string]any{"kind": "actor", "id": id("act", 1)}, "allowed_routes": none,
			"baseline_policy": map[string]any{"kind": "policy", "id": id("pol", 1), "revision": 1}, "documentation_locations": none, "validation_environments": none, "standards_profiles": none},
		{"kind": "policy", "schema_version": 1, "id": id("pol", 1), "revision": 1, "project": project, "statement": "s"},
		{"kind": "repository", "schema_version": 1, "id": id("repo", 1), "revision": 1, "project": project, "provider": "github", "owner_name": "owner", "repository_name": "name",
			"observed_provider_id": 1, "default_target_branch": "main", "capabilities": none},
		first, publication.StandbyGrant(id("stg", 1), 1, prefixes)},
		Events: []store.Event{change(1, "project", "prj"), change(2, "policy", "pol"), change(3, "repository", "repo"), change(4, "storage_grant", "stg"), {ID: id("evt", 5), Type: "test.changed", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: id("stg", 2), Revision: 1}}}})
	must(t, errors.Join(err, db.Close())) // now nothing is beside it
	b, err := os.ReadFile(path)
	must(t, errors.Join(err, os.WriteFile(source, b, 0o600)))
	db, err = store.Open(t.Context(), path)
	must(t, err)
	defer db.Close()

	meter, clients := &r2transport.Meter{}, map[string]r2transport.Client{publication.CoordinationClient: {Prefix: Record}}
	for _, c := range []string{publication.LitestreamClient, publication.SeedClient, publication.ReaderClient, publication.PlanClient} {
		clients[c] = r2transport.Client{Secret: r2transport.Hide("door"), Prefix: "db/1/"}
	}
	grant, err := (&r2transport.Adapter{Name: "x", Generation: 1}).Open(r2transport.Grant{ID: "g", Generation: 1, Adapter: "x", Class: r2transport.Control, Prefixes: []string{"db/1/", Record}, Room: r2transport.Room{Bytes: 768 << 20, Writes: 3072, Requests: 24576}, Until: time.Now().Add(9 * time.Minute)})
	must(t, err)
	for c := range clients {
		meter.Use(c, grant)
	}
	prover := &publication.Prover{Local: db, Factory: id("fac", 1), Meter: meter, Lineage: "db/1/", Image: &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}}
	at, _ := url.Parse(m.Storage)
	tr := r2transport.New(r2transport.Transport{Storage: at, Bucket: "b", Region: "auto", Key: r2transport.Key{ID: r2transport.Hide("i"), Secret: r2transport.Hide("s"), Token: r2transport.Hide("t")}, Clients: clients, Charge: prover.Charge, Done: func(r2transport.Record) {}}, &http.Transport{})
	short, err := os.MkdirTemp(m.Short, "ls")
	must(t, err)
	l, err := replica.Start(t.Context(), replica.Setup{Program: m.Litestream, SHA256: replica.Pinned, Dir: short, Database: path, Bucket: "b", Prefix: "db/1/", Door: tr, Client: publication.LitestreamClient, Secret: "door", Log: io.Discard})
	must(t, err)
	defer func() { must(t, errors.Join(l.Stop(), os.RemoveAll(short))) }()
	prover.Replica, prover.Reader = l, tr.For(publication.ReaderClient)
	r, err := prover.Start(t.Context(), grant, path, source)
	must(t, err)
	must(t, publication.Begin(t.Context(), tr.For(publication.CoordinationClient), Record, &publication.Coordination{Kind: "coordination_record", Version: 2, Factory: id("fac", 1), Generation: 1, Lifecycle: "ACTIVE", Sequence: 1,
		TXID: r.TXID, Lineage: "db/1/", Prefix: "db/1/", Update: id("upd", 1), Receipt: r}))
	for c := range clients {
		meter.Use(c, nil)
	}
}

// written makes a Factory's record and its local state here, with nothing of it in the storage.
func (m *machine) written() {
	m.Helper()
	m.Litestream = ""
	path := m.program().database(1)
	must(m.T, errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), store.Create(m.Context(), path, id("fac", 1), "v-test", time.Now)))
	sum, tx := strings.Repeat("a", 64), fmt.Sprintf("%016x", 1)
	b, err := json.Marshal(publication.Coordination{Kind: "coordination_record", Version: 2, Factory: id("fac", 1), Generation: 1, Lifecycle: "ACTIVE", Sequence: 1, TXID: tx, Lineage: "db/1/", Prefix: "db/1/", Update: id("upd", 1),
		Receipt: &publication.Receipt{Kind: "FULL", Lineage: "db/1/", TXID: tx, First: 1, Last: 1, Members: []publication.Member{}, Image: sum, Tools: publication.Tools{Litestream: sum, Config: sum, Reader: "v"}}})
	var record any
	must(m.T, errors.Join(err, json.Unmarshal(b, &record))) // its names in order, as it is stored
	b, err = json.Marshal(record)
	must(m.T, err)
	m.stored(func(o map[string][]byte) { o[Record] = b })
}

// refuses fails unless both sockets refuse everything else, with the reason.
func (m *machine) refuses(state string) {
	m.Helper()
	const why, never = "isn't active", "can't do that yet"
	for operation, want := range map[string]string{"release.ask": why, "release.show": why, "release.list": why, "pilot": why, "x": why, "factory.create": never, "takeover.begin": never} {
		if got := ask[owner.Reply](m.T, m.Owner, owner.Request{Operation: operation, Action: id("oac", 1)}); !strings.Contains(got.Refused, want) || got.Text != "" {
			m.Errorf("%s while %s: %+v", operation, state, got)
		}
	}
	for _, r := range []api.Request{{Operation: "bundle.import", Command: id("cmd", 10), Files: map[string][]byte{"a": nil}}, {Operation: "query"}} {
		if got := ask[api.Reply](m.T, m.Work, r); !strings.Contains(fmt.Sprintf("%+v", got), "isn't active") {
			m.Errorf("%s while %s: %+v", r.Operation, state, got)
		}
	}
}

// Every reason why it isn't active is told as what it is. While there is one, it changes nothing and refuses everything but the question
// for it. Once it is gone, the program finds that out by itself.
func TestWhyItIsNotActive(t *testing.T) {
	answer := func(status int) func(*machine) func() {
		return func(m *machine) func() {
			m.s3.Answer = func(*http.Request) int { return status }
			return func() { m.stored(func(map[string][]byte) { m.s3.Answer = nil }) }
		}
	}
	record := func(old, new string) func(*machine) func() {
		return func(m *machine) func() {
			change := func(old, new string) {
				m.stored(func(o map[string][]byte) {
					if bytes.Count(o[Record], []byte(old)) != 1 {
						m.Errorf("%q isn't once in %s", old, o[Record])
					}
					o[Record] = bytes.Replace(o[Record], []byte(old), []byte(new), 1)
				})
			}
			change(old, new)
			return func() { change(new, old) }
		}
	}
	away := func(what func(*machine) string, put uint32) func(*machine) func() {
		return func(m *machine) func() {
			path := what(m)
			must(m.T, os.Rename(path, path+"-elsewhere"))
			if put != 0 { // a file of this kind, with nothing in it
				must(m.T, syscall.Mknod(path, put|0o600, 0))
			}
			return func() { os.Remove(path); must(m.T, os.Rename(path+"-elsewhere", path)) }
		}
	}
	instead := func(f http.HandlerFunc) func(*machine) func() {
		return func(m *machine) func() { m.cut.Store(&f); return func() { m.cut.Store(nil) } }
	}
	lists := func(fails func(q url.Values) bool, rest string) func(*machine) func() { // nothing is in them, and there is no record
		return instead(func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); q.Get("list-type") == "" || fails(q) {
				w.WriteHeader(404)
			} else {
				fmt.Fprint(w, "<ListBucketResult><IsTruncated>"+rest+"</ListBucketResult>")
			}
		})
	}
	key := func(m *machine) string { return m.Key }
	database := func(m *machine) string { return m.program().database(1) }
	folder := func(m *machine) string { return recovery.Local(m.Dir, 1) }
	removed := func(left string, local bool) func(*machine) func() {
		return func(m *machine) func() {
			had, _ := m.stored(none)
			m.stored(func(o map[string][]byte) {
				if delete(o, Record); left != "" {
					o[left+"1/x"] = nil
				}
			})
			back := func() {}
			if local {
				must(m.T, os.Rename(folder(m), filepath.Join(m.Dir, "elsewhere")))
				back = func() { must(m.T, os.Rename(filepath.Join(m.Dir, "elsewhere"), folder(m))) }
			}
			return func() { back(); m.stored(func(o map[string][]byte) { maps.Copy(o, had) }) }
		}
	}
	for name, c := range map[string]struct {
		why         func(*machine) func() // and what takes it away
		state, says string
	}{
		"no key":                  {away(key, 0), owner.NoSecrets, "Put the key into"},
		"an empty key":            {away(key, syscall.S_IFREG), owner.NoSecrets, "holds no key"},
		"a pipe":                  {away(key, syscall.S_IFIFO), owner.NoSecrets, "isn't a plain file"},
		"storage away":            {answer(503), owner.Unreachable, "can't be asked"},
		"a refused key":           {answer(403), owner.Unreachable, "can't be asked"},
		"no bucket":               {answer(404), owner.Unreachable, "can't be asked"},
		"a list cut short":        {lists(func(q url.Values) bool { return q.Get("continuation-token") != "" }, "true</IsTruncated><NextContinuationToken>n</NextContinuationToken>"), owner.Unreachable, "can't be asked"},
		"one of the lists fails":  {lists(func(q url.Values) bool { return q.Get("prefix") == Artifacts }, "false</IsTruncated>"), owner.Unreachable, "can't be asked"},
		"no record":               {removed(Lineages, false), owner.Hold, "there are files of one"},
		"an empty storage":        {removed("", false), owner.Hold, "or on this machine"},
		"only a database's files": {removed(Lineages, true), owner.Hold, "Don't make a new Factory"},
		"only artifacts":          {removed(Artifacts, true), owner.Hold, "there are files of one"},
		"only the lists of them":  {removed(Manifests, true), owner.Hold, "there are files of one"},
		"half an answer": {instead(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "9999")
			w.Write([]byte("{"))
		}), owner.Unreachable, "can't be asked"},
		"no answer":         {instead(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }), owner.Unreachable, "deadline exceeded"},
		"after a takeover":  {record(`"generation":1`, `"generation":2`), owner.NotOurs, "generation 2 is active, and it isn't this machine's"},
		"another machine's": {away(folder, 0), owner.NotOurs, "If it should be there, correct the folder in the settings"},
		"no database":       {away(database, 0), owner.Broken, "factory.db: no such file"},
		"a link to nowhere": {func(m *machine) func() {
			back := away(database, 0)(m)
			must(m.T, os.Symlink("/nowhere", database(m)))
			return back
		}, owner.Broken, "factory.db: no such file"},
		"no folder":        {away(folder, syscall.S_IFREG), owner.Broken, "Repair the folder"},
		"a takeover began": {record(`"ACTIVE"`, `"INITIALIZING"`), owner.Initializing, "hasn't ended"},
		"a damaged record": {record(`"claim":null`, `"claim": null`), owner.Hold, "can't be understood"},
		"another Factory":  {record(id("fac", 1), id("fac", 2)), owner.Another, "is set up for " + id("fac", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := on(t)
			m.written()
			m.Factory = id("fac", 1)
			gone := c.why(m)
			stored, _ := m.stored(none)
			local := m.local()
			m.start()
			if text := m.becomes(c.state); !strings.Contains(text, c.says) || strings.Contains(text, "takeover") != (c.state == owner.Initializing || c.state == owner.NotOurs) {
				t.Error(text)
			}
			m.refuses(c.state)
			now, asked := m.stored(none)
			if !maps.EqualFunc(now, stored, bytes.Equal) || !maps.EqualFunc(m.local(), local, bytes.Equal) {
				t.Error("something was changed")
			}
			for _, one := range asked {
				if one != "GET "+Record && one != "GET " { // the record, and the list
					t.Error("sent", one)
				}
			}
			gone()
			m.goesOn()
		})
	}
}

// A machine that isn't told whose it is takes the Factory that the storage has.
func TestNoFactoryInTheSettings(t *testing.T) {
	m := on(t)
	m.written()
	m.start()
	m.goesOn()
}

func TestWithNoFactoryAtAll(t *testing.T) {
	m := on(t)
	m.stored(func(o map[string][]byte) { o["releases/x"], o["founding/x"] = nil, nil }) // no sign of a Factory
	m.start()
	if text := m.becomes(owner.NoFactory); !strings.Contains(text, "Make one") {
		t.Error(text)
	}
	m.refuses(owner.NoFactory)
	if stored, _ := m.stored(none); len(stored) != 2 || len(m.local()) != 1 {
		t.Error("something was made")
	}
	must(t, os.Rename(m.Dir, m.Dir+"-elsewhere")) // now nobody knows if the machine has anything
	defer os.Rename(m.Dir+"-elsewhere", m.Dir)
	m.becomes(owner.Broken)
}

// The local state is taken only if it is the published Factory's, and is tried once. What is wrong with it is told apart from what the owner
// can repair, and stays the reason until the next start, also after another trouble.
func TestTheLocalState(t *testing.T) {
	ledger := func(what string) func(string) error {
		return func(path string) error {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				return err
			}
			_, err = db.Exec(what)
			return errors.Join(err, db.Close())
		}
	}
	file := func(b string) func(string) error {
		return func(path string) error { return os.WriteFile(path, []byte(b), 0o600) }
	}
	beside := func(name string, f func(string) error) func(string) error {
		return func(path string) error { return f(filepath.Join(filepath.Dir(path), name)) }
	}
	folder := func(path string) error { return os.Mkdir(path, 0o700) }
	pipe := func(path string) error { return syscall.Mkfifo(path, 0o600) }
	for name, c := range map[string]struct {
		wrong       func(path string) error
		state, says string
	}{
		"another Factory's": {func(path string) error {
			return errors.Join(os.Remove(path), store.Create(t.Context(), path, id("fac", 2), "v-test", time.Now))
		}, owner.Hold, "it is of the Factory " + id("fac", 2)},
		"damaged": {file(strings.Repeat("x", 1<<13)), owner.Hold, "file is not a database"},
		"cut":     {func(path string) error { return os.Truncate(path, 4096) }, owner.Hold, "malformed"},
		"empty":   {file(""), owner.Hold, "isn't the published one"},
		"no PriFly's": {func(path string) error {
			return errors.Join(os.Remove(path), ledger("PRAGMA journal_mode = WAL; CREATE TABLE x(y)")(path))
		}, owner.Hold, "no migration ledger"},
		"a mismatch": {func(path string) error {
			return errors.Join(beside("audits", folder)(path), beside("audits/mismatch", file("page 7"))(path), file("")(path)) // the mark is looked for first
		}, owner.Hold, "page 7"},
		"an older's": {ledger("DELETE FROM schema_migration WHERE id = (SELECT max(id) FROM schema_migration)"), owner.Broken, "is pending"},
		"a newer's":  {ledger("INSERT INTO schema_migration SELECT '99999999999999999999_later', checksum, applied_at, factory_version, baseline FROM schema_migration LIMIT 1"), owner.Broken, "migrations but the lineage has"},
		"no file":    {func(path string) error { return errors.Join(os.Remove(path), folder(path)) }, owner.Broken, "isn't a plain file"},
		"no log":     {beside("factory.db-wal", folder), owner.Broken, "unable to open"},
		"a pipe":     {func(path string) error { return errors.Join(os.Remove(path), pipe(path)) }, owner.Broken, "isn't a plain file"},
		"a pipe for a mark": {func(path string) error {
			return errors.Join(beside("audits", folder)(path), beside("audits/mismatch", pipe)(path))
		}, owner.Broken, "isn't a plain file"},
		"only to be read":   {func(path string) error { return os.Chmod(path, 0o400) }, owner.Broken, "permission denied"},
		"no audits' folder": {beside("audits", file("")), owner.Broken, "not a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			if t.Parallel(); name == "only to be read" && os.Getuid() == 0 {
				t.Skip("root may write it")
			}
			m := on(t)
			m.written()
			dir := recovery.Local(m.Dir, 1)
			must(t, errors.Join(os.CopyFS(dir+"-right", os.DirFS(dir)), c.wrong(m.program().database(1))))
			local := m.local()
			p := m.start()
			text := m.becomes(c.state)
			version := strings.HasSuffix(name, "er's")
			if !strings.Contains(text, c.says) || strings.Contains(text, "takeover") != (c.state == owner.Hold) || strings.Contains(text, "don't take over for this") != version || !strings.Contains(text, ", generation 1, published up to 1\n") || strings.Contains(text, "?") {
				t.Error(text)
			}
			m.refuses(c.state)
			if !maps.EqualFunc(m.local(), local, bytes.Equal) {
				t.Error("something was changed")
			}
			must(t, errors.Join(os.Rename(dir, dir+"-wrong"), os.Rename(dir+"-right", dir))) // it isn't tried again by itself
			again := func() {
				if again := m.becomes(c.state); again != text {
					t.Errorf("%s\nwas\n%s", again, text)
				}
			}
			away := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
			m.cut.Store(&away)
			m.becomes(owner.Unreachable)
			m.cut.Store(nil)
			again()
			must(t, os.Chmod(m.Key, 0o644))
			m.becomes(owner.NoSecrets)
			must(t, os.Chmod(m.Key, 0o600))
			again()
			must(t, p.Stop(t.Context()))
			m.start()
			m.goesOn()
		})
	}
}

// What a killed run saved last is still in SQLite's log. A look may move it into the database, and loses none of it.
func TestAKilledRunsLogIsKept(t *testing.T) {
	rows := func(path string) []byte { // the content alone, written anew: equal bytes are equal rows
		into := filepath.Join(t.TempDir(), "rows")
		db, err := sql.Open("sqlite", path)
		must(t, err)
		defer db.Close()
		_, err = db.Exec("VACUUM INTO ?", into)
		must(t, err)
		b, err := os.ReadFile(into)
		must(t, err)
		return b
	}
	m := on(t)
	m.written()
	dir := recovery.Local(m.Dir, 1)
	run, err := sql.Open("sqlite", m.program().database(1))
	must(t, err)
	defer run.Close()
	_, err = run.Exec("CREATE TABLE _litestream_seq (id INTEGER PRIMARY KEY, seq INTEGER); INSERT INTO _litestream_seq VALUES (1, 77)")
	must(t, errors.Join(err, os.CopyFS(dir+"-killed", os.DirFS(dir)), os.CopyFS(dir+"-copy", os.DirFS(dir)), run.Close(), os.RemoveAll(dir), os.Rename(dir+"-killed", dir)))
	if i, err := os.Stat(m.program().database(1) + "-wal"); err != nil || i.Size() == 0 {
		t.Fatal("nothing is in the log: ", err)
	}
	want := rows(filepath.Join(dir+"-copy", "factory.db"))
	p := m.start()
	m.goesOn()
	must(t, p.Stop(t.Context()))
	if !bytes.Equal(rows(m.program().database(1)), want) {
		t.Error("the rows aren't the same")
	}
}

// Why one Factory's state can't be taken up says nothing about another's of the same generation, or about its own of another one.
func TestAnotherIsLookedAtAnew(t *testing.T) {
	for i, c := range [][2]string{{id("fac", 2), id("fac", 1)}, {`"generation":1`, `"generation":2`}} { // first wrong, then right
		m := on(t)
		m.written()
		must(t, os.CopyFS(recovery.Local(m.Dir, 2), os.DirFS(recovery.Local(m.Dir, 1))))
		if i == 1 { // generation 1 is marked
			audits := filepath.Join(recovery.Local(m.Dir, 1), "audits")
			must(t, errors.Join(os.Mkdir(audits, 0o700), os.WriteFile(filepath.Join(audits, "mismatch"), nil, 0o600)))
		}
		says := func(old, new string) {
			m.stored(func(o map[string][]byte) { o[Record] = bytes.Replace(o[Record], []byte(old), []byte(new), 1) })
		}
		says(c[1], c[0])
		m.start()
		m.becomes(owner.Hold)
		says(c[0], c[1])
		m.goesOn()
	}
}

func TestOneStoredFileIsEnough(t *testing.T) {
	m := on(t)
	m.s3.Page = 1
	m.s3.Objects = map[string][]byte{Lineages + "1/1": nil, Lineages + "1/2": nil, Artifacts + "1": nil}
	way := m.program().only(r2transport.Key{ID: r2transport.Hide("i"), Secret: r2transport.Hide("s"), Token: r2transport.Hide("t")}, &http.Transport{})
	if there, err := Files(t.Context(), way); !there || err != nil || len(m.s3.Seen) != 1 {
		t.Error(there, err, m.s3.Seen)
	}
}

// The owner's questions don't make it read more often than at its shortest interval, and a state that stays is logged once.
func TestQuestionsAskTheStorageSeldom(t *testing.T) {
	m := on(t)
	m.s3.Answer = func(*http.Request) int { return 440 + len(m.s3.Seen) } // so each look has a reason of its own, and none is tried again
	began := time.Now()
	p := m.start()
	for time.Since(began) < p.Every {
		m.becomes(owner.Unreachable)
	}
	_, seen := m.stored(none)
	if most := 1 + int(time.Since(began)/(p.Every/10)); len(seen) < 7 || len(seen) > most { // without a question it would be 4 looks
		t.Errorf("%d looks, and %d is the most: %s", len(seen), most, seen)
	}
	time.Sleep(p.Every / 5) // for the last question's look
	_, seen = m.stored(none)
	time.Sleep(p.Every * 3 / 2)
	if _, later := m.stored(none); len(later) <= len(seen) || len(later) > len(seen)+4 {
		t.Errorf("without a question it looked %d times", len(later)-len(seen))
	}
	must(t, p.Stop(t.Context()))
	if len(m.log) != 2 { // the start, and this
		t.Errorf("logged: %q", m.log)
	}
}

// Nothing that could write leaves it.
func TestItOnlyReads(t *testing.T) {
	m := on(t)
	way := m.program().only(r2transport.Key{ID: r2transport.Hide("i"), Secret: r2transport.Hide("s")}, &http.Transport{})
	for _, method := range []string{"PUT", "HEAD", "POST", "DELETE"} {
		_, err := way.Send(t.Context(), publication.CoordinationClient, r2transport.Request{Method: method, Key: Record})
		if _, seen := m.stored(none); err == nil || len(seen) != 0 {
			t.Error(method, err, seen)
		}
	}
}

func TestTheKeysFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k")
	for _, c := range []struct {
		text string
		mode os.FileMode
		want string
	}{{`{"id": "i", "secret": "hidden"}`, 0o600, ""}, {`{"id": "i", "secret": "hidden"}`, 0o640, "others may read"}, {`{"id": "i", "secret": "hidden"}`, 0o604, "others may read"},
		{`{"id": "", "secret": "hidden"}`, 0o600, "holds no key"}, {`{"id": "i"}`, 0o600, "holds no key"}, {`hidden`, 0o600, "holds no key"}} {
		must(t, errors.Join(os.WriteFile(path, []byte(c.text), 0o600), os.Chmod(path, c.mode)))
		if _, err := secret(path); (err == nil) != (c.want == "") || err != nil && (!strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "hidden")) {
			t.Errorf("%s: %v", c.text, err)
		}
	}
}

// Only one process has the local state.
func TestOnlyOneProgram(t *testing.T) {
	m := on(t)
	m.every = 10 * time.Minute // the next look is a minute away, and no answer waits for it
	p := m.start()
	other, twice := on(t), on(t) // with folders of their own: one has the first one's socket, one the same for both of its own
	other.Owner, twice.Owner = m.Owner, twice.Work
	for want, second := range map[string]*machine{"another priflyd uses " + m.Dir: m, "another program listens at " + m.Owner: other, "another program listens at " + twice.Work: twice} {
		if err := second.program().Start(); err == nil || !strings.Contains(err.Error()+":", want+":") {
			t.Error(want, err)
		}
	}
	m.becomes(owner.NoFactory) // the first goes on
	must(t, p.Stop(t.Context()))
	m.start()
	m.becomes(owner.NoFactory)
}

func TestOnlyTheOwnerIsTold(t *testing.T) {
	m := on(t)
	m.User++
	m.Actors = nil
	p := m.start()
	for path, mode := range map[string]os.FileMode{m.Owner: 0o666, m.Work: 0o666, m.Dir: 0o700} { // anyone may ask, and only this user sees the folder
		if i, err := os.Stat(path); err != nil || i.Mode().Perm() != mode {
			t.Error(path, i, err)
		}
	}
	if p.owner.Load().Wait >= 40*time.Second || p.work.Load().Wait >= 40*time.Second { // or "prifly bundle import" gives up first
		t.Error("a caller waits too long")
	}
	if got := ask[owner.Reply](t, m.Owner, owner.Request{Operation: "status"}); !strings.Contains(fmt.Sprint(got), "may ask nothing here") || got.Text != "" {
		t.Errorf("%+v", got)
	}
	if got := ask[api.Reply](t, m.Work, api.Request{Operation: "query"}); !strings.Contains(fmt.Sprint(got), "may ask nothing here") {
		t.Errorf("%+v", got)
	}
}

// A caller that says nothing doesn't hold the program up, and neither does a time that is over keep the sockets open.
func TestStop(t *testing.T) {
	m := on(t)
	over, end := context.WithCancel(t.Context())
	end()
	for _, ctx := range []context.Context{t.Context(), over} {
		p := m.start()
		for _, socket := range []string{m.Owner, m.Work} {
			c, err := net.Dial("unix", socket)
			must(t, err)
			defer c.Close()
		}
		began := time.Now()
		if err := p.Stop(ctx); err != nil && ctx != over || time.Since(began) > controller.DefaultShutdownBound {
			t.Error(err, time.Since(began))
		}
		for _, socket := range []string{m.Owner, m.Work} {
			if _, err := os.Lstat(socket); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", socket, err)
			}
		}
		p.lock.Close() // as the end of the process does
	}
}

// Only a socket that a killed run left is taken away.
func TestWhatIsAtTheSocketsPlace(t *testing.T) {
	m := on(t)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: m.Work, Net: "unix"})
	must(t, err)
	l.SetUnlinkOnClose(false)
	must(t, l.Close())
	must(t, m.start().Stop(t.Context()))
	must(t, os.WriteFile(m.Work, []byte("kept"), 0o600))
	if err := m.program().Start(); err == nil || !strings.Contains(err.Error(), "is no socket") {
		t.Error(err)
	}
	if b, _ := os.ReadFile(m.Work); string(b) != "kept" {
		t.Errorf("the file has %q", b)
	}
	if _, err := os.Lstat(m.Owner); !os.IsNotExist(err) {
		t.Error("the other socket is still open")
	}
	must(t, os.Remove(m.Work))
	m.start() // the folder is free again
}

// A socket that doesn't answer may still be in use.
func TestASocketInUseStays(t *testing.T) {
	for _, kind := range []int{syscall.SOCK_DGRAM, syscall.SOCK_STREAM} {
		m := on(t)
		s, err := syscall.Socket(syscall.AF_UNIX, kind, 0)
		must(t, err)
		defer syscall.Close(s)
		must(t, syscall.Bind(s, &syscall.SockaddrUnix{Name: m.Work}))
		if kind == syscall.SOCK_STREAM { // a listener whose queue is full: it holds one caller
			must(t, syscall.Listen(s, 0))
			c, err := net.Dial("unix", m.Work)
			must(t, err)
			defer c.Close()
		}
		err = m.program().Start()
		if _, gone := os.Lstat(m.Work); gone != nil || err == nil || !strings.Contains(err.Error(), "another program may use "+m.Work) {
			t.Error(kind, gone, err)
		}
	}
}

// It becomes active by itself once the record says so, and again after each start. What the last run saved and didn't publish comes first.
func TestItIsActive(t *testing.T) {
	m := on(t)
	m.factory()
	lifecycle := func(old, new string) {
		m.stored(func(o map[string][]byte) { o[Record] = bytes.Replace(o[Record], []byte(old), []byte(new), 1) })
	}
	lifecycle(`"ACTIVE"`, `"INITIALIZING"`)
	p := m.start()
	m.becomes(owner.Initializing)
	lifecycle(`"INITIALIZING"`, `"ACTIVE"`)
	last := ""
	for n := range 3 {
		m.becomes(owner.Active, fmt.Sprintf("generation 1, published up to %d\n", 2+2*n), "no attempt starts: ")
		must(t, p.Stop(t.Context()))
		if copier, _ := filepath.Glob(filepath.Join(m.Short, "ls*")); len(copier) != 0 || p.name == last {
			t.Error("after the stop:", copier, p.name)
		}
		last = p.name
		if _, err := os.Stat(p.database(1) + "-wal"); !os.IsNotExist(err) {
			t.Error("the database is still open: ", err)
		}
		db, err := store.Open(t.Context(), p.database(1))
		must(t, err)
		left := command(10+n, "test.leave")
		left.Events = []store.Event{change(10+n, "project", "prj")}
		_, err = db.Write(t.Context(), left)
		must(t, errors.Join(err, db.Close()))
		p = m.start()
	}
	m.becomes(owner.Active, "published up to 8\n")
	for _, op := range []string{"factory.create", "takeover.begin"} {
		if r := ask[owner.Reply](t, m.Owner, owner.Request{Operation: op}); !strings.Contains(r.Error+r.Refused, "can't do that yet") {
			t.Errorf("%s: %+v", op, r)
		}
	}
}

// How a start ends. Until it has renewed its grant, all tries that are used up are one of the last two, by what the next start still can.
func TestHowAStartEnds(t *testing.T) {
	for _, why := range []error{publication.ErrStopped, publication.ErrNoRestore, publication.ErrDamaged, publication.ErrBehind, replica.ErrMismatch, publication.ErrRecover, publication.ErrUnsure} {
		want := map[bool]string{true: owner.Broken, false: owner.Hold}[why == publication.ErrUnsure]
		if s := stopped(owner.Status{}, "it ends", fmt.Errorf("%w: %w", why, r2transport.ErrNoRoom)); s.State != want || !strings.Contains(s.Why, why.Error()) {
			t.Errorf("%v: %+v", why, s)
		}
	}
}

// The owner sees why a start waits, and no trouble that is over.
func TestWhatAStartWaitsFor(t *testing.T) {
	m := on(t)
	m.factory()
	refuse := func(status int, part string) {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && strings.Contains(r.URL.Path, part) {
				w.WriteHeader(status)
			} else {
				m.s3.ServeHTTP(w, r)
			}
		})
		m.cut.Store(&h)
	}
	refuse(403, "")
	p := m.start()
	m.becomes(owner.Starting, "Starting it again may leave only a takeover", "\nheld: at ", "status 403")
	m.cut.Store(nil)
	if text := m.becomes(owner.Active); strings.Contains(text, "held: ") {
		t.Error("it went through: ", text)
	}
	p.active.trouble(errors.New("a file stays"), time.Time{})
	m.becomes(owner.Active, "\nheld: at ", "a file stays")
	must(t, p.Stop(t.Context()))
	refuse(503, "/db/")
	p = m.start()
	m.becomes(owner.Starting, "\nnot published yet: ", "StatusCode: 503", "Tried again at ")
	refuse(403, "/db/") // the next try stops the group, and so the start
	m.becomes(owner.Hold, publication.ErrRecover.Error())
}
