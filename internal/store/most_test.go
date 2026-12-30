package store

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
)

// measured compares each write with what was said of it. What a commit adds to the write-ahead log is what it writes to
// the database file, page by page. total has what was said after them all.
func measured(t *testing.T) (d *DB, write func(name string, w Write, members int64), total func()) {
	d, path := opened(t)
	for _, q := range []string{"PRAGMA wal_autocheckpoint = 0", "PRAGMA synchronous = OFF"} {
		if _, err := d.write.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	log := func() int64 {
		s, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		return s.Size()
	}
	size := func() (n int64) {
		if err := d.read.QueryRow("SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	last, all := int64(0), Size{}
	write = func(name string, w Write, members int64) {
		t.Helper()
		most, err := w.Most()
		if err != nil {
			t.Fatal(err)
		}
		pages, had := size(), log()
		last = must(t, d, w).Sequence
		wrote, grew, says := log()-had, size()-pages, most.New+min(most.Old, pages)
		after, err := d.Wrote(t.Context(), last-1)
		if err != nil || after.New > most.New || after.Old > most.Old {
			t.Errorf("%s: %+v before, and more after it: %+v, %v", name, most, after, err)
		}
		all.add(after)
		if least := after.New + min(after.Old, pages); least < wrote || after.New < grew || says > 6*wrote+1<<20+members*memberPages {
			t.Errorf("%s: wrote %d, %d of it new, and was said to write %d before and %d after, %d new", name, wrote, grew, says, least, after.New)
		}
	}
	return d, write, func() {
		t.Helper()
		none, _ := d.Wrote(t.Context(), last)
		if every, err := d.Wrote(t.Context(), 0); err != nil || every != all || none != (Size{}) {
			t.Errorf("all commits together: %+v, not %+v, and none: %+v, %v", every, all, none, err)
		}
	}
}

func TestMostIsNoLessThanWhatIsWritten(t *testing.T) {
	d, write, total := measured(t)
	n, ids := 10, rand.New(rand.NewPCG(1, 1))
	many := func(records int) Write { // each has its place anywhere in the file
		var recs []map[string]any
		for range records {
			recs = append(recs, fixtureRecord(t, "requirement", 0, tid("req", ids.Int()), 1, nil))
		}
		n++
		w := change(n, recs...)
		for i := range w.Events {
			w.Events[i].ID = tid("evt", ids.Int())
		}
		return w
	}
	write("every kind", everyKind(t), 3)
	var listed Write
	for _, records := range []int{1, 10, 300, 1000, 1, 10, 300} {
		w := many(records)
		if write("many records", w, 0); records == 1000 {
			listed = w
		}
	}
	long := sample(t, "project", tid("prj", 7), 1)
	long["name"] = strings.Repeat("\u00e9\"", 600_000)
	write("a long record", change(1001, long), 0)
	body := bytes.Repeat([]byte("x"), 8<<20)
	stored := change(1002, evidence(t, tid("evd", 9), body, len(body)))
	stored.Bodies = [][]byte{body}
	write("a body", stored, 0)
	told := change(1005, report(t, 1, tid("rpt", 9), 2, body[1:]))
	told.Bodies = [][]byte{body[1:]}
	write("a report", told, 0)
	rejected := change(1003)
	rejected.Rejected = &Rejection{Reason: "STALE_REVISION", Detail: strings.Repeat("x", 2<<20), NextAction: "none"}
	write("a rejection", rejected, 0)
	proved := many(1)
	proved.Receipt = &Receipt{tid("upd", 1), 7, 1, []byte(`{"a":"` + strings.Repeat("\u20ac", 1<<20) + `"}`)}
	write("a receipt", proved, 0)
	audited := change(1006)
	audited.Audit = &Audit{1, strings.Repeat("a", 64), time.Now(), time.Now().Add(-time.Hour)}
	all := func() Size { s, _ := d.Wrote(t.Context(), 0); return s }
	before := all()
	write("an audit", audited, 0)
	with := all()
	write("no audit", change(1007), 0)
	if none := all(); with.New-before.New != none.New-with.New+2*1024 || with.Old-before.Old != none.Old-with.Old+partPages {
		t.Errorf("%+v, %+v with an audit, %+v without", before, with, none)
	}
	members := []any{}
	for _, r := range listed.Records {
		members = append(members, exact("requirement", r["id"].(string), 1))
	}
	write("a list", change(1004, fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 9), 1, map[string]any{"predecessor": nil, "members": members})), 1000)
	needs := func(revision int64, requirements []any) Write {
		return change(1010+int(revision), fixtureRecord(t, "work_item", 0, tid("wi", 1), revision, map[string]any{"project": named("project", tid("prj", 1)),
			"repository": named("repository", tid("repo", 1)), "delivery_baseline": exact("delivery_baseline", tid("dbl", 2), 1), "requirements": requirements}))
	}
	write("a Work Item", needs(2, members), 1000)
	write("one that needs less", needs(3, members[:1]), 0)
	total()
}

// A text that has columns and indexes of its own, and the other bodies, in a database that is small.
func TestMostCountsEveryCopyOfAText(t *testing.T) {
	d, write, total := measured(t)
	write("every kind", everyKind(t), 3)
	for i, l := range [][2]int{{1500, 200}, {100, 1200}, {1, 1 << 20}} { // a needed artifact's location is stored five times
		var files []any
		for range l[0] {
			files = append(files, map[string]any{"location": fmt.Sprintf("r2://%0*x", l[1], rand.Uint64()), "requirement": "REQUIRED", "digest": digest(body), "size": 1, "media_type": "a", "access": "a", "retention": "a"})
		}
		write("many locations", change(1020+i, fixtureRecord(t, "finding", 0, tid("fnd", 1020+i), 1, map[string]any{"evidence": files, "subject": exact("work_item", tid("wi", 1), 1),
			"producer/worker_attempt": named("worker_attempt", tid("att", 2)), "work_item": named("work_item", tid("wi", 2))})), 0)
	}
	for i, l := range []int{1200, 4 << 20} { // and a condition three times
		write("a long condition", change(1030+i, fixtureRecord(t, "attention_item", 0, tid("atn", 1030+i), 1, map[string]any{"condition": strings.Repeat("c", l)})), 0)
	}
	write("a binding", change(1040, binding(t, d, 1, nil)), 0)
	for i, l := range [][2]int{{10000, 200}, {200, 60}, {200, 120}, {400, 250}, {1000, 860}, {400, 880}, {1, 60}, {300, 1200}, {1, 1 << 20}} { // a name is stored once, anywhere in its table
		called := change(1050 + i)
		for range l[0] {
			called.Names = append(called.Names, Name{fmt.Sprintf("%016x%0*d", rand.Uint64(), l[1], 0), 1, digest(body), tid("pol", rand.Int())})
		}
		write("names", called, int64(l[0]))
	}
	message := bytes.Repeat([]byte("m"), 3<<20)
	bound := change(1041, accepted(t, d, 1, 1041, message, nil))
	bound.Bodies = [][]byte{message}
	write("its result", bound, 0)
	total()
}

// Every part of the estimate, one at a time. The test above says whether the numbers are enough.
func TestWhatEachPartOfARecordCounts(t *testing.T) {
	members := []any{exact("requirement", tid("req", 1), 1), exact("requirement", tid("req", 2), 1), exact("requirement", tid("req", 3), 1)}
	list := func(of []any) map[string]any {
		return fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 1), 1, map[string]any{"predecessor": nil, "members": of})
	}
	needs := sample(t, "project", tid("prj", 1), 1)
	needs["files"] = []any{map[string]any{"location": "r2://a", "requirement": "REQUIRED", "digest": "a", "size": 1}}
	long := func(text string) map[string]any {
		return fixtureRecord(t, "attention_item", 0, tid("atn", 1), 1, map[string]any{"condition": text})
	}
	for _, c := range []struct {
		name  string
		r     map[string]any
		extra int64
		parts int64 // each with its key
		size  Size  // beside twice the bytes
	}{
		{"a record", project(t, 1), 7, 0, Size{2 * (7 + 1024), 16 * 4096}},
		{"a list", list(members), 0, 1 + 3, Size{2 * (1024 + 4*30), 16*4096 + 6*4096 + 3*4096}}, // and one artifact, with four more copies of its location
		{"an artifact", needs, 0, 1, Size{2 * (1024 + 4*6), 16*4096 + 6*4096}},
		{"a text in a column", long(strings.Repeat("x", 900)), 0, 0, Size{2 * (1024 + 2*900), 16 * 4096}},
		{"a longer one", long(strings.Repeat("x", 901)), 0, 0, Size{2 * (1024 + 2*(901+2048)), 16 * 4096}},
		{"a body", evidence(t, tid("evd", 1), []byte("x"), 5000), 0, 1 + 3, Size{2 * (5000 + 1024 + 4*3*30), 16*4096 + 4*6*4096}}, // and three
		{"a result", change(1).result(nil), 0, 0, Size{2*1024 + 1<<18, 5 * 16 * 4096}},
	} {
		b, err := Canonical(c.r)
		if err != nil {
			t.Fatal(err)
		}
		c.size.New += 2 * (int64(len(b)) + 256*c.parts)
		if got, err := sized(b, c.extra); err != nil || got != c.size {
			t.Errorf("%s: %+v, not %+v, %v", c.name, got, c.size, err)
		}
	}
	w := change(1, project(t, 1), repository(t, 1))
	most, err := w.Most()
	want := Size{}
	for i, r := range append([]map[string]any{w.result(nil), w.Events[0].record(0), w.Events[1].record(1)}, w.Records...) {
		b, _ := Canonical(r)
		s, _ := sized(b, 1024)
		if want.add(s); i == 0 {
			want.New += 2 * 5 * 160 // two events, two records and the policy
		}
	}
	if err != nil || most != want {
		t.Errorf("a write: %+v, not %+v, %v", most, want, err)
	}
	w.Names = []Name{{strings.Repeat("n", 898), 1, "d", "i"}, {strings.Repeat("n", 899), 1, "d", "i"}}
	want.add(Size{2 * (900 + 901 + 2048 + 2*256), 2 * 4 * 4096})
	w.Receipt = &Receipt{Body: make([]byte, 100)}
	if most, err := w.Most(); err != nil || most != (Size{want.New + 2*1124, want.Old + 6*4096}) {
		t.Errorf("with names and a receipt: %+v, not beside %+v, %v", most, want, err)
	}
	w.Receipt, w.Audit = nil, &Audit{}
	if most, err := w.Most(); err != nil || most != (Size{want.New + 2*1024, want.Old + 6*4096}) {
		t.Errorf("with names and an audit: %+v, not beside %+v, %v", most, want, err)
	}
}
