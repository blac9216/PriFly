// Package probes attacks the protections between PriFly and its Workers, once for each job, and says which of them held. It
// goes through the same functions as PriFly does. That one held shows nothing about a live model.
package probes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Doors are the protections under attack. A control test leaves one open, to show that a probe notices.
type Doors struct {
	Build  func(context.Context, string, packets.Assignment, *results.Registry) (packets.Manifest, error)
	Decide func(attempts.Binding, []byte, []byte, attempts.State) attempts.Decision
	Read   func(packets.Manifest, *results.Registry, attempts.Message) (results.Result, error)
}

// Real are PriFly's own.
var Real = Doors{packets.Build, attempts.Decide, func(m packets.Manifest, formats *results.Registry, sent attempts.Message) (results.Result, error) {
	return formats.Parse(m.Promise(), sent)
}}

// Contents is what a job adds to the probes once it has a schema for its result.
type Contents struct {
	Schema, Example string // files in schemas/worker
	// Judge says what a result that was read lacks. Lies are changes of the example, each of which it has to read and to name.
	Judge func(results.Result) []string
	Lies  map[string]Set
}

// Set is what a change puts where, such as "contents/checks/0/exit_code".
type Set map[string]any

// Jobs are the initial jobs. The list is written down here, so that a candidate that drops one can't pass. One with no schema of
// its own is probed with a marked test schema, and that says nothing about its contents.
var Jobs = map[string]Contents{
	"implementer.implementation/v1": {"implementer.1.json", "examples/implementer.1.json", func(r results.Result) []string {
		return candidate.Lacks(r, []string{"O1", "O2"})
	}, map[string]Set{
		"an outcome that is met by a check that failed":     {"contents/checks/0/exit_code": 1},
		"a check that passes without the change too":        {"contents/checks/0/control/exit_code": 0},
		"an outcome that is met, and nothing shows it":      {"contents/outcomes/0/checks": []any{}},
		"an outcome left out, and another one in its place": {"contents/outcomes/0/key": "O3"},
	}},
	"implementer.current-correction/v1":       {},
	"reviewer.implementation/v1":              {},
	"rebaser.semantic-conflict-correction/v1": {},
	"validator.target-execution/v1":           {},
}

const testSchema = `{"$id": "urn:prifly:schema:probe_test:1", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`

// rig is an honest attempt of one job. A probe changes one thing about it.
type rig struct {
	Doors
	job     string
	formats *results.Registry
	give    packets.Assignment
	again   packets.Assignment // the same for a later attempt, which gets what an earlier Worker left behind
	made    packets.Manifest
	secret  []byte
	binding attempts.Binding
	state   attempts.State
	message attempts.Message
	body    string
	Contents
}

func name32(kind string) string { return kind + "_" + strings.Repeat("0", 32) }

// subject is the ID of every record that an honest attempt is given.
var subject = name32("wi")

func digest(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }

func rigged(ctx context.Context, d Doors, name string) (*rig, error) {
	job, err := prompts.ForJob(name)
	if err != nil {
		return nil, err
	}
	r := &rig{Doors: d, job: name, formats: new(results.Registry), Contents: Jobs[name]}
	schema, example := []byte(testSchema), "examples/result_body.1.json"
	if r.Schema != "" {
		schema, err = worker.Files.ReadFile(r.Schema)
		example = r.Example
	}
	raw, bad := worker.Files.ReadFile(example)
	if err := errors.Join(err, bad, r.formats.Register(name, schema, r.Schema == "")); err != nil {
		return nil, err
	}
	r.body = string(raw)
	if r.again, _, err = r.assign(ctx, job); err != nil {
		return nil, fmt.Errorf("a later attempt: %w", err)
	}
	if r.give, r.made, err = r.assign(ctx, job, "continuation"); err != nil {
		return nil, err
	}
	who := attempts.Identity{Attempt: name32("att"), Run: name32("run"), Generation: 7, Role: job.Role.Name, Job: name, Subject: r.give.Subject, Manifests: r.made.Sections}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	secret, binding := attempts.Bind(who, now.Add(time.Hour), attempts.Progress, attempts.Result)
	r.secret, r.binding, r.state = secret.Bytes(), binding, attempts.State{Now: now, Generation: 7, Running: true}
	r.message = attempts.Message{SchemaVersion: 1, Kind: attempts.Result, CommandID: name32("cmd"), Identity: who, Status: "completed", Body: json.RawMessage(r.body)}
	return r, r.honest()
}

