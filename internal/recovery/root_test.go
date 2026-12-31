package recovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/artifacts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/store"
)

// lane decides and saves at once, as the publication's does after the uploads.
type lane struct {
	*factory
	fails error // after the upload
	ends  publication.Disposition
	first func() // before it decides
	then  func() // before it saves
}

func (l *lane) SubmitStored(ctx context.Context, c store.Command, bodies map[string]publication.Body, up publication.Uploads, decide publication.Decide) (publication.Answer, error) {
	if l.first != nil {
		l.first()
	}
	if c.Type != "recovery_root.record" {
		return publication.Answer{}, fmt.Errorf("the lane knows no %q", c.Type)
	}
	a := publication.Answer{Disposition: l.ends}
	return a, l.db.Now(ctx, func(v *store.View) error {
		w, err := decide(v)
		if err != nil {
			return err
		}
		if l.then != nil {
			l.then()
		}
		for _, need := range w.Needs() {
			b := bodies[need.Digest]
			p, err := up.Put(ctx, b.MediaType, b.Bytes, func(context.Context) error { return nil })
			if err != nil {
				return err
			}
			w.Proofs = append(w.Proofs, store.Artifact(p))
		}
		if l.fails != nil || l.ends != publication.Released {
			return l.fails
		}
		w.Command = c
		_, err = l.db.Write(ctx, w)
		return err
	})
}

func (f *factory) list(ctx context.Context, each func(string, int64) error) error {
	return f.tr.List(ctx, "roots", RootsPrefix, each)
}

func recorder(f *factory) (*Roots, *lane) {
	l := &lane{factory: f, ends: publication.Released}
	return &Roots{Read: func(g func(*store.View) error) error { return f.db.Now(context.Background(), g) }, Lane: l, Actor: tid("act", 1), List: f.list, Keys: []Key{{"replica", 2}},
		Uploads: &artifacts.Uploads{Prefix: RootsPrefix, Grants: r2transport.Uploads{Transport: f.tr, Meter: f.meter, Client: "roots"}, OnPause: func(string, error, time.Time) {}}}, l
}

// audited has the next commit store that the last position was published, and that its audit passed.
func (f *factory) audited(t *testing.T, lineage string) {
	t.Helper()
	image := digest(f.was[f.at])
	body := fmt.Sprintf(`{"lineage":%q,"txid":"%016x","last_sequence":%d,"image_sha256":%q}`, lineage, f.at, f.n, image)
	f.commit(t, store.Write{Receipt: &store.Receipt{Update: tid("upd", f.n), Generation: 1, Sequence: int64(f.n), Body: []byte(body)}, Audit: &store.Audit{Position: f.at, Image: image, At: time.Now()}})
}

func (f *factory) roots(t *testing.T, lineage string) (out []store.Root) {
	t.Helper()
	must(t, f.db.Now(t.Context(), func(v *store.View) (err error) { out, err = v.Roots(t.Context(), lineage); return err }))
	return out
}

// evidence is a record that needs an artifact in the storage.
func evidence(n int, digest string) store.Write {
	a := map[string]any{"location": "r2:artifacts/" + digest, "digest": digest, "size": 5, "media_type": "text/plain", "access": "a", "requirement": "REQUIRED", "retention": "r"}
	w := store.Write{Records: []map[string]any{{"kind": "recovery_root", "schema_version": 1, "id": tid("rrm", n), "revision": 1, "lineage": "another/", "position": 1, "application_sequence": 1,
		"image_digest": digest, "manifest": a}}, Events: []store.Event{{ID: tid("evt", 1000+n), Type: "x.y", TypeVersion: 1, Subject: store.Ref{Kind: "recovery_root", ID: tid("rrm", n), Revision: 1}}}}
	w.Proofs = w.Needs()
	return w
}

