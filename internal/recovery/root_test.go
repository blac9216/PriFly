package recovery

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/replica/replicatest"
	"github.com/blac9216/PriFly/internal/store"
)

// audited has the next commit store that the last position was published, and that its audit passed.
func (f *factory) audited(t *testing.T, lineage string) {
	t.Helper()
	image := digest(f.was[f.at])
	body := fmt.Sprintf(`{"lineage":%q,"txid":"%016x","last_sequence":%d,"image_sha256":%q}`, lineage, f.at, f.n, image)
	f.commit(t, store.Write{Receipt: &store.Receipt{Update: tid("upd", f.n), Generation: 1, Sequence: int64(f.n), Body: []byte(body)}, Audit: &store.Audit{Position: f.at, Image: image, At: time.Now()}})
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
}
