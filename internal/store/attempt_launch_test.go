package store

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A launch at any step that there was before the two last ones is kept.
func TestTheEndsMigrationKeepsEveryLaunch(t *testing.T) {
	l := lineage(t)
	last := slices.IndexFunc(l, func(m Migration) bool { return strings.HasSuffix(m.ID, "_attempt-end") })
	for step := range launchSteps {
		db := openDB(t)
		row := func() (s string) {
			db.QueryRow("SELECT concat_ws(' ', id, revision, worker_attempt_id, step, user, container) FROM attempt_launch").Scan(&s)
			return s
		}
		_, err := ApplyDisposable(ctx, db, l[:last], "v-test", fixedNow)
		data := baseData()
		i := strings.Index(data, "INSERT INTO publication_audit") // a later table
		data = data[:i] + data[i+strings.Index(data[i:], "\n"):]
		if step != "CLAIMED" {
			data += revision(id("lch", 1), 2, 1) + "UPDATE attempt_launch SET revision = 2, step = '" + step + "', container = " + map[bool]string{true: "NULL", false: "'c'"}[step == "CREATE_ARMED"] + ";"
		}
		saved := commit(db, data)
		before := row()
		_, err2 := ApplyDisposable(ctx, db, l, "v-test", fixedNow)
		if late := step == "RETIRED" || step == "RELEASED"; errors.Join(err, err2) != nil || (saved == nil) == late || row() != before || !late && !strings.Contains(before, step) {
			t.Errorf("%s: %v, %q became %q", step, errors.Join(err, saved, err2), before, row())
		}
	}
}

// wayTo is one allowed way to a step.
func wayTo(step string) []string {
	way := []string{"CLAIMED", "CREATE_ARMED", "CREATE_OBSERVED", "START_ARMED"}
	switch i := slices.Index(way, step); {
	case i >= 0:
		return way[:i+1]
	case strings.HasPrefix(step, "PANE"):
		way = append(way, "SEEN_RUNNING")
	case step == "RELEASED":
		way = append(way, "RETIRED")
	}
	return append(way, step)
}

// followed is the table in schemas.md: what each step may follow.
var followed = map[string]string{
	"CREATE_ARMED": "CLAIMED", "CREATE_OBSERVED": "CREATE_ARMED", "START_ARMED": "CREATE_OBSERVED", "LAUNCH_UNKNOWN": "START_ARMED",
	"SEEN_RUNNING": "START_ARMED LAUNCH_UNKNOWN", "PANE_KNOWN": "SEEN_RUNNING", "PANE_LOST": "SEEN_RUNNING PANE_KNOWN",
	"ENDED":   "START_ARMED LAUNCH_UNKNOWN SEEN_RUNNING PANE_KNOWN PANE_LOST",
	"RETIRED": "CLAIMED CREATE_OBSERVED START_ARMED LAUNCH_UNKNOWN SEEN_RUNNING PANE_KNOWN PANE_LOST ENDED", "RELEASED": "RETIRED",
}

// next is the launch rec with one more step, and what that step has to say if nothing has yet.
func next(t *testing.T, rec map[string]any, step string) map[string]any {
	t.Helper()
	whole := fixtureNumber(t, "attempt_launch", 0)
	out := maps.Clone(rec)
	if out == nil {
		out = fixtureRecord(t, "attempt_launch", 1, tid("lch", 1), 0, map[string]any{"attempt": named("worker_attempt", tid("att", 1))})
	}
	for _, name := range map[string][]string{"CREATE_ARMED": {"create"}, "CREATE_OBSERVED": {"container"}, "LAUNCH_UNKNOWN": {"unknown"},
		"SEEN_RUNNING": {"started"}, "PANE_KNOWN": {"pane"}, "PANE_LOST": {"pane_lost"}, "ENDED": {"started", "exit"}}[step] {
		if out[name] == nil {
			out[name] = whole[name]
		}
	}
	out["revision"], out["step"] = out["revision"].(int64)+1, step
	return out
}

// launched is a database whose attempt was launched as far as step.
func launched(t *testing.T, step string) (*DB, map[string]any) {
	t.Helper()
	d, _ := opened(t)
	must(t, d, everyKind(t))
	var rec map[string]any
	for i, s := range wayTo(step) {
		rec = next(t, rec, s)
		must(t, d, change(i+2, rec))
	}
	return d, rec
}

