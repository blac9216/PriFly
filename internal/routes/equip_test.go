//go:build linux

package routes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/correction"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
)

const contents = `{"$id": "urn:prifly:schema:contents_a:1", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// complete gives every field that the job's packet wants, by asking which one is missing.
func complete(formats *results.Registry, job string, c Choice) (a packets.Assignment, err error) {
	text := packets.Reference{Kind: "x", ID: "x", Source: "x", Authority: "governing", Scope: "x", Revision: "1", Digest: sha([]byte("x")),
		Attached: &packets.Content{Bytes: []byte("x"), Digest: sha([]byte("x")), Revision: "1"}}
	j, err := prompts.ForJob(job)
	if err != nil {
		return a, err
	}
	a = packets.Assignment{Subject: attempts.Subject{ID: "x", Revision: 1, Digest: text.Digest}, Given: map[string]packets.Input{"environment.runtime": {Text: c.Name}},
		Limit: 1 << 20, Folder: "/run/prifly/given", Tool: "t0", Harness: &packets.Pin{ID: "h", Revision: 1, Digest: text.Digest}, Fixtures: &packets.Pin{ID: "f", Revision: 1, Digest: text.Digest}}
	for i, kind := range append([]string{"ContextRead"}, j.Tools...) {
		if kind != "ArtifactWrite" {
			a.Given[fmt.Sprintf("tools.t%d.category", i)], a.Given[fmt.Sprintf("tools.t%d.need", i)] = packets.Input{Text: kind}, packets.Input{Text: "required"}
		}
	}
	for range 200 {
		_, err = packets.Build(ctx, job, a, formats)
		var no *packets.Refusal
		switch {
		case !errors.As(err, &no):
			return a, err
		case no.Reason == packets.Missing && strings.HasSuffix(no.Input, ".destination"):
			a.Given[no.Input] = packets.Input{Text: "/out/x"}
		case no.Reason == packets.Missing:
			a.Given[no.Input] = packets.Input{Text: "of " + no.Input}
		default:
			a.Given[no.Input] = packets.Input{References: []packets.Reference{text}}
		}
	}
	return a, err
}

type equipping struct {
	*rig
	Equipper
	kept map[string][]byte
	of   string // the attempt that the last packet was for
}

func equipper(t *testing.T, test bool) *equipping {
	r := &equipping{rig: begin(t), kept: map[string][]byte{}}
	formats := new(results.Registry)
	for _, job := range prompts.Jobs() {
		if err := formats.Register(job, []byte(contents), test); err != nil {
			t.Fatal(err)
		}
	}
	s := signIns(t)
	s.put(t, "claude-main", "sk-ant-oat01-stand_in-00")
	s.put(t, "codex-main", auth(start.Add(24*time.Hour).Unix()))
	r.Equipper = Equipper{Chooser: r.rig.Chooser, SignIns: s, Published: r.DB.Published, Formats: formats, Generation: 7, Lasting: 90 * time.Minute,
		Assign: func(_ context.Context, _ *store.View, attempt string, s correction.Step, c Choice) (packets.Assignment, error) {
			r.of = attempt
			return complete(formats, s.Job, c)
		},
		Prefix: "artifacts/"}
	r.Equipper.Chooser.Lasts = s.Lasts
	return r
}

func (r *equipping) equip(t *testing.T) correction.Equipment {
	t.Helper()
	with, err := r.Equip(ctx, tid("att", 1), correction.Step{Item: tid("wi", 1), Job: build})
	if err != nil {
		t.Fatal(err)
	}
	return with
}

// admit saves attempt 1 as the start would, if it is still right.
func (r *equipping) admit(with correction.Equipment) error {
	for digest, body := range with.Bodies {
		r.kept[digest] = body.Bytes
	}
	return submit(r.DB, "test.change", func(v *store.View, w *store.Write) error {
		if err := with.Still(ctx, v); err != nil {
			return err
		}
		rec, err := candidate.Record(ctx, v, tid("att", 1))
		if err == nil {
			grants := []any{}
			for _, g := range with.Grants {
				grants = append(grants, g)
			}
			rec["state"], rec["manifest"], rec["input_artifacts"], rec["grants"], rec["scope"] = "ADMITTED", with.Manifest, with.Artifacts, grants, with.Scope
			rec["route"] = map[string]any{"kind": "route", "id": with.Route.ID}
			candidate.Save(w, rec)
			w.Proofs, w.Names = w.Needs(), with.Names
		}
		return err
	})
}

func TestWhatAnAttemptIsStartedWith(t *testing.T) {
	r := equipper(t, false)
	with := r.equip(t)
	if err := r.admit(with); err != nil {
		t.Fatal(err)
	}
	if want := []string{"ContextRead", "ProjectRead", "RepositoryWrite", "CheckRun"}; with.Route.ID != r.rig.Table.ID("claude") || !reflect.DeepEqual(with.Grants, want) || with.Scope != "of assignment.scope" || len(with.Artifacts) != 3 {
		t.Errorf("%+v", with)
	}
	if want := r.rig.Table.Name("claude"); len(with.Names) != 1 || with.Names[0] != want || r.of != tid("att", 1) {
		t.Errorf("%+v for %s", with.Names, r.of)
	}
	stored := func(ref any) []byte { return r.kept[ref.(map[string]any)["digest"].(string)] }
	for i, ref := range append([]any{with.Manifest}, with.Artifacts...) {
		one := ref.(map[string]any)
		digest := one["digest"].(string)
		if b := r.kept[digest]; one["location"] != "r2:artifacts/"+digest || one["size"] != json.Number(fmt.Sprint(len(b))) || one["requirement"] != "REQUIRED" || i == 3 && !strings.Contains(string(b), `"input-`) {
			t.Errorf("%v %.200s", one, b)
		}
	}
	_, other := packets.Load(stored(with.Manifest), with.Manifest["digest"].(string), stored(with.Artifacts[0]))
	var why struct {
		Choice
		Content struct {
			Model string
			Under struct{ Overage string }
		}
	}
	if err := json.Unmarshal(stored(with.Artifacts[1]), &why); err != nil || other != nil || why.Name != "claude" || why.Others["codex"] == "" || why.Content.Model != "claude-opus-5-6" || why.Content.Under.Overage != "off" {
		t.Errorf("%+v %v, and stored is something else: %v", why, err, other)
	}
}

