package store

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
)

// binding is revision 1 of attempt n's binding, with set, about the stored Work Item 1. accepted is its revision 2, which
// adds message as the result that command cmd sent.
func binding(t *testing.T, d *DB, n int, set map[string]any) map[string]any {
	rec := fixtureRecord(t, "attempt_binding", 0, tid("atb", n), 1, map[string]any{"attempt": named("worker_attempt", tid("att", n)),
		"subject/digest": each(t, d, "content", "record_revision WHERE revision = 1 AND record_id = '"+tid("wi", 1)+"'")})
	maps.Copy(rec, set)
	return rec
}

func accepted(t *testing.T, d *DB, n, cmd int, message []byte, set map[string]any) map[string]any {
	rec := binding(t, d, n, set)
	rec["revision"] = int64(2)
	rec["result"] = map[string]any{"command": named("command_result", tid("cmd", cmd)), "digest": digest(message), "size": len(message)}
	return rec
}

func TestAnAttemptHasOneBindingAndOneResult(t *testing.T) {
	d, _ := opened(t)
	must(t, d, everyKind(t))
	message, columns := []byte("{ \"exact\":\tbytes }\n"), "id, revision, worker_attempt_id, ifnull(result_command_id, '-'), ifnull(result_digest, '-'), ifnull(result_size, '-')"
	none := map[string]any{}
	must(t, d, change(2, binding(t, d, 1, none)))
	if got := short(each(t, d, columns, "attempt_binding")); got != "atb1 1 att1 - - -" {
		t.Fatal(got)
	}
	state := func() string {
		return dump(t, d.read) + each(t, d, "digest", "artifact_blob") + each(t, d, columns, "attempt_binding")
	}
	with := func(w Write, bodies ...[]byte) Write { w.Bodies = bodies; return w }
	refuse := func(cases map[string]struct {
		w    Write
		want error
	}) {
		t.Helper()
		before := state()
		for name, c := range cases {
			if _, err := d.Write(ctx, c.w); err == nil || c.want != nil && !errors.Is(err, c.want) || c.want == nil && !strings.Contains(err.Error(), "jsonschema") && !strings.Contains(err.Error(), "UNIQUE") {
				t.Errorf("%s: %v", name, err)
			}
			if after := state(); after != before {
				t.Fatalf("%s left a trace", name)
			}
		}
	}
	bare := binding(t, d, 1, none)
	bare["revision"] = int64(2)
	about := func(id string, revision int, digest string) Write {
		return change(3, binding(t, d, 2, map[string]any{"subject": map[string]any{"kind": "work_item", "id": id, "revision": revision, "digest": digest}}))
	}
	stored := at(bare, "subject/digest").(string)
	second := binding(t, d, 2, map[string]any{})
	second["attempt"] = named("worker_attempt", tid("att", 1))
	silent := with(change(3, accepted(t, d, 1, 3, message, none)), message)
	silent.Events = change(3).Events
	cases := map[string]struct {
		w    Write
		want error
	}{
		"a second binding of one attempt": {change(3, second), nil},
		"revision 2 without a result":     {change(3, bare), nil},
		"a subject that isn't stored":     {about(tid("wi", 9), 1, stored), ErrReference},
		"a revision that isn't stored":    {about(tid("wi", 1), 9, stored), ErrReference},
		"another record's digest":         {about(tid("wi", 1), 1, each(t, d, "content", "record_revision WHERE record_id = '"+tid("wi", 2)+"'")), ErrReference},
		"no event":                        {silent, ErrUnnamed},
		"no message":                      {change(3, accepted(t, d, 1, 3, message, none)), ErrBody},
		"another message":                 {with(change(3, accepted(t, d, 1, 3, message, none)), []byte("other")), ErrBody},
		"another command":                 {with(change(3, accepted(t, d, 1, 9, message, none)), message), ErrReference},
	}
	for path, v := range map[string]any{"attempt": named("worker_attempt", tid("att", 2)), "run": tid("run", 9), "generation": 8, "role": "reviewer", "job": "review.pr/v1",
		"subject/id": tid("wi", 2), "subject/revision": 2, "subject/digest": digest(body), "manifests/prompt": digest(body), "manifests/tool": digest(body), "manifests/output": digest(body),
		"expires": "2027-01-01T00:00:00Z", "allowed": []any{"result"}, "secret_digest": digest(body)} {
		rec := accepted(t, d, 1, 3, message, map[string]any{})
		if m, name, inner := strings.Cut(path, "/"); inner {
			rec[m].(map[string]any)[name] = v
		} else {
			rec[path] = v
		}
		cases["another "+path] = struct {
			w    Write
			want error
		}{with(change(3, rec), message), ErrBound}
	}
	refuse(cases)
	must(t, d, with(change(3, accepted(t, d, 1, 3, message, none)), message))
	if got, want := short(each(t, d, columns, "attempt_binding")), fmt.Sprintf("atb1 2 att1 cmd3 %s %d", digest(message), len(message)); got != want {
		t.Fatalf("%s, want %s", got, want)
	}
	if got := each(t, d, "hex(bytes)", "artifact_blob WHERE digest = '"+digest(message)+"'"); got != fmt.Sprintf("%X", message) {
		t.Errorf("the message reads back as %s", got)
	}
	third := accepted(t, d, 1, 4, message, none)
	third["revision"] = int64(3)
	refuse(map[string]struct {
		w    Write
		want error
	}{"a third revision": {change(4, third), nil}, "a second result": {change(4, accepted(t, d, 1, 4, message, none)), ErrRevision}})
}