func TestStepsFollowEachOtherOnce(t *testing.T) {
	saved := 0
	for from := range launchSteps {
		d, rec := launched(t, from)
		before := dump(t, d.read)
		var open []string
		for to := range launchSteps {
			if slices.Contains(strings.Fields(followed[to]), from) {
				open = append(open, to)
				continue
			}
			if _, err := d.Write(ctx, change(20, next(t, rec, to))); !errors.Is(err, ErrStep) && !strings.Contains(err.Error(), "jsonschema") {
				t.Errorf("%s after %s: %v", to, from, err)
			}
		}
		if after := dump(t, d.read); after != before {
			t.Errorf("a step after %s left a trace", from)
		}
		for i, to := range open {
			if i > 0 {
				d, rec = launched(t, from)
			}
			must(t, d, change(20, next(t, rec, to)))
			saved++
		}
	}
	if saved != 23 {
		t.Errorf("%d pairs were saved, want 23", saved)
	}
}

// A later step changes nothing that an earlier one said, and says nothing that isn't its own.
func TestAStepOnlyAddsItsOwn(t *testing.T) {
	other := map[string]any{"attempt": named("worker_attempt", tid("att", 2)), "generation": 8, "user": 20002, "container": strings.Repeat("3", 64),
		"create":  map[string]any{"name": "another", "labels": []any{"a=b"}, "settings": strings.Repeat("1", 64)},
		"unknown": "why", "started": "2026-12-28T11:00:00Z", "pane": "NONE", "pane_lost": "ENDED", "exit": "GONE", "keeps": []any{"a folder"}}
	own := map[string]string{"CREATE_ARMED": "create keeps", "CREATE_OBSERVED": "container", "LAUNCH_UNKNOWN": "unknown", "SEEN_RUNNING": "started pane",
		"PANE_KNOWN": "pane", "PANE_LOST": "pane_lost", "ENDED": "exit started"}
	for step, after := range followed {
		for _, from := range strings.Fields(after) { // a member that one of them has said is missing after another
			d, rec := launched(t, from)
			for name, v := range other {
				if slices.Contains(strings.Fields(own[step]), name) && rec[name] == nil {
					continue
				}
				bad := next(t, rec, step)
				bad[name] = v
				if _, err := d.Write(ctx, change(20, bad)); !errors.Is(err, ErrBound) {
					t.Errorf("%s after %s with another %s: %v", step, from, name, err)
				}
				if rec[name] != nil {
					delete(bad, name)
					if _, err := d.Write(ctx, change(20, bad)); err == nil {
						t.Errorf("%s after %s without %s was saved", step, from, name)
					}
				}
			}
			good := next(t, rec, step)
			if step == "CREATE_ARMED" {
				good["keeps"] = other["keeps"]
			}
			must(t, d, change(20, good))
		}
	}
}

// What a step may say also depends on what is known already.
func TestAStepThatSaysNothingNewIsRefused(t *testing.T) {
	d, running := launched(t, "SEEN_RUNNING")
	none := next(t, running, "PANE_KNOWN")
	none["pane"] = "NONE"
	if _, err := d.Write(ctx, change(20, none)); err == nil {
		t.Error("no pane is known as a pane")
	}
	gone := next(t, running, "ENDED")
	gone["exit"] = "GONE"
	must(t, d, change(20, gone))
	d, armed := launched(t, "START_ARMED")
	unseen := next(t, armed, "ENDED")
	unseen["exit"] = "GONE"
	known := next(t, armed, "SEEN_RUNNING")
	known["pane"] = fixtureNumber(t, "attempt_launch", 0)["pane"]
	if _, err := d.Write(ctx, change(20, unseen)); !errors.Is(err, ErrStep) {
		t.Error("gone, and never seen running:", err)
	}
	must(t, d, change(20, known))
	if _, err := d.Write(ctx, change(21, next(t, known, "PANE_KNOWN"))); !errors.Is(err, ErrStep) {
		t.Error("a pane that was known already:", err)
	}
}

