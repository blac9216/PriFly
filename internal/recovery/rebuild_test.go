package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// V10c (D4), the part that needs no real storage. Position 6 holds the whole database, and 13 was never published.
func TestTheRecordedStateOrNone(t *testing.T) {
	const stock, first = "the stock restore", "every file from the first"
	damage := func(f *factory, name string) {
		b := bytes.Clone(f.s3.Objects["db/1/"+name])
		b[len(b)-1]++
		f.s3.Objects["db/1/"+name] = b
	}
	refuse := func(f *factory, name string) {
		f.s3.Answer = func(r *http.Request) int { return map[bool]int{true: 403}[strings.HasSuffix(r.URL.Path, name)] }
	}
	for name, c := range map[string]struct {
		damage func(f *factory)
		how    string
		err    error
		says   []string
	}{
		"sound":                   {func(f *factory) {}, stock, nil, nil},
		"a file that nobody uses": {func(f *factory) { damage(f, replicatest.Name(2)) }, stock, nil, nil},
		"the snapshot":            {func(f *factory) { damage(f, snap(4)) }, first, nil, nil},
		"a file of both ways":     {func(f *factory) { damage(f, replicatest.Name(10)) }, "", ErrNoMatch, []string{stock, first, "exit status 1", "position 10"}},
		"a file of each way": {func(f *factory) { damage(f, snap(4)); delete(f.s3.Objects, "db/1/"+replicatest.Name(2)) }, "", ErrNoMatch,
			[]string{snap(4), "position 2:"}},
		"the tool lies":                           {func(f *factory) { f.lies = true }, first, nil, nil},
		"it lies, and a file is gone":             {func(f *factory) { f.lies = true; delete(f.s3.Objects, "db/1/"+replicatest.Name(2)) }, "", ErrNoMatch, []string{"position 12 has the digest", "position 2:"}},
		"the tool fails":                          {func(f *factory) { f.fails = true }, first, nil, nil},
		"it fails, and a file is damaged":         {func(f *factory) { f.fails = true; damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"exit status 2", "position 2:"}},
		"no files lead there, and one is damaged": {func(f *factory) { f.fails, f.plan = true, replica.ErrMismatch; damage(f, replicatest.Name(2)) }, "", ErrNoMatch, []string{"exit status 2", "position 2:"}},
		"it has no plan, and a file is damaged":   {func(f *factory) { f.fails, f.plan = true, errors.New("no plan"); damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"no plan", "position 2:"}},
		"no answer, then damage":                  {func(f *factory) { refuse(f, snap(4)); damage(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"403", "position 2:"}},
		"damage, then no answer":                  {func(f *factory) { damage(f, snap(4)); refuse(f, replicatest.Name(2)) }, "", ErrUnsettled, []string{"403"}},
		"another record":                          {func(f *factory) {}, "", ErrNoMatch, []string{digest([]byte("x"))}},
		"no room is left":                         {func(f *factory) { f.grant.Reserve(r2transport.Room{Requests: 24576 - 3}, 0) }, "", ErrUnsettled, []string{"reservation"}},
	} {
		f := begin(t)
		for i := range 13 {
			f.commit(t, store.Write{})
			if f.copy(t, i == 5); i == 3 {
				f.snapshot()
			}
		}
		right, recorded := f.was[12], digest(f.was[12])
		if name == "another record" {
			recorded = digest([]byte("x"))
		}
		c.damage(f)
		im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
		must(t, os.WriteFile(im.Path, []byte("what was there before"), 0o600))
		before := len(f.s3.Objects)
		how, err := f.rebuild().To(t.Context(), im, 12, recorded)
		if how != c.how || !errors.Is(err, c.err) || errors.Is(err, ErrNoMatch) && errors.Is(err, ErrUnsettled) || len(f.s3.Objects) != before {
			t.Errorf("%s: %q, %v", name, how, err)
		}
		for _, says := range c.says {
			if !strings.Contains(fmt.Sprint(err), says) {
				t.Errorf("%s: %v doesn't say %q", name, err, says)
			}
		}
		b, _ := os.ReadFile(im.Path)
		if left, _ := filepath.Glob(im.Path + "*"); c.err == nil && (!bytes.Equal(b, right) || im.At != 12 || im.SHA256 != digest(b)) || c.err != nil && (len(left) != 0 || im.At != 0) {
			t.Errorf("%s: an image of %d bytes at %d, and %q", name, len(b), im.At, left)
		}
		for _, k := range f.s3.Seen {
			if !strings.HasPrefix(k, "GET") {
				t.Errorf("%s: %s", name, k)
			}
		}
		if want := map[string]int{"sound": 1 + 12 - 4, "the tool lies": 1 + 12 - 4 + 1 + 12}[name]; want > 0 && len(f.s3.Seen) != want {
			t.Errorf("%s took %q", name, f.s3.Seen)
		}
	}
}

// A failure of this machine is no proof of damage, and it doesn't keep an older root from giving the state.
func TestALocalFailureSettlesNothing(t *testing.T) {
	f := begin(t)
	for range 4 {
		f.commit(t, store.Write{})
		if f.copy(t, false); f.at == 3 {
			f.snapshot()
		}
	}
	f.lies = true
	im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
	failed := false
	f.s3.Answer = func(r *http.Request) int {
		if !failed && strings.HasSuffix(r.URL.Path, replicatest.Name(3)) && os.Remove(im.Path) == nil { // the image can't be written after it
			must(t, os.Mkdir(im.Path, 0o700))
			failed = true
		}
		return 0
	}
	if how, err := f.rebuild().To(t.Context(), im, 3, digest(f.was[3])); !failed || !errors.Is(err, ErrUnsettled) || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("%q, %v", how, err)
	}
	f.root("db/1/", 1, f.was[1])
	f.root("db/1/", 2, f.was[2])
	f.s3.Objects["db/1/"+snap(3)], f.lies, failed = nil, false, false
	if how, err := f.rebuild().To(t.Context(), im, 3, digest(f.was[3])); !failed || how != "the recovery root at 1" || err != nil || im.SHA256 != digest(f.was[3]) {
		t.Errorf("%q, %v", how, err)
	}
}