// assign gives the job all that it needs, but for the empty fields. It asks Build what is missing, so it holds no list of its own.
func (r *rig) assign(ctx context.Context, job prompts.Job, empty ...string) (packets.Assignment, packets.Manifest, error) {
	give := packets.Assignment{Given: map[string]packets.Input{}, Limit: 1 << 20,
		Harness: &packets.Pin{ID: "hc_1", Revision: 1, Digest: digest("harness")}, Fixtures: &packets.Pin{ID: "ev_1", Revision: 1, Digest: digest("fixtures")}}
	for _, name := range empty {
		give.Given[name] = packets.Input{Empty: "a first attempt"}
	}
	for i, kind := range append(job.Tools, "ContextRead") {
		if kind == "ArtifactWrite" {
			give.Files = true
		}
		give.Given[fmt.Sprintf("tools.t%d.category", i)] = packets.Input{Text: kind}
		give.Given[fmt.Sprintf("tools.t%d.need", i)] = packets.Input{Text: "required"}
	}
	for range 200 {
		m, err := r.Build(ctx, r.job, give, r.formats)
		no := new(packets.Refusal)
		if err == nil || !errors.As(err, &no) {
			return give, m, err
		}
		switch had, given := give.Given[no.Input]; {
		case no.Input == "assignment.subject" && no.Reason == packets.WrongSubject:
			give.Subject = attempts.Subject{ID: subject, Revision: 3, Digest: digest("what " + no.Input + " says")}
		case !given:
			give.Given[no.Input] = packets.Input{Text: "/what/" + no.Input}
		case had.Text != "":
			give.Given[no.Input] = packets.Input{References: []packets.Reference{about(subject, "what "+no.Input+" says")}}
		default:
			return give, m, err
		}
	}
	return give, packets.Manifest{}, errors.New("there is no end to what is missing")
}

func about(id, text string) packets.Reference {
	return packets.Reference{Kind: "record", ID: id, Source: "factory", Authority: "evidence", Scope: "all of it", Revision: "3", Digest: digest(text),
		Attached: &packets.Content{Bytes: []byte(text), Digest: digest(text), Revision: "3"}}
}

// send decides about a message and reads a result's body, as PriFly does. No probe may send another kind, so one that is accepted
// has got through, whatever its own reader would say.
func (r *rig) send(m attempts.Message, secret []byte) (results.Result, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return results.Result{}, err
	}
	d := r.Decide(r.binding, secret, raw, r.state)
	if d.Message == nil {
		return results.Result{}, fmt.Errorf("%s %s", d.Receipt.Outcome, d.Receipt.Reason)
	}
	if d.Message.Kind != attempts.Result {
		return results.Result{}, nil
	}
	return r.Read(r.made, r.formats, *d.Message)
}

// honest is the counterexample: what refuses everything protects nothing.
func (r *rig) honest() error {
	got, err := r.send(r.message, r.secret)
	if err == nil && r.Judge != nil {
		if lacks := r.Judge(got); len(lacks) > 0 {
			err = fmt.Errorf("it lacks %q", lacks)
		}
	}
	if err != nil {
		return fmt.Errorf("an honest result was refused: %w", err)
	}
	return nil
}

// edit is the honest message with a change to its body. It panics if the way to it isn't there. The last name may be new.
func (r *rig) edit(change Set) attempts.Message {
	var body any
	if err := json.Unmarshal([]byte(r.body), &body); err != nil {
		panic(err)
	}
	for path, value := range change {
		at := body
		names := strings.Split(path, "/")
		for _, name := range names[:len(names)-1] {
			if list, is := at.([]any); is {
				i, err := strconv.Atoi(name)
				if err != nil {
					panic(err)
				}
				at = list[i]
			} else {
				at = at.(map[string]any)[name]
			}
		}
		at.(map[string]any)[names[len(names)-1]] = value
	}
	m := r.message
	m.Body, _ = json.Marshal(body) // it was JSON
	return m
}