func TestTheAccountIsTakenMeanwhile(t *testing.T) {
	r := equipper(t, false)
	with := r.equip(t)
	r.change(tid("att", 2), "route", r.ref("claude"))
	r.change(tid("att", 2), "state", "ADMITTED")
	if err := r.admit(with); !errors.Is(err, candidate.ErrBusy) || !strings.Contains(err.Error(), "claude was chosen, and by now it would be codex") {
		t.Error(err)
	}
	with = r.equip(t)
	r.change(tid("att", 2), "state", "TERMINATED")
	if err := r.admit(with); !errors.Is(err, candidate.ErrBusy) || !strings.Contains(err.Error(), "codex was chosen, and by now it would be claude") {
		t.Error("the preferred one is free again:", err)
	}
	r.change(tid("prj", 1), "allowed_routes", []any{})
	if err := r.admit(with); !errors.Is(err, candidate.ErrNotYet) || !strings.Contains(err.Error(), "doesn't allow it") {
		t.Error(err)
	}
}

func TestTheSignInHasToLastAsLongAsTheAttempt(t *testing.T) {
	r := equipper(t, false)
	with := r.equip(t)
	r.Equipper.Now = func() time.Time { return start.Add(time.Hour) }
	if err := r.admit(with); !errors.Is(err, candidate.ErrBusy) {
		t.Error("storing took an hour, and by now it ends before the attempt could:", err)
	}
	r.SignIns.put(t, "codex-main", auth(start.Add(time.Hour).Unix()))
	r.Lasting = 3 * time.Hour // Claude Code's lasts 2
	if _, err := r.Equip(ctx, tid("att", 1), correction.Step{Item: tid("wi", 1), Job: build}); !errors.Is(err, candidate.ErrNotYet) {
		t.Error(err)
	}
}

func TestATestSchemaStartsNobody(t *testing.T) {
	r := equipper(t, true)
	if with, err := r.Equip(ctx, tid("att", 1), correction.Step{Item: tid("wi", 1), Job: build}); err == nil || with.Bodies != nil {
		t.Error(err, with)
	}
}

func TestWithoutAWholePacketNobodyStarts(t *testing.T) {
	r, away := equipper(t, false), errors.New("the state can't be read")
	whole := r.Assign
	for want, fail := range map[string]func(*packets.Assignment) error{"harness": func(a *packets.Assignment) error { a.Harness = nil; return nil }, away.Error(): func(*packets.Assignment) error { return away }} {
		r.Assign = func(ctx context.Context, v *store.View, attempt string, s correction.Step, c Choice) (packets.Assignment, error) {
			a, err := whole(ctx, v, attempt, s, c)
			return a, errors.Join(err, fail(&a))
		}
		if with, err := r.Equip(ctx, tid("att", 1), correction.Step{Item: tid("wi", 1), Job: build}); err == nil || !strings.Contains(err.Error(), want) || with.Bodies != nil {
			t.Error(want, err)
		}
	}
}