// target adds a record that names a commit, and what it refers to.
func target(t *testing.T, w *store.Write) {
	t.Helper()
	for n, kind := range []string{"repository", "planning_record", "requirement", "validation_target"} {
		var f struct{ Valid []map[string]any }
		b, err := os.ReadFile("../store/testdata/records/" + kind + ".json")
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		must(t, errors.Join(err, d.Decode(&f)))
		r := f.Valid[0]
		delete(r, "provenance")
		r["id"], r["revision"] = tid([]string{"repo", "plr", "req", "vt"}[n], 1), 1
		switch kind {
		case "repository":
			delete(r, "protection_evidence")
			r["capabilities"] = []any{}
		case "requirement":
			r["planning_record"].(map[string]any)["revision"], r["edges"] = 1, []any{}
		case "validation_target":
			r["version_set"], r["configuration"].(map[string]any)["requirement"] = r["version_set"].([]any)[:1], "OPTIONAL"
		}
		w.Records = append(w.Records, r)
		if kind != "planning_record" {
			w.Events = append(w.Events, store.Event{ID: tid("evt", 1500+n), Type: "x.y", TypeVersion: 1, Subject: store.Ref{Kind: kind, ID: r["id"].(string), Revision: 1}})
		}
	}
}

// idle stores n positions in which nothing changed.
func (f *factory) idle(n int) {
	for range n {
		f.at++
		f.was[f.at] = f.was[f.at-1]
		f.put(replicatest.Name(f.at), replicatest.File(f.at, f.was[f.at], f.was[f.at]))
	}
}

func TestWhatARootNames(t *testing.T) {
	f := begin(t)
	r := &Roots{Keys: []Key{{"replica", 1}, {"replica", 2}}}
	due := func(every uint64) (m *Manifest) {
		t.Helper()
		r.Every = every
		must(t, f.db.Now(t.Context(), func(v *store.View) (err error) { m, err = r.due(t.Context(), v); return err }))
		return m
	}
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	w := evidence(1, a)
	target(t, &w)
	f.commit(t, w)
	f.copy(t, false)
	if m := due(1); m != nil {
		t.Errorf("nothing was audited: %+v", m)
	}
	f.idle(4094)
	f.audited(t, "db/1/")
	if m := due(0); m != nil {
		t.Errorf("4,095 files: %+v", m)
	}
	f.copy(t, false)
	if m := due(Every); m != nil {
		t.Errorf("the audit is of the position before: %+v", m)
	}
	f.commit(t, store.Write{Audit: &store.Audit{Position: f.at, Image: digest(f.was[f.at]), At: time.Now()}})
	if m := due(Every); m != nil {
		t.Errorf("an audit of what no receipt names: %+v", m)
	}
	sequence := int64(f.n)
	f.audited(t, "db/1/")
	late, commit := evidence(2, b), w.Records[len(w.Records)-1] // after the audited position
	commit["id"], commit["version_set"].([]any)[0].(map[string]any)["commit"] = tid("vt", 7), strings.Repeat("c", 40)
	late.Records = append(late.Records, commit)
	late.Events = append(late.Events, store.Event{ID: tid("evt", 1600), Type: "x.y", TypeVersion: 1, Subject: store.Ref{Kind: "validation_target", ID: tid("vt", 7), Revision: 1}})
	f.commit(t, late)
	want := Manifest{1, "db/1/", 4096, sequence, digest(f.was[4096]), []Git{{tid("repo", 1), strings.Repeat("a", 40)}}, []Key{{"replica", 1}, {"replica", 2}}, []Part{{"r2:artifacts/" + a, a, 5}}}
	r.Keys = nil
	if err := f.db.Now(t.Context(), func(v *store.View) error {
		m, err := r.due(t.Context(), v)
		return errors.Join(err, map[bool]error{true: errors.New("a manifest")}[m != nil])
	}); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Errorf("without a key: %v", err)
	}
	r.Keys = want.Keys
	for _, every := range []uint64{0, Every} {
		if m := due(every); m == nil || fmt.Sprint(*m) != fmt.Sprint(want) {
			t.Errorf("%+v, want %+v", m, want)
		}
	}
	w = evidence(3, b)
	w.Records[0]["lineage"], w.Records[0]["position"] = "db/1/", 4096
	f.commit(t, w)
	w = evidence(4, a)
	w.Records[0]["lineage"], w.Records[0]["position"] = "db/1/", 10 // an older one stays
	f.commit(t, w)
	if m := due(Every); m != nil {
		t.Errorf("there is a root: %+v", m)
	}
	f.idle(20)
	f.audited(t, "db/1/")
	if m := due(Every); m != nil {
		t.Errorf("20 files after it: %+v", m)
	}
	if m := due(1); m != nil {
		t.Errorf("the same audit was looked at twice: %+v", m)
	}
	if f.audited(t, "db/1/"); due(1) == nil { // as before an upgrade
		t.Error("no root at the caller's wish")
	}
	if f.audited(t, "db/2/"); due(Every) == nil {
		t.Error("another lineage has none")
	}
	db, err := sql.Open("sqlite", f.path)
	must(t, err)
	for _, table := range []string{"publication_audit", "publication_receipt", "recovery_root", "artifact"} { // a read that fails is no empty list
		_, err := db.Exec("ALTER TABLE " + table + " RENAME TO away")
		must(t, err)
		if err := f.db.Now(t.Context(), func(v *store.View) (err error) {
			_, err = (&Roots{Keys: want.Keys, Every: 1}).due(t.Context(), v)
			return err
		}); err == nil {
			t.Error("a manifest was made without ", table)
		}
		_, err = db.Exec("ALTER TABLE away RENAME TO " + table)
		must(t, err)
	}
	_, err = db.Exec("UPDATE record_content SET bytes = x'7b'")
	must(t, errors.Join(err, db.Close()))
	f.audited(t, "db/2/")
	if err := f.db.Now(t.Context(), func(v *store.View) (err error) { _, err = r.due(t.Context(), v); return err }); err == nil {
		t.Error("a manifest was made although its commits can't be read")
	}
}