// A released launch holds nothing, and no other does so little.
func TestAUserIsFreeOnceReleased(t *testing.T) {
	for step, free := range map[string]bool{"ENDED": false, "RETIRED": false, "RELEASED": true} {
		d, _ := launched(t, step)
		at := filepath.Join(t.TempDir(), "copy.db")
		if err := d.Copy(ctx, at); err != nil {
			t.Fatal(err)
		}
		v, err := OpenView(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		defer v.Discard()
		held, err := v.UserHeld(ctx, 20001)
		all, err2 := v.Launches(ctx)
		if err := errors.Join(err, err2); err != nil || held == free || (len(all) == 0) != free {
			t.Errorf("%s: held %t, %q, %v", step, held, all, err)
		}
		two := next(t, nil, "CLAIMED")
		two["id"], two["attempt"] = tid("lch", 2), named("worker_attempt", tid("att", 2))
		if _, err := d.Write(ctx, change(20, two)); (err == nil) != free {
			t.Errorf("claimed again after %s: %v", step, err)
		}
	}
}

func TestOneLaunchForAnAttemptAndOneUserForEach(t *testing.T) {
	d, rec := launched(t, "ENDED")
	claim := func(n, attempt, user int) map[string]any {
		r := next(t, nil, "CLAIMED")
		r["id"], r["attempt"], r["user"] = tid("lch", n), named("worker_attempt", tid("att", attempt)), user
		return r
	}
	for name, r := range map[string]map[string]any{"a second launch": claim(2, 1, 5), "an ended attempt's user": claim(2, 2, 20001), "no such attempt": claim(2, 9, 5)} {
		if _, err := d.Write(ctx, change(20, r)); err == nil {
			t.Errorf("%s was saved", name)
		}
	}
	two := claim(2, 2, 5)
	must(t, d, change(20, two))
	two = next(t, two, "CREATE_ARMED")
	must(t, d, change(21, two))
	if _, err := d.Write(ctx, change(22, next(t, two, "CREATE_OBSERVED"))); err == nil {
		t.Error("two attempts have one container")
	}
	at := filepath.Join(t.TempDir(), "copy.db")
	if err := d.Copy(ctx, at); err != nil {
		t.Fatal(err)
	}
	v, err := OpenView(ctx, at)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Discard()
	for user, want := range map[int64]bool{5: true, 20001: true, 6: false} {
		if held, err := v.UserHeld(ctx, user); err != nil || held != want {
			t.Errorf("user %d: %t %v", user, held, err)
		}
	}
	b, found, err := v.Launch(ctx, tid("att", 1))
	if err != nil || !found || !strings.Contains(string(b), rec["id"].(string)) || !strings.Contains(string(b), `"ENDED"`) {
		t.Errorf("%s %v %v", b, found, err)
	}
	if _, found, err := v.Launch(ctx, tid("att", 3)); found || err != nil {
		t.Error(found, err)
	}
}

// A Worker's container is made once, and may be started again. No step skips another, or changes which container it is.
func TestTheStepsOfAWorkersContainer(t *testing.T) {
	made := strings.Repeat("2", 64)
	other := map[string]any{"attempt": named("worker_attempt", tid("att", 2)), "generation": 8, "engine": "engine-2", "name": "b", "settings": made, "container": strings.Repeat("3", 64)}
	for way, then := range map[string]string{"CREATE_ARMED": "CREATE_OBSERVED RETIRED", "CREATE_ARMED CREATE_OBSERVED": "START_ARMED RETIRED",
		"CREATE_ARMED CREATE_OBSERVED START_ARMED": "START_ARMED RETIRED", "CREATE_ARMED RETIRED": "", "CREATE_ARMED CREATE_OBSERVED START_ARMED START_ARMED RETIRED": ""} {
		for to := range containerSteps {
			d, _ := opened(t)
			must(t, d, everyKind(t))
			rec := fixtureRecord(t, "worker_container", 1, tid("wct", 1), 0, nil)
			step := func(name string) {
				rec = maps.Clone(rec)
				if rec["revision"], rec["step"] = rec["revision"].(int64)+1, name; name == "CREATE_OBSERVED" || name == "START_ARMED" {
					rec["container"] = made
				}
			}
			for i, name := range strings.Fields(way) {
				step(name)
				must(t, d, change(i+2, rec))
			}
			had := rec["container"] != nil
			step(to)
			if !slices.Contains(strings.Fields(then), to) {
				if _, err := d.Write(ctx, change(20, rec)); !errors.Is(err, ErrStep) && to != "CREATE_ARMED" || err == nil {
					t.Errorf("%s after %s: %v", to, way, err)
				}
				continue
			}
			for name, v := range other {
				bad := maps.Clone(rec)
				if bad[name] = v; name == "container" && !had && to == "CREATE_OBSERVED" {
					continue
				}
				if _, err := d.Write(ctx, change(20, bad)); !errors.Is(err, ErrBound) {
					t.Errorf("%s after %s with another %s: %v", to, way, name, err)
				}
			}
			must(t, d, change(20, rec))
		}
	}
}