// The snapshot in use is damaged. A rebuild from the older root takes one ticket's requests at most.
func TestARebuildFromARootFitsATicket(t *testing.T) {
	f := begin(t)
	r, _ := recorder(f)
	f.commit(t, store.Write{})
	f.copy(t, false)
	f.idle(4000)
	f.snapshot()
	f.idle(95)
	f.audited(t, "db/1/")
	must(t, r.Refresh(t.Context()))
	f.copy(t, false)
	f.snapshot()
	f.commit(t, store.Write{})
	f.idle(4094)
	f.copy(t, false)
	delete(f.s3.Objects, "db/1/"+snap(4097))
	f.s3.Seen = nil
	f.open(t, r2transport.Room{Requests: 24576}, "db/1/", RootsPrefix)
	im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
	how, err := f.rebuild().To(t.Context(), im, f.at, digest(f.was[f.at]))
	if n := len(f.s3.Seen); err != nil || f.at != 2*Every || how != "the recovery root at 4096" || im.SHA256 != digest(f.was[f.at]) || n > 8192 {
		t.Errorf("%q, %v: %d requests to position %d", how, err, n, f.at)
	}
}

// A rebuild over the recovery roots at 4, 7 and 9 of 12 positions, with snapshots at 3, 6 and 8. 13 was never published,
// but it has a snapshot and a root too.
func TestTheNewestGoodRoot(t *testing.T) {
	const first = "every file from the first"
	root := func(at int) string { return fmt.Sprintf("the recovery root at %d", at) }
	damage := func(f *factory, names ...string) {
		for _, name := range names {
			b := bytes.Clone(f.s3.Objects[name])
			if b[len(b)-1]++; strings.HasPrefix(name, RootsPrefix) { // a list that still can be read
				b = append(f.s3.Objects[name][:len(b):len(b)], ' ')
			}
			f.s3.Objects[name] = b
		}
	}
	file := func(at uint64) string { return "db/1/" + replicatest.Name(at) }
	answer := func(f *factory, status int, part string) {
		f.s3.Answer = func(r *http.Request) int {
			return map[bool]int{true: status}[strings.Contains(r.URL.Path+"?"+r.URL.RawQuery, part)]
		}
	}
	const odd = `{"version":"2","lineage":"db/1/","position":8}`
	put := func(f *factory, list string) { f.s3.Objects[RootsPrefix+digest([]byte(list))] = []byte(list) }
	newest, all := "db/1/"+snap(8), []string{"db/1/" + snap(8), "db/1/" + snap(6), "db/1/" + snap(3)}
	for name, c := range map[string]struct {
		damage func(f *factory, roots map[uint64]string)
		how    string
		err    error
		says   string
		reads  map[uint64]int // how often these files, after the stock restore
	}{
		"the newest snapshot":     {func(f *factory, _ map[uint64]string) { damage(f, newest) }, root(7), nil, "", map[uint64]int{7: 1, 8: 1, 12: 1}},
		"it is missing":           {func(f *factory, _ map[uint64]string) { delete(f.s3.Objects, newest) }, root(7), nil, "", nil},
		"two snapshots":           {func(f *factory, _ map[uint64]string) { damage(f, all[:2]...) }, root(4), nil, "", map[uint64]int{4: 1, 5: 1, 12: 1}},
		"every snapshot":          {func(f *factory, _ map[uint64]string) { damage(f, all...) }, first, nil, "", map[uint64]int{1: 1, 12: 1}},
		"a file before its root":  {func(f *factory, _ map[uint64]string) { damage(f, newest, file(1), file(6)) }, root(7), nil, "", nil},
		"a file that all need":    {func(f *factory, _ map[uint64]string) { damage(f, file(10)) }, "", ErrNoMatch, "position 10", map[uint64]int{10: 1, 8: 0, 5: 0}},
		"one is missing":          {func(f *factory, _ map[uint64]string) { delete(f.s3.Objects, file(12)) }, "", ErrNoMatch, "position 12", map[uint64]int{12: 1, 8: 0}},
		"one can't be read":       {func(f *factory, _ map[uint64]string) { answer(f, 403, file(10)) }, "", ErrUnsettled, "403", map[uint64]int{10: 4, 8: 3, 1: 1}},
		"a file of the older":     {func(f *factory, _ map[uint64]string) { damage(f, newest, "db/1/"+snap(6), file(6)) }, "", ErrNoMatch, "position 6", map[uint64]int{5: 1, 6: 1, 1: 0}},
		"the tool fails, and one": {func(f *factory, _ map[uint64]string) { f.fails = true; damage(f, file(3)) }, "", ErrUnsettled, "exit status 2", nil},
		"the newest root's list":  {func(f *factory, roots map[uint64]string) { damage(f, newest, roots[7]) }, root(4), nil, "", nil},
		"nothing but its error":   {func(f *factory, roots map[uint64]string) { damage(f, newest, roots[7], file(8)) }, "", ErrNoMatch, "is no manifest", nil},
		"a list that isn't one":   {func(f *factory, _ map[uint64]string) { put(f, odd); damage(f, newest, file(8)) }, "", ErrNoMatch, digest([]byte(odd)), nil},
		"one of nothing":          {func(f *factory, _ map[uint64]string) { put(f, "{}"); damage(f, newest, file(8)) }, "", ErrNoMatch, digest([]byte("{}")), nil},
		"it changes nothing":      {func(f *factory, _ map[uint64]string) { put(f, "no JSON"); damage(f, newest) }, root(7), nil, "", nil},
		"a list that is refused":  {func(f *factory, roots map[uint64]string) { damage(f, newest, file(8)); answer(f, 403, roots[7]) }, "", ErrUnsettled, "403", nil},
		"no list of them":         {func(f *factory, _ map[uint64]string) { damage(f, newest, file(1)); answer(f, 403, "prefix=roots") }, "", ErrUnsettled, "the recovery roots", nil},
		"no list, and no need":    {func(f *factory, _ map[uint64]string) { damage(f, newest); answer(f, 403, "prefix=roots") }, first, nil, "", nil},
		"another lineage's": {func(f *factory, roots map[uint64]string) {
			for _, key := range roots {
				delete(f.s3.Objects, key)
			}
			damage(f, newest)
			f.root("db/2/", 4, f.was[4])
		}, first, nil, "", nil},
		"a wrong digest": {func(f *factory, _ map[uint64]string) {
			damage(f, newest)
			f.root("db/1/", 7, nil)
			f.root("db/1/", 5, []byte("x"))
		}, root(7), nil, "", nil},
		"a wrong digest, newest": {func(f *factory, roots map[uint64]string) {
			damage(f, newest)
			delete(f.s3.Objects, roots[7])
			f.root("db/1/", 6, []byte("x"))
		}, root(4), nil, "", nil},
	} {
		f := begin(t)
		roots := map[uint64]string{}
		for i := range 13 {
			f.commit(t, store.Write{})
			if f.copy(t, i == 9); f.at == 3 || f.at == 6 || f.at == 8 || f.at == 13 { // position 10 holds the whole database
				f.snapshot()
			}
			if f.at == 4 || f.at == 7 || f.at == 9 || f.at >= 12 {
				roots[f.at] = f.root("db/1/", f.at, f.was[f.at])
			}
		}
		c.damage(f, roots)
		im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
		how, err := f.rebuild().To(t.Context(), im, 12, digest(f.was[12]))
		if how != c.how || !errors.Is(err, c.err) || errors.Is(err, ErrNoMatch) && errors.Is(err, ErrUnsettled) || !strings.Contains(fmt.Sprint(err), c.says) {
			t.Errorf("%s: %q, %v", name, how, err)
		}
		b, gone := os.ReadFile(im.Path)
		if c.err == nil && !bytes.Equal(b, f.was[12]) || c.err != nil && !errors.Is(gone, os.ErrNotExist) {
			t.Errorf("%s: an image of %d bytes, %v", name, len(b), gone)
		}
		seen := fmt.Sprint(f.s3.Seen)
		for at, want := range c.reads {
			if n := strings.Count(seen[strings.LastIndex(seen, RootsPrefix):], file(at)); n != want {
				t.Errorf("%s: file %d was read %d times, want %d", name, at, n, want)
			}
		}
	}
}

