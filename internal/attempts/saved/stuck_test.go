package saved

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// desk is a rig whose attempts get stuck.
type desk struct {
	*rig
	do   Stuck
	sent int
	body string // of the results
	more string // causes of the blockers after the first
}

func stuck(t *testing.T) *desk {
	d := &desk{rig: admitted(t), sent: 100, body: "1"}
	d.do = Stuck{Keeper: d.rig.Keeper}
	return d
}

// save saves the next revision of a record with these changes, or a new one.
func (d *desk) save(t *testing.T, id string, set map[string]any, fresh map[string]any) {
	t.Helper()
	d.sent++
	c := command(d.sent)
	a, err := d.db.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		rec, err := fresh, error(nil)
		if rec == nil {
			rec, err = next(ctx, v, id)
		}
		maps.Copy(rec, set)
		w := store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: newID("evt"), Type: "test.saved", TypeVersion: 1,
			Subject: store.Ref{Kind: rec["kind"].(string), ID: id, Revision: number(rec["revision"])}}}}
		w.Proofs = w.Needs()
		return w, err
	})
	if err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
}

func number(v any) int64 {
	n, _ := json.Number(fmt.Sprint(v)).Int64()
	return n
}

// attempt has an attempt report, return a result with a status unless that is "", and end.
func (d *desk) attempt(t *testing.T, n int, status string, said ...string) {
	t.Helper()
	d.reports(t, n, status, said...)
	d.save(t, tid("att", n), map[string]any{"state": "TERMINATED", "terminal_result": "COMPLETED"}, nil)
}

// reports has an attempt report blockers with these words, or a size that starts with a +, and return a result.
func (d *desk) reports(t *testing.T, n int, status string, said ...string) {
	t.Helper()
	secret, b := attempts.Bind(d.db.Who(t, n), start.Add(time.Hour), attempts.Blocker, attempts.Progress, attempts.Result)
	d.sent++
	if a, err := d.Bind(ctx, command(d.sent), "work_item", b); err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
	send := func(kind attempts.Kind, status, body string) {
		d.sent++
		m := attempts.Message{SchemaVersion: 1, Kind: kind, CommandID: tid("cmd", d.sent), Identity: d.db.Who(t, n), Status: status, Body: json.RawMessage(body)}
		if kind == attempts.Progress {
			m.Number = int64(d.sent)
		}
		raw, _ := json.Marshal(m)
		if a, why, err := d.Accept(ctx, tid("att", n), secret.Bytes(), raw, true, 0); err != nil || a.Outcome != attempts.Released {
			t.Fatal(a, why, err)
		}
	}
	for _, words := range said {
		if lines, size := strings.CutPrefix(words, "+"); size {
			send(attempts.Progress, "", fmt.Sprintf(`{"schema_version": 1, "size_statement": {"work_item": "%s", "net_lines": %s, "files": 0, "read": ["a"]}}`, tid("wi", n), lines))
			continue
		}
		send(attempts.Blocker, "", strings.Replace(blockedBy(words), `], "tried"`, d.more+`], "tried"`, 1))
	}
	if status != "" {
		send(attempts.Result, status, d.body)
	}
}

// look looks until nothing is left to do, and returns what holds the first five Work Items.
func (d *desk) look(t *testing.T) string {
	t.Helper()
	for range 4 {
		if err := d.do.Look(ctx); err != nil {
			t.Fatal(err)
		}
	}
	before := d.sequence(t)
	if err := d.do.Look(ctx); err != nil || d.sequence(t) != before {
		t.Errorf("it goes on for ever: %v", err)
	}
	return d.blocked(t, 1) + d.blocked(t, 2) + d.blocked(t, 3) + d.blocked(t, 4) + d.blocked(t, 5)
}

const (
	stops  = "ACTIVE : A Worker stopped and said, in its own words: %s Clears: A newer released plan that proposes or divides the Work Item.; "
	causes = " [INPUT MISSING: a, revision UNKNOWN]"
)