// Whoever reads a manifest sees that a list is empty, and not that it is missing.
func TestAnEmptyClosureSaysSo(t *testing.T) {
	f := begin(t)
	f.commit(t, store.Write{})
	f.copy(t, false)
	f.audited(t, "db/1/")
	r := &Roots{Keys: []Key{{"replica", 2}}, Every: 1}
	must(t, f.db.Now(t.Context(), func(v *store.View) error {
		m, err := r.due(t.Context(), v)
		b, err2 := json.Marshal(m)
		want := fmt.Sprintf(`{"version":1,"lineage":"db/1/","position":1,"application_sequence":1,"image_sha256":%q,"git":[],"keys":[{"identity":"replica","generation":2}],"artifacts":[]}`, digest(f.was[1]))
		if string(b) != want {
			t.Errorf("%s, want %s", b, want)
		}
		return errors.Join(err, err2)
	}))
	full, err := json.Marshal(Manifest{Git: []Git{{"repo_1", "c"}}, Artifacts: []Part{{"r2:a", "d", 5}}}) // a later version reads what this one stored
	if want := `"git":[{"repository":"repo_1","commit":"c"}],"keys":null,"artifacts":[{"location":"r2:a","sha256":"d","size":5}]}`; err != nil || !strings.HasSuffix(string(full), want) {
		t.Errorf("%s, want %s at its end, %v", full, want, err)
	}
}

func TestARootAfter4096Files(t *testing.T) {
	f := begin(t)
	r, l := recorder(f)
	refresh := func(want ...uint64) {
		t.Helper()
		must(t, r.Refresh(t.Context()))
		got := []uint64{}
		for _, x := range f.roots(t, "db/1/") {
			got = append(got, x.Position)
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("roots at %d, want %d", got, want)
		}
	}
	f.commit(t, store.Write{})
	f.copy(t, false)
	refresh() // nothing was audited
	f.idle(4094)
	f.audited(t, "db/1/")
	refresh() // 4,095 files
	f.copy(t, false)
	image, sequence := digest(f.was[4096]), int64(f.n)
	f.audited(t, "db/1/")

	l.fails = errors.New("the lane stopped")
	if err := r.Refresh(t.Context()); !errors.Is(err, l.fails) || len(f.roots(t, "db/1/")) != 0 {
		t.Errorf("%v, roots %v", err, f.roots(t, "db/1/"))
	}
	l.fails, l.ends = nil, publication.Rejected
	if err := r.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), string(publication.Rejected)) {
		t.Errorf("a rejected command: %v", err)
	}
	l.ends = publication.Released
	refresh(4096)
	refresh(4096)
	if got := f.roots(t, "db/1/")[0]; got != (store.Root{Position: 4096, Sequence: sequence, Image: image}) {
		t.Errorf("%+v", got)
	}
	n := 0
	for k, b := range f.s3.Objects {
		var m Manifest
		if strings.HasPrefix(k, RootsPrefix) {
			must(t, json.Unmarshal(b, &m))
			if n++; k != RootsPrefix+digest(b) || m.Position != 4096 || m.Image != image {
				t.Errorf("%s: %+v", k, m)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d manifests", n)
	}

	f.copy(t, false)
	f.idle(4094)
	f.audited(t, "db/1/")
	refresh(4096)
	f.idle(1)
	f.audited(t, "db/1/")
	refresh(8192, 4096) // the older one stays
	f.idle(1)
	f.audited(t, "db/1/")
	refresh(8192, 4096)
}

// An earlier try that was published after all is found in the lane.
func TestARootIsRecordedOnce(t *testing.T) {
	f := begin(t)
	r, l := recorder(f)
	f.commit(t, store.Write{})
	f.copy(t, false)
	f.idle(4095)
	f.audited(t, "db/1/")
	earlier, _ := recorder(f)
	l.first = func() { must(t, earlier.Refresh(t.Context())) }
	if err := r.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "is a recovery root already") || len(f.roots(t, "db/1/")) != 1 {
		t.Errorf("%v, roots %v", err, f.roots(t, "db/1/"))
	}
}