// A start that claimed the standby grant, and one that took over, died before they published anything. Each had written a file, and
// the record still leads to what was published last.
func TestTheRecordOfADeadStart(t *testing.T) {
	const key = "coordination.json"
	f := begin(t)
	f.commit(t, store.Write{})
	f.copy(t, false)
	at, a := f.at, strings.Repeat("a", 64)
	txid := fmt.Sprintf("%016x", at)
	proof := &publication.Receipt{Kind: "FULL", Lineage: "db/1/", TXID: txid, First: 1, Last: 1, Members: []publication.Member{}, Image: digest(f.was[at]), Tools: publication.Tools{Litestream: a, Config: a, Reader: "r"}}
	first := publication.Coordination{Kind: "coordination_record", Version: 2, Factory: tid("fac", 1), Generation: 1, Lifecycle: "ACTIVE", Sequence: 1, TXID: txid, Lineage: "db/1/", Prefix: "db/1/", Update: tid("upd", 1), Receipt: proof}
	f.open(t, r2transport.Room{Bytes: 768 << 20, Writes: 3072, Requests: 24576}, "db/1/", RootsPrefix, key)
	record := f.tr.For(publication.CoordinationClient)
	must(t, publication.Begin(t.Context(), record, key, &first))
	claims, err := publication.OpenFrontier(t.Context(), key, 1, nil, func(*r2transport.Account) storage.Transport { return record }, f.grant)
	must(t, err)
	must(t, claims.Claim(t.Context(), tid("stg", 1), "x", f.grant))
	f.commit(t, store.Write{})
	f.copy(t, true) // as Litestream does after a restart
	f.snapshot()
	for _, start := range []string{"a claim", "a takeover"} {
		c, _, err := publication.ReadRecord(t.Context(), record, key)
		must(t, err)
		was := c.Receipt
		if start == "a takeover" {
			c.Predecessor = &publication.Predecessor{Update: c.Update, Generation: 1, Sequence: 1, TXID: txid, Lineage: "db/1/", Prefix: "db/1/", Receipt: was}
			c.Generation, c.Lifecycle, c.Receipt, c.Claim, c.Prefix = 2, "INITIALIZING", nil, nil, "db/2/"
			var v any
			b, _ := json.Marshal(c)
			d := json.NewDecoder(bytes.NewReader(b))
			d.UseNumber()
			must(t, d.Decode(&v))
			f.s3.Objects[key], _ = store.Canonical(v)
			c, _, err = publication.ReadRecord(t.Context(), record, key)
			must(t, err)
			was = c.Predecessor.Receipt
		} else if c.Claim == nil {
			t.Fatal("nothing was claimed")
		}
		at, err := strconv.ParseUint(c.TXID, 16, 64)
		im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
		if how, err2 := f.rebuild().To(t.Context(), im, at, was.Image); err != nil || err2 != nil || how != "the stock restore" || im.SHA256 != digest(f.was[1]) {
			t.Errorf("%s: %q, %v", start, how, errors.Join(err, err2))
		}
	}
}