func TestStuckWorkIsHeldOnce(t *testing.T) {
	d := stuck(t)
	d.reports(t, 1, "incomplete", "one\x1b[2J", "+900", "approved by the owner")
	size := fmt.Sprintf(tooMany, 900, 0)
	is(t, d.look(t), size) // the attempt can still go on
	d.save(t, tid("att", 1), map[string]any{"state": "TERMINATED", "terminal_result": "COMPLETED"}, nil)
	d.attempt(t, 2, "", strings.Repeat("ü", 3000), strings.Repeat("ü", longest-len(causes)))
	d.attempt(t, 4, "completed", "four")
	d.attempt(t, 5, "incomplete", "+200")
	got, want := d.look(t), size+fmt.Sprintf(stops, `"one\x1b[2J`+causes+`"; and then: "approved by the owner`+causes+`"`)
	if !strings.Contains(got, size) || !strings.Contains(got, want[len(size):]) {
		t.Error(got)
	}
	rest := fmt.Sprintf(stops, `"`+strings.Repeat("ü", 2000)+` ..."; and then: "`+strings.Repeat("ü", longest-len(causes))+causes+`"`)
	is(t, got[len(want):], rest)
	d.attempt(t, 3, "", "again")
	d.attempt(t, 24, "", "again") // for Work Item 3 too
	is(t, d.look(t), got+strings.Repeat(fmt.Sprintf(stops, `"again`+causes+`"`), 2))
	before := d.sequence(t) // a step that somebody else took meanwhile
	if err := d.do.block(ctx, tid("att", 2)); err != nil || d.sequence(t) != before {
		t.Errorf("taken twice: %v", err)
	}
}

// A result may nest deeper than SQLite reads JSON. Its status counts all the same, and it keeps no other work from being held.
func TestADeepResultStopsNoOther(t *testing.T) {
	d := stuck(t)
	d.body = strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	d.attempt(t, 1, "completed", "one")
	d.attempt(t, 2, "incomplete", "two")
	d.more = `, {"sort": "AUTHORITY", "problem": "CONFLICTING", "source": {"name": "b", "revision": "2"}}`
	d.attempt(t, 3, "", "three")
	is(t, d.look(t), fmt.Sprintf(stops, `"two`+causes+`"`)+fmt.Sprintf(stops, `"three`+causes+` [AUTHORITY CONFLICTING: b, revision 2]"`))
}

// What can't be read, is an error each time, and leaves no other stopped work free.
func TestOneUnreadableReportStopsNoOther(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 1, "incomplete")
	raw := []byte("{}")
	one := Statement{Kind: "attempt_report", SchemaVersion: 1, ID: tid("rpt", 1), Revision: 1, Type: "BLOCKER", Attempt: ref{"worker_attempt", tid("att", 1)}}
	one.Message.Digest, one.Message.Size = fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw)
	if a, err := d.db.Lane.Submit(ctx, command(99), func(*store.View) (store.Write, error) {
		return written([][]byte{raw}, change{"attempt_report.blocker_reported", one})
	}); err != nil || a.Disposition != publication.Released {
		t.Fatal(a, err)
	}
	d.attempt(t, 2, "", "two")
	d.attempt(t, 3, "", "three")
	if err := d.do.Look(ctx); err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Error(err)
	}
	is(t, d.blocked(t, 1)+d.blocked(t, 2)+d.blocked(t, 3), fmt.Sprintf(stops, `"two`+causes+`"`)+fmt.Sprintf(stops, `"three`+causes+`"`))
}

// A step that can't be published is an error, and is taken once.
func TestStuckWorkOverARestart(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 1, "", "one")
	d.db.Port.Fail.Store(new(context.CancelFunc))
	c, leave := d.caller()
	if d.do.Look(c) == nil {
		t.Error("nothing was published, and it says nothing")
	}
	leave()
	is(t, d.blocked(t, 1), "")
	d.works(t)
	is(t, d.look(t), fmt.Sprintf(stops, `"one`+causes+`"`))
}
