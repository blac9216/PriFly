package saved

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// desk is a rig whose stuck work reaches the owner. released is what the owner released, by Work Item.
type desk struct {
	*rig
	do       Stuck
	released map[string]int64
	sent     int
	body     string // of the results
	more     string // causes of the blockers after the first
}

func stuck(t *testing.T) *desk {
	types := Types()
	maps.Copy(types, attention.Types())
	return deskOn(attempttest.Admitted(t, types))
}

func deskOn(db *attempttest.DB) *desk {
	d := &desk{rig: on(db), released: map[string]int64{}, sent: 100, body: "1"}
	d.do = Stuck{Keeper: d.rig.Keeper, Desk: &attention.Desk{Lane: db.Lane, Now: d.rig.Now},
		Released: func(_ context.Context, _ *store.View, item string) (int64, error) { return d.released[item], nil }}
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
	of := tid("wi", n)
	if n == 24 { // it works on Work Item 3
		of = tid("wi", 3)
	}
	for _, words := range said {
		if lines, size := strings.CutPrefix(words, "+"); size {
			send(attempts.Progress, "", fmt.Sprintf(`{"schema_version": 1, "size_statement": {"work_item": "%s", "net_lines": %s, "files": 0, "read": ["a"]}}`, of, lines))
			continue
		}
		send(attempts.Blocker, "", strings.Replace(blockedBy(words), `], "tried"`, d.more+`], "tried"`, 1))
	}
	if status != "" {
		send(attempts.Result, status, d.body)
	}
}

// look looks until nothing is left to do, and returns what the owner has.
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
	return d.owner(t)
}