// Whenever nothing was recorded, Refresh says so, and the next call records the root.
func TestNoRootIsMissedInSilence(t *testing.T) {
	f := begin(t)
	r, l := recorder(f)
	r.Every = 1
	db, err := sql.Open("sqlite", f.path)
	must(t, err)
	defer db.Close()
	rename := func(from, to string) func() {
		return func() {
			_, err := db.Exec("ALTER TABLE " + from + " RENAME TO " + to)
			must(t, err)
		}
	}
	f.commit(t, store.Write{})
	f.copy(t, false)
	f.audited(t, "db/1/")
	fails := func(what, says string) {
		t.Helper()
		if err := r.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	l.ends = publication.Unresolved // so the lane ends, without an error, when its caller's time does
	fails("no outcome", string(publication.Unresolved))
	l.ends = publication.Released
	rename("publication_audit", "away")()
	fails("the published state can't be read", "publication_audit")
	rename("away", "publication_audit")()
	l.first, l.then = rename("recovery_root", "away"), rename("away", "recovery_root")
	fails("the roots can't be read in the lane", "recovery_root")
	l.first, l.then = nil, nil
	rename("away", "recovery_root")()
	if err := r.Refresh(t.Context()); err != nil || len(f.roots(t, "db/1/")) != 1 {
		t.Errorf("%v, roots %v", err, f.roots(t, "db/1/"))
	}
}

// The first ordinary grant has to name the folder. Without it nothing waits: the error comes at once, and says what lacks.
func TestAGrantWithoutTheFolder(t *testing.T) {
	f := begin(t)
	r, _ := recorder(f)
	f.commit(t, store.Write{})
	f.copy(t, false)
	f.audited(t, "db/1/")
	r.Every = 1
	f.open(t, r2transport.Room{Bytes: 1 << 20, Writes: 10, Requests: 10}, "db/1/")
	if err := r.Refresh(t.Context()); err == nil || !strings.Contains(err.Error(), "can be stored in roots/") || !strings.Contains(err.Error(), `"roots/" is outside`) || len(f.roots(t, "db/1/")) != 0 {
		t.Errorf("%v, roots %v", err, f.roots(t, "db/1/"))
	}
	f.open(t, r2transport.Room{Bytes: 1 << 20, Writes: 10, Requests: 10}, "db/1/", RootsPrefix)
	if err := r.Refresh(t.Context()); err != nil || len(f.roots(t, "db/1/")) != 1 { // one, whatever was added
		t.Errorf("%v, roots %v", err, f.roots(t, "db/1/"))
	}
	n := 0
	must(t, f.list(t.Context(), func(string, int64) error { n++; return nil }))
	needed := []store.Artifact{}
	must(t, f.db.Now(t.Context(), func(v *store.View) (err error) { needed, err = v.Artifacts(t.Context(), v.Sequence()); return err }))
	if n != 1 || len(needed) != 1 || !strings.HasPrefix(needed[0].Location, "r2:"+RootsPrefix) || f.s3.Objects[needed[0].Location[3:]] == nil {
		t.Errorf("%d listed, and what is pinned is %v", n, needed)
	}
}
