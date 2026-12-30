package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// kept is what the database keeps about external artifacts: every one it knows, and every pin.
func kept(t *testing.T, d *DB) string {
	t.Helper()
	return each(t, d, "location, substr(digest, 1, 1), size, application_sequence", "artifact") + "|" + each(t, d, "record_id, revision, location", "artifact_pin")
}

// A record needs its artifacts to be stored first (D3 C3 step 1), and what one revision needs stays.
func TestARecordNeedsProvedArtifacts(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	place := func(c string) string { return "r2:artifacts/" + c }
	ref := func(c, requirement string) map[string]any {
		return map[string]any{"digest": strings.Repeat(c, 64), "size": 5, "media_type": "text/plain", "location": place(c), "access": "a", "requirement": requirement, "retention": "r"}
	}
	with := func(ref map[string]any, name string, v any) map[string]any { ref[name] = v; return ref }
	finding := func(n int, revision int64, refs ...any) map[string]any { // the artifacts are in a list
		return fixtureRecord(t, "finding", 0, tid("fnd", n), revision, map[string]any{"subject": exact("work_item", tid("wi", 1), 1),
			"producer/worker_attempt": named("worker_attempt", tid("att", 2)), "work_item": named("work_item", tid("wi", 2)), "evidence": refs})
	}
	b := Artifact{strings.Repeat("b", 64), place("b"), 5}
	other := func(f func(*Artifact)) Artifact { o := b; f(&o); return o }
	proofs := func(w Write, p ...Artifact) Write { w.Proofs = p; return w }
	one := change(2, finding(11, 1, ref("c", "REQUIRED"), ref("b", "REQUIRED"), ref("a", "OPTIONAL")), finding(12, 1, ref("c", "REQUIRED"), with(ref("d", "REQUIRED"), "location", blobs+digest(body))))
	if got := one.Needs(); !slices.Equal(got, []Artifact{b, {strings.Repeat("c", 64), place("c"), 5}}) {
		t.Fatalf("it needs %v", got)
	}
	held := func(size int, d string) map[string]any {
		return with(with(with(ref("b", "REQUIRED"), "location", blobs+digest(body)), "size", size), "digest", d)
	}
	before := kept(t, d) + dump(t, d.read)
	need := func(refs ...any) Write { return change(2, finding(11, 1, refs...)) }
	for name, c := range map[string]struct {
		w    Write
		want error
	}{
		"no proof":                     {proofs(need(ref("b", "REQUIRED"))), ErrUnproved},
		"a proof of other bytes":       {proofs(need(ref("b", "REQUIRED")), other(func(a *Artifact) { a.Digest = strings.Repeat("c", 64) })), ErrUnproved},
		"a proof of another size":      {proofs(need(ref("b", "REQUIRED")), other(func(a *Artifact) { a.Size = 6 })), ErrUnproved},
		"a proof of another place":     {proofs(need(ref("b", "REQUIRED")), other(func(a *Artifact) { a.Location = place("c") })), ErrUnproved},
		"a second one unproved":        {proofs(need(ref("b", "REQUIRED"), ref("c", "REQUIRED")), b), ErrUnproved},
		"one unproved in a second one": {proofs(change(2, finding(11, 1, ref("b", "REQUIRED")), finding(12, 1, ref("c", "REQUIRED"))), b), ErrUnproved},
		"two at one place":             {need(ref("b", "REQUIRED"), with(ref("c", "REQUIRED"), "location", place("b"))), ErrUnproved},
		"two sizes at one place":       {need(ref("b", "REQUIRED"), with(ref("b", "REQUIRED"), "size", 6)), ErrUnproved},
		"a proof that nothing needs":   {proofs(change(2, project(t, 2)), b), ErrUnproved},
		"a proof of an optional one":   {proofs(need(ref("b", "OPTIONAL")), b), ErrUnproved},
		"a proof too many":             {proofs(need(ref("b", "REQUIRED")), b, other(func(a *Artifact) { a.Location = place("d") })), ErrUnproved},
		"no such body in the database": {need(with(ref("b", "REQUIRED"), "location", blobs+strings.Repeat("b", 64))), ErrBody},
		"a body of another size":       {need(held(len(body)+1, digest(body))), ErrBody},
		"a body under another digest":  {need(with(held(len(body), digest(body)), "location", blobs+strings.Repeat("b", 64))), ErrBody},
	} {
		if _, err := d.Write(ctx, c.w); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if after := kept(t, d) + dump(t, d.read); after != before {
			t.Fatalf("%s left a trace:\n%s", name, after)
		}
	}

	old := strings.Split(kept(t, d), "|")
	must(t, d, need(ref("b", "REQUIRED"), ref("c", "OPTIONAL"), held(len(body), digest(body)), with(ref("c", "OPTIONAL"), "location", blobs+"none")))
	must(t, d, proofs(change(3, finding(12, 1, ref("b", "REQUIRED"), with(ref("b", "REQUIRED"), "access", "another")), finding(11, 2, ref("c", "OPTIONAL"))))) // proved before
	must(t, d, change(4, finding(11, 3, ref("b", "REQUIRED"))))                                                                                                // proved again
	file := []byte("a new file")
	brought := change(6, finding(14, 1, with(with(with(ref("b", "REQUIRED"), "digest", digest(file)), "size", len(file)), "location", blobs+digest(file))))
	brought.Bodies = [][]byte{file}
	must(t, d, brought) // it names its body, which comes with it
	now := strings.Split(kept(t, d), "|")
	if want := old[0] + "\n" + place("b") + " b 5 2"; now[0] != want {
		t.Errorf("the artifacts are\n%s\nnot\n%s", now[0], want)
	}
	want := append(strings.Split(old[1], "\n"), tid("fnd", 11)+" 1 "+place("b"), tid("fnd", 11)+" 3 "+place("b"), tid("fnd", 12)+" 1 "+place("b"))
	slices.Sort(want)
	if pins := strings.Split(now[1], "\n"); !slices.Equal(pins, want) {
		t.Errorf("the pins are %q, not %q", pins, want)
	}
	for name, r := range map[string]map[string]any{"digest": with(ref("c", "REQUIRED"), "location", place("b")), "size": with(ref("b", "REQUIRED"), "size", 6)} {
		if _, err := d.Write(ctx, change(5, finding(13, 1, r))); !errors.Is(err, ErrUnproved) {
			t.Errorf("another %s at a known place, with a proof: %v", name, err)
		}
	}
}