func (d *desk) owner(t *testing.T) string {
	t.Helper()
	var out []string
	if err := d.db.Published.Read(func(v *store.View) error {
		items, err := v.List(ctx, "attention_item", "", "", 100)
		for _, raw := range items {
			var i attention.Item
			err = errors.Join(err, json.Unmarshal(raw, &i))
			on := i.Scope[0].ID[len(i.Scope[0].ID)-2:]
			if i.Scope[0].Revision > 0 {
				on += fmt.Sprint(" at ", i.Scope[0].Revision)
			}
			out = append(out, fmt.Sprintf("%s %s: %s", i.State, on, i.Parts["what_happened"].Facts))
			if e := i.Parts["what_happened"].Evidence; len(e) != 1 || e[0].Kind+"/"+e[0].ID != i.Condition || e[0].Kind == "worker_attempt" && e[0].Revision == 1 { // it has ended since
				t.Errorf("%s rests on %v", i.Condition, e)
			} else if _, bad := v.Revision(ctx, store.Ref{ID: e[0].ID, Revision: e[0].Revision}); bad != nil {
				err = errors.Join(err, fmt.Errorf("%v: %w", e, bad))
			}
			if i.State == "CLOSED" {
				out[len(out)-1] = fmt.Sprintf("CLOSED %s: %s", on, i.Closed.Reason)
			} else if got := strings.Join(i.Missing(), " "); got != "needed background why_it_matters options cost" {
				t.Errorf("missing: %s", got)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

const (
	stops  = `OPEN %s: This work has stopped. A Worker stopped and said, in its own words: %s` + "\nWhat lets it go on: %s"
	causes = " [INPUT MISSING: a, revision UNKNOWN]"
	newer  = "A newer released plan that proposes or divides the Work Item."
)

func TestStuckWorkReachesTheOwnerOnce(t *testing.T) {
	d := stuck(t)
	d.reports(t, 1, "incomplete", "one\x1b[2J", "+900", "approved by the owner")
	size := "OPEN 01: " + tooBig
	is(t, d.look(t)+"\n", size) // the attempt can still go on
	d.save(t, tid("att", 1), map[string]any{"state": "TERMINATED", "terminal_result": "COMPLETED"}, nil)
	d.attempt(t, 2, "", strings.Repeat("ü", 3000), strings.Repeat("ü", longest-len(causes)))
	d.attempt(t, 3, "incomplete", "three")
	d.attempt(t, 4, "completed", "four")
	d.attempt(t, 5, "incomplete", "+200")
	other := attempttest.Fixture(t, "work_item_blocker", 0, tid("blk", 1), map[string]any{"work_item": attempttest.At("work_item", "wi", 6), "cause": map[string]any{"kind": "requirement", "id": tid("req", 1), "revision": 1}})
	d.save(t, tid("blk", 1), nil, other) // whoever opened it asks about it, if anybody has to
	three := fmt.Sprintf(stops, "03", `"three`+causes+`"`, newer)
	want := fmt.Sprintf(stops, "01", `"one\x1b[2J`+causes+`"; and then: "approved by the owner`+causes+`"`, newer) + "\n" + size +
		fmt.Sprintf(stops, "02", `"`+strings.Repeat("ü", 2000)+` ..."; and then: "`+strings.Repeat("ü", longest-len(causes))+causes+`"`, newer) + "\n" + three
	is(t, d.look(t), want)
	d.attempt(t, 24, "", "again") // for Work Item 3 too
	is(t, d.look(t), strings.Replace(want, three, fmt.Sprintf(stops, "03", `"again`+causes+`"`, newer)+"\n"+three, 1))
	is(t, d.blocked(t, 4)+d.blocked(t, 5), "")
	is(t, d.blocked(t, 2)[:80], `ACTIVE : A Worker stopped and said, in its own words: "`+strings.Repeat("ü", 12)+"\xc3")
}

// A result may nest deeper than SQLite reads JSON. Its status counts all the same, and it keeps no other work from the owner.
func TestADeepResultStopsNoOther(t *testing.T) {
	d := stuck(t)
	d.body = strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	d.attempt(t, 1, "completed", "one")
	d.attempt(t, 2, "incomplete", "two")
	d.more = `, {"sort": "AUTHORITY", "problem": "CONFLICTING", "source": {"name": "b", "revision": "2"}}`
	d.attempt(t, 3, "", "three")
	is(t, d.look(t), fmt.Sprintf(stops, "02", `"two`+causes+`"`, newer)+"\n"+fmt.Sprintf(stops, "03", `"three`+causes+` [AUTHORITY CONFLICTING: b, revision 2]"`, newer))
}

// A size over the limit is asked about as #555 saves it, and only what the owner releases later ends a question.
func TestANewerPlanEndsTheQuestion(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 2, "", "two")
	d.attempt(t, 1, "", "+900")
	both := d.look(t)
	is(t, both, "OPEN 01: "+tooBig+fmt.Sprintf(stops, "02", `"two`+causes+`"`, newer))
	for _, piece := range []int{3, 4} {
		d.save(t, tid("wi", piece), map[string]any{"divided_from": attempttest.At("work_item", "wi", 2), "schema_version": 2}, nil)
	}
	d.released = map[string]int64{tid("wi", 1): 2, tid("wi", 3): 2, tid("wi", 5): d.sequence(t) + 9} // before the blockers, and another item's
	is(t, d.look(t), both)
	var size blocker
	if err := d.db.Published.Read(func(v *store.View) error {
		raw, err := v.Blockers(ctx, tid("wi", 1))
		return whole(raw[0], err, &size)
	}); err != nil {
		t.Fatal(err)
	}
	d.released[tid("wi", 1)], d.released[tid("wi", 3)] = d.sequence(t)+9, d.sequence(t)+9
	is(t, d.look(t), "CLOSED 01: It no longer stops the work.\nCLOSED 02: A newer released plan divides this work.")
	before := d.sequence(t) // a step that somebody else took meanwhile
	if err := errors.Join(d.do.block(ctx, tid("att", 2)), d.do.unblock(ctx, size.ID)); err != nil || d.sequence(t) != before {
		t.Errorf("taken twice: %v", err)
	}
	is(t, d.blocked(t, 1), "")
	is(t, d.blocked(t, 2), `ACTIVE : A Worker stopped and said, in its own words: "two`+causes+`" Clears: `+newer+"; ")
}

// A newer plan that proposes a too large item again ends the question. Its limit isn't the item's, so the next attempt's size is asked about anew.
func TestAPlanWithTheSameItemAsksAgain(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 3, "", "+900")
	open := "OPEN 03: " + tooBig[:len(tooBig)-1]
	is(t, d.look(t), open)
	d.save(t, tid("dbl", 2), map[string]any{"id": tid("dbl", 2), "revision": 1, "thresholds": []any{}}, d.last(t, tid("dbl", 1)))
	d.released[tid("wi", 3)] = d.sequence(t)
	is(t, d.look(t), "CLOSED 03: It no longer stops the work.")
	d.attempt(t, 24, "", "+900")
	is(t, d.look(t), "CLOSED 03: It no longer stops the work.\n"+open)
	d.attempt(t, 4, "", "four") // what a Worker said isn't raised again after its blocker was cleared
	d.look(t)
	d.released[tid("wi", 4)] = d.sequence(t) + 9
	is(t, d.look(t), "CLOSED 03: It no longer stops the work.\nCLOSED 04: It no longer stops the work.\n"+open)
	is(t, d.blocked(t, 4), "")
}

// Work that a newer plan divided, or that was cancelled, before anybody looked is no question for the owner.
func TestDividedWorkIsNotAskedAbout(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 5, "", "five")
	d.save(t, tid("wi", 5), map[string]any{"state": "CANCELLED"}, nil)
	d.attempt(t, 2, "", "two")
	d.attempt(t, 1, "", "+900")
	d.save(t, tid("wi", 3), map[string]any{"divided_from": attempttest.At("work_item", "wi", 1), "schema_version": 2}, nil)
	d.released[tid("wi", 3)] = d.sequence(t) + 9
	is(t, d.look(t), fmt.Sprintf(stops, "02", `"two`+causes+`"`, newer))
	d.save(t, tid("wi", 2), map[string]any{"state": "CANCELLED"}, nil)
	is(t, d.look(t), "CLOSED 02: It no longer stops the work.")
}

// What can't be read, a report or the plans of a Work Item, is an error each time, and keeps no stopped work from the owner.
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
	d.do.Released = func(context.Context, *store.View, string) (int64, error) { return 0, errors.New("no plans") }
	for n := range 3 {
		if err := d.do.Look(ctx); err == nil || !strings.Contains(err.Error(), "can't be read") || strings.Contains(err.Error(), "no plans") != (n > 0) {
			t.Error(err)
		}
	}
	is(t, d.owner(t), fmt.Sprintf(stops, "02", `"two`+causes+`"`, newer)+"\n"+fmt.Sprintf(stops, "03", `"three`+causes+`"`, newer))
}

const tooBig = "This work has stopped. The change size limit is 300 net lines and 15 files, and an attempt expects 900 net lines in 0 files.\n" +
	"What lets it go on: A newer released plan that divides the Work Item. A higher limit in it counts for the pieces, not for this item.\n"

// last is a record as its next revision would begin.
func (d *desk) last(t *testing.T, id string) (rec map[string]any) {
	t.Helper()
	if err := d.db.Published.Read(func(v *store.View) (err error) { rec, err = next(ctx, v, id); return err }); err != nil {
		t.Fatal(err)
	}
	return rec
}

// on makes attempt n work on another record than a Work Item.
func (d *desk) on(t *testing.T, n int, kind, id string, revision int64) {
	t.Helper()
	rec := d.last(t, tid("att", 25))
	rec["state"], rec["revision"] = "ADMITTED", 1
	delete(rec, "terminal_result")
	d.save(t, tid("att", n), map[string]any{"id": tid("att", n), "subject": map[string]any{"kind": kind, "id": id, "revision": revision}}, rec)
}

func TestAnAttemptWithoutAWorkItem(t *testing.T) {
	d := stuck(t)
	d.save(t, tid("plr", 1), nil, nil)
	d.on(t, 30, "planning_record", tid("plr", 1), 2)
	d.save(t, tid("plr", 2), map[string]any{"id": tid("plr", 2), "revision": 1}, d.last(t, tid("plr", 1)))
	d.save(t, tid("plr", 2), nil, nil)
	d.on(t, 31, "planning_record", tid("plr", 2), 2)
	d.on(t, 33, "planning_record", tid("plr", 1), 1)
	d.attempt(t, 30, "incomplete", "thirty")
	open := fmt.Sprintf(stops, "01 at 2", `"thirty`+causes+`"`, "A later attempt on the same subject that completes its work.")
	is(t, d.look(t), open)
	d.attempt(t, 31, "completed") // another subject
	d.attempt(t, 33, "completed") // an older revision
	is(t, d.look(t), open)
	d.save(t, tid("plr", 1), nil, nil)
	d.on(t, 32, "planning_record", tid("plr", 1), 3)
	d.on(t, 34, "planning_record", tid("plr", 1), 3)
	d.on(t, 35, "planning_record", tid("plr", 1), 3)
	d.attempt(t, 35, "incomplete")
	d.body = strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	d.reports(t, 32, "completed")
	is(t, d.look(t), open)
	d.save(t, tid("att", 32), map[string]any{"state": "TERMINATED", "terminal_result": "COMPLETED"}, nil)
	d.attempt(t, 34, "completed")
	is(t, d.look(t), "CLOSED 01 at 2: It no longer stops the work.")
}

// Each step may be the last one before a restart, and one that can't be published is taken once.
func TestStuckWorkOverARestart(t *testing.T) {
	d := stuck(t)
	d.attempt(t, 1, "", "one")
	want := fmt.Sprintf(stops, "01", `"one`+causes+`"`, newer)
	for range 2 {
		leave := context.CancelFunc(nil)
		var c context.Context
		d.db.Port.Fail.Store(new(context.CancelFunc))
		if c, leave = d.caller(); d.do.Look(c) == nil {
			t.Error("nothing was published, and it says nothing")
		}
		leave()
		is(t, d.owner(t), "")
		d.works(t)
	}
	is(t, d.look(t), want)
	d.released[tid("wi", 1)] = d.sequence(t) + 9
	is(t, d.look(t), "CLOSED 01: It no longer stops the work.")
}
