//go:build linux

package assign

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/routes"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/schemas/worker"
)

var ctx = context.Background()

func tid(prefix string, n int) string { return attempttest.ID(prefix, n) }

func at(kind, id string) store.Ref { return store.Ref{Kind: kind, ID: id, Revision: 1} }

func commit(c string) string { return strings.Repeat(c, 40) }

func ids(given map[string]packets.Input, field string) (out []string) {
	for _, r := range given[field].References {
		out = append(out, r.ID)
	}
	return out
}

// saying fills in what is said of saved Work Item 1, under a release for this phase, or one that isn't saved.
func saying(t *testing.T, job string, continues bool, phase string) *filling {
	t.Helper()
	f := &filling{ctx: ctx, given: map[string]packets.Input{}, exact: func(_ context.Context, _ *store.View, r store.Ref) ([]byte, bool, error) {
		return fmt.Appendf(nil, `{"id": %q, "phase": %q}`, r.ID, phase), phase != "", nil
	}}
	if err := attempttest.Begin(t, map[string]publication.Type{}).Published.Read(func(v *store.View) error {
		f.v = v
		recs := map[string]map[string]any{}
		for _, id := range []string{tid("wi", 1), tid("dbl", 1), tid("prj", 1)} {
			rec, err := candidate.Record(ctx, v, id)
			if err != nil {
				return err
			}
			recs[id] = rec
		}
		f.identity(tid("fac", 1), tid("att", 2), 7, recs[tid("prj", 1)])
		f.assignment(recs[tid("wi", 1)], recs[tid("dbl", 1)], job)
		f.authority(at("phase_release", tid("phr", 1)), job != correction.Review, time.Hour)
		f.environment(routes.Route{Harness: "codex-cli", Version: "0.177.4", Model: "gpt-6-luna", Image: "sha256:aa"}, commit("e"), commit("a"), continues)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestWhatIsSaidOfAJob(t *testing.T) {
	f := saying(t, correction.Again, true, "EXECUTION")
	for field, want := range map[string]string{"identity.factory": tid("fac", 1), "identity.project": tid("prj", 1), "identity.job_id": tid("job", 2), "identity.attempt": tid("att", 2), "identity.run": tid("run", 2),
		"identity.generation": "7", "identity.snapshot": "published sequence ", "assignment.goal": "- O2: Each schema has fixtures", "assignment.scope": "- internal/", "assignment.success_conditions": "O1",
		"assignment.deliverable": "PR Draft", "assignment.parent_scope": "Milestone 2 delivery", "authority.allowed_actions": "change files in /work/tree", "authority.cancellation": "after 1h0m0s", "environment.baseline_and_head": "base " + commit("e") + "\nhead " + commit("a"),
		"environment.runtime": "codex-cli 0.177.4 with the model gpt-6-luna, in the image sha256:aa", "environment.expected_state": "left it", "environment.roots": "/run/prifly/given"} {
		if !strings.Contains(f.given[field].Text, want) {
			t.Errorf("%s doesn't say %q: %q", field, want, f.given[field].Text)
		}
	}
	if got := f.given["authority.release"].References; f.err != nil || len(got) != 1 || got[0].ID != tid("phr", 1) || !strings.Contains(string(got[0].Attached.Bytes), tid("phr", 1)) || got[0].Authority != "governing" {
		t.Errorf("%+v %v", got, f.err)
	}
	const digest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" // of hello
	if r := about("record", "x", "s", "a", 3, "", []byte("hello")); r.Digest != digest || r.Revision != "3" || r.Commit != "" || r.Attached.Digest != digest || r.Attached.Revision != "3" {
		t.Errorf("%+v %+v", r, r.Attached)
	}
	if r := about("file", "x", "s", "a", 0, commit("a"), []byte("hello")); r.Digest != digest || r.Revision != "" || r.Commit != commit("a") || r.Attached.Revision != commit("a") {
		t.Errorf("%+v %+v", r, r.Attached)
	}
	if f = saying(t, correction.Again, false, ""); !errors.Is(f.err, candidate.ErrNotYet) || !strings.Contains(f.err.Error(), tid("phr", 1)+", revision 1, isn't saved") {
		t.Error("a release that isn't saved allows a start", f.err)
	}
	// What a Delivery Baseline names is the release for planning. It is always saved, and allows no work.
	for _, phase := range []string{"ARCHITECTURE", "DELIVERY_PLANNING"} {
		f = saying(t, correction.Again, false, phase)
		if !errors.Is(f.err, candidate.ErrNotYet) || !strings.Contains(f.err.Error(), tid("phr", 1)+" is a release for "+phase) {
			t.Error("a release for another phase allows a start:", f.err)
		}
		for _, given := range []store.Ref{{}, at("delivery_baseline", tid("dbl", 1))} {
			none := &filling{ctx: ctx, exact: f.exact, err: fs.ErrClosed, given: map[string]packets.Input{}}
			if none.authority(given, true, time.Hour); !errors.Is(none.err, candidate.ErrNotYet) || !errors.Is(none.err, fs.ErrClosed) || len(ids(none.given, "authority.release")) != 0 {
				t.Error("work without a release:", none.err)
			}
		}
	}
	bad := &filling{ctx: ctx, given: map[string]packets.Input{}, exact: func(context.Context, *store.View, store.Ref) ([]byte, bool, error) {
		return []byte("no record"), true, nil
	}}
	if bad.authority(at("phase_release", tid("phr", 1)), true, time.Hour); bad.err == nil || errors.Is(bad.err, candidate.ErrNotYet) {
		t.Error("a release that nobody can read:", bad.err)
	}
	if strings.Contains(f.given["environment.expected_state"].Text, "left it") {
		t.Error("nobody worked there before")
	}
	f = saying(t, correction.Review, false, "EXECUTION")
	if may := f.given["authority.allowed_actions"].Text; !strings.Contains(may, "only outside the repository") || !strings.HasSuffix(may, "never change anything at a provider.") || strings.Contains(f.given["environment.expected_state"].Text, "left it") {
		t.Error("a Reviewer is told what an Implementer is", may)
	}
}

func TestTheToolsThatEachHas(t *testing.T) {
	for _, c := range []struct {
		job, harness, reads, edits string
		shown                      []string
	}{
		{correction.Again, "claude-code", "Read", "Edit, Write", []string{"implementer"}},
		{correction.Correct, "codex-cli", "exec_command", "apply_patch", []string{"implementer", "correction"}},
		{correction.Rebase, "codex-cli", "exec_command", "apply_patch", []string{"implementer", "rebaser"}},
		{correction.Review, "claude-code", "Read", "", []string{"reviewer"}},
	} {
		f := &filling{given: map[string]packets.Input{}}
		f.tools(c.harness, c.job)
		says := func(field, want string) {
			t.Helper()
			in := f.given[field]
			if len(in.References) > 0 {
				in.Text = string(in.References[0].Attached.Bytes)
			}
			if !strings.Contains(in.Text, want) {
				t.Errorf("%s, %s doesn't say %q: %q", c.job, field, want, in.Text)
			}
		}
		if _, edits := f.given["tools.edit.need"]; edits != (c.job != correction.Review) || f.given["tools.edit.exposed_name"].Text != c.edits || f.given["tools.given.exposed_name"].Text != c.reads {
			t.Errorf("%s has %+v", c.job, f.given)
		}
		says("tools.send.invocation", "prifly-worker send KIND BODY.json")
		says("tools.send.errors", "exit code 1, 4 or 5 run the very same")
		says("tools.given.output", "a digest that you take of the file is another")
		for _, tool := range []string{"given", "shell", "check"} { // both harnesses show 30,000 bytes, whatever the length of the lines
			says("tools."+tool+".output", "more than 20000 bytes")
			says("tools."+tool+".output", "head -c 20000 FILE, then tail -c +20001 FILE | head -c 20000,")
		}
		says("tools.send.effects", "Saves a result and a blocker.")
		for field, told := range map[string]string{"effects": "Progress is saved if it is a size statement", "invocation": "progress, with -number N", "errors": "old_progress"} {
			if strings.Contains(f.given["tools.send."+field].Text, told) != (c.job == correction.Again) {
				t.Errorf("%s is told of progress: %s", c.job, f.given["tools.send."+field].Text)
			}
		}
		f.reports(c.job)
		for _, name := range c.shown {
			if _, err := worker.Files.ReadFile("examples/" + name + ".1.json"); err != nil { // its job isn't built yet
				if !errors.Is(f.err, candidate.ErrNotYet) || !strings.Contains(f.err.Error(), name) {
					t.Errorf("%s starts without its example: %v", c.job, f.err)
				}
				f.err, c.shown = nil, nil
			}
		}
		if c.shown == nil {
			continue
		}
		if got := ids(f.given, "io.result.example"); f.err != nil || !slices.Equal(got, c.shown) {
			t.Error(c.job, "has another job's example", got, f.err)
		}
		if got := ids(f.given, "io.progress.example"); slices.Equal(got, []string{"size_statement"}) != (c.job == correction.Again) || (f.given["io.progress.receipt"].Text != "") != (c.job == correction.Again) {
			t.Error(c.job, "states a size:", got)
		}
		for _, name := range []string{"result", "context_request", "blocker", "contract_error", "submission_status"} {
			if in := f.given["io."+name+".example"]; f.given["io."+name+".receipt"].Text == "" || len(in.References) == 0 || in.References[0].Authority != "evidence" || !strings.HasPrefix(in.References[0].Source, "made up") {
				t.Errorf("%s's example isn't marked: %+v", name, in)
			}
			says("io."+name+".destination", map[bool]string{true: "status", false: "send"}[name == "submission_status"])
		}
		if len(ids(f.given, "io.submission_status.schema")) != 1 {
			t.Errorf("%+v", f.given)
		}
	}
}