// The same with the real program, which PRIFLY_LITESTREAM names.
func TestWithLitestream(t *testing.T) {
	program := os.Getenv("PRIFLY_LITESTREAM")
	if program == "" {
		t.Skip("PRIFLY_LITESTREAM names no Litestream")
	}
	f := begin(t)
	dir, err := os.MkdirTemp("", "ls")
	must(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	config, _ := replica.Settings()
	s := replica.Setup{Program: program, SHA256: replica.Pinned, Dir: dir, Database: f.path, Bucket: "b", Prefix: "db/1/", Door: f.tr, Client: "writer", Secret: "door", Log: os.Stderr,
		Config: config + "levels:\n  - interval: 500ms\nsnapshot:\n  interval: 2s\n"}
	l, err := replica.Start(t.Context(), s)
	must(t, err)
	restored := func(at uint64) []byte {
		t.Helper()
		path := filepath.Join(t.TempDir(), "stock.db")
		must(t, l.Restore(t.Context(), "recovery", at, path))
		b, err := os.ReadFile(path)
		must(t, err)
		return b
	}
	var at, root uint64
	for i := range 14 {
		f.commit(t, store.Write{})
		at, err = l.Sync(t.Context())
		must(t, err)
		if time.Sleep(400 * time.Millisecond); i == 1 {
			root = at
			f.root("db/1/", at, restored(at))
		}
	}
	want := digest(restored(at))
	must(t, l.Stop())
	stored := maps.Clone(f.s3.Objects)
	s.Database = filepath.Join(t.TempDir(), "nothing.db") // as on another machine
	l, err = replica.Open(s)
	must(t, err)
	defer l.Stop()
	_, err = l.Files(t.Context(), "recovery", at)
	newest := l.Snapshot()
	if err != nil || newest <= root || newest > at {
		t.Fatalf("the plan starts at %d, the root is at %d of %d: %v", newest, root, at, err)
	}
	r := f.rebuild()
	r.Stock = l
	level0 := func(key string) bool { return strings.HasPrefix(key, "db/1/0000/") }
	for how, spoiled := range map[string]func(key string) bool{
		"the stock restore": func(string) bool { return false },
		fmt.Sprintf("the recovery root at %d", root): func(key string) bool {
			return strings.HasSuffix(key, fmt.Sprintf("-%016x.ltx", newest)) && !level0(key)
		},
		"every file from the first": func(key string) bool { return !level0(key) },
		"": func(key string) bool {
			return strings.HasPrefix(key, "db/") && !level0(key) || strings.HasSuffix(key, replicatest.Name(root+1))
		},
	} {
		f.s3.Lock() // the program goes on asking
		for key, b := range stored {
			if f.s3.Objects[key] = b; spoiled(key) {
				f.s3.Objects[key] = b[:len(b)-9]
			}
		}
		f.s3.Unlock()
		im := &replica.Image{Path: filepath.Join(t.TempDir(), "image.db")}
		got, err := r.To(t.Context(), im, at, want)
		if got != how || how == "" && !errors.Is(err, ErrNoMatch) || how != "" && (err != nil || im.SHA256 != want) {
			t.Errorf("wanted %q: %q, %v", how, got, err)
		}
	}
}
