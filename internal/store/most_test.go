package store

import (
	"bytes"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
)

// What a commit adds to the write-ahead log is what it writes to the database file, page by page.
func TestMostIsNoLessThanWhatIsWritten(t *testing.T) {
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
	n, last, ids := 10, int64(0), rand.New(rand.NewPCG(1, 1))
	write := func(name string, w Write, members int64) {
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
		if least := after.New + min(after.Old, pages); least < wrote || after.New < grew || says > 6*wrote+1<<20+members*memberPages {
			t.Errorf("%s: wrote %d, %d of it new, and was said to write %d before and %d after, %d new", name, wrote, grew, says, least, after.New)
		}
	}
	many := func(records int) Write { // each has its place anywhere in the file
		var all []map[string]any
		for range records {
			all = append(all, fixtureRecord(t, "requirement", 0, tid("req", ids.Int()), 1, nil))
		}
		n++
		w := change(n, all...)
		for i := range w.Events {
			w.Events[i].ID = tid("evt", ids.Int())
		}
		return w
	}
	write("every kind", everyKind(t), 3)
	for range 3 {
		for _, records := range []int{1, 10, 300, 2000} {
			write("many records", many(records), 0)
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
	proved.Receipt = &Receipt{tid("upd", 1), 7, 1, []byte(`{"a":"` + strings.Repeat("x", 3<<20) + `"}`)}
	write("a receipt", proved, 0)
	listed, members := many(1000), []any{}
	for _, r := range listed.Records {
		members = append(members, exact("requirement", r["id"].(string), 1))
	}
	write("the listed", listed, 0)
	write("a list", change(1004, fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 9), 1, map[string]any{"predecessor": nil, "members": members})), 1000)
	one, _ := d.Wrote(t.Context(), last-1)
	before, _ := d.Wrote(t.Context(), last-2)
	if of, _ := d.Wrote(t.Context(), last); of != (Size{}) || before.New < one.New+1000*4096/2 || before.Old < one.Old+1000*recordPages {
		t.Errorf("nothing is %+v, one %+v, two %+v", of, one, before)
	}
	needs := func(revision int64, requirements []any) Write {
		return change(1010+int(revision), fixtureRecord(t, "work_item", 0, tid("wi", 1), revision, map[string]any{"project": named("project", tid("prj", 1)),
			"repository": named("repository", tid("repo", 1)), "delivery_baseline": exact("delivery_baseline", tid("dbl", 2), 1), "requirements": requirements}))
	}
	write("a Work Item", needs(2, members), 1000)
	write("one that needs less", needs(3, members[:1]), 0)
}

// Every part of the estimate, one at a time. The test above says whether the numbers are enough.
func TestWhatEachPartOfARecordCounts(t *testing.T) {
	members := []any{exact("requirement", tid("req", 1), 1), exact("requirement", tid("req", 2), 1), exact("requirement", tid("req", 3), 1)}
	list := func(of []any) map[string]any {
		return fixtureRecord(t, "delivery_baseline", 0, tid("dbl", 1), 1, map[string]any{"predecessor": nil, "members": of})
	}
	needs := sample(t, "project", tid("prj", 1), 1)
	needs["files"] = []any{map[string]any{"location": "r2://a", "requirement": "REQUIRED", "digest": "a", "size": 1}}
	for _, c := range []struct {
		name  string
		r     map[string]any
		extra int64
		parts int64 // each with its key
		size  Size  // beside twice the bytes
	}{
		{"a record", project(t, 1), 7, 0, Size{2 * (7 + 1024), 16 * 4096}},
		{"a list", list(members), 0, 1 + 3, Size{2 * 1024, 16*4096 + 6*4096 + 3*4096}}, // and one artifact,
		{"an artifact", needs, 0, 1, Size{2 * 1024, 16*4096 + 6*4096}},
		{"a body", evidence(t, tid("evd", 1), []byte("x"), 5000), 0, 1 + 3, Size{2 * (5000 + 1024), 16*4096 + 4*6*4096}}, // and three,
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
			want.New += 2 * 4 * 160 // two events and two records
		}
	}
	if err != nil || most != want {
		t.Errorf("a write: %+v, not %+v, %v", most, want, err)
	}
	w.Receipt = &Receipt{Body: make([]byte, 100)}
	if most, err := w.Most(); err != nil || most != (Size{want.New + 2*1124, want.Old + 6*4096}) {
		t.Errorf("with a receipt: %+v, not beside %+v, %v", most, want, err)
	}
}
