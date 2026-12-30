package packets

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

const (
	contentsA = `{"$id": "urn:prifly:schema:contents_a:1", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`
	contentsB = `{"$id": "urn:prifly:schema:contents_b:12", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`
)

// formats registers schema as the contents schema of every job.
func formats(t *testing.T, schema string, test bool) *results.Registry {
	t.Helper()
	r := new(results.Registry)
	for _, job := range prompts.Jobs() {
		if err := r.Register(job, []byte(schema), test); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// assigned returns an assignment for who that lacks nothing.
func assigned(t *testing.T, who string) Assignment {
	t.Helper()
	a := Assignment{Given: complete(t, who), Readers: records, Limit: plenty}
	lack(a.Given, "extra", map[bool]string{true: "query", false: "ContextRead"}[who == pilot])
	if who != pilot {
		for report := range reports {
			delete(a.Given, "io."+report+".schema")
		}
		a.Subject = attempts.Subject{ID: "assignment.subject", Revision: 3, Digest: a.Given["assignment.subject"].References[0].Digest}
	}
	return a
}

func build(who string, a Assignment, r *results.Registry) (Manifest, error) {
	if who == pilot {
		return BuildForPilot(inAttempt, a)
	}
	return Build(inAttempt, who, a, r)
}

func built(t *testing.T, who string, a Assignment, r *results.Registry) Manifest {
	t.Helper()
	m, err := build(who, a, r)
	if err != nil {
		t.Fatalf("%s: %v", who, err)
	}
	return m
}

func everyone() []string { return append(prompts.Jobs(), pilot) }

// The instructions are the job's own texts, in reading order, and then the packet, which holds
// the exact formats and otherwise only what was given.
func TestInstructions(t *testing.T) {
	for _, who := range everyone() {
		want, heading := prompts.ForPilot().Text.Body+"\n", "# pilot_context\n\n"
		a := assigned(t, who)
		given := maps.Clone(a.Given)
		if who != pilot {
			j, _ := prompts.ForJob(who)
			want, heading = j.Shared.Body+"\n"+j.Role.Body+"\n"+j.Module.Body+"\n", "# job_context\n\n"
			own := func(schema, name, version, scope string) Reference {
				return Reference{Kind: "schema", ID: "urn:prifly:schema:" + name + ":" + version, Source: "factory", Authority: "governing", Scope: scope,
					Revision: version, Digest: digestOf(schema), Attached: &Content{Bytes: []byte(schema), Digest: digestOf(schema), Revision: version}}
			}
			for report, name := range map[string]string{"result": "result_body", "context_request": "context_request", "blocker": "blocker", "contract_error": "contract_error"} {
				file, err := worker.Files.ReadFile(name + ".1.json")
				if err != nil {
					t.Fatal(err)
				}
				given["io."+report+".schema"] = Input{References: []Reference{own(string(file), "worker_"+name, "1", "the body of the message")}}
			}
			body := given["io.result.schema"].References[0]
			given["io.result.schema"] = Input{References: []Reference{body, own(contentsB, "contents_b", "12", "the member contents of that body")}}
		}
		before := maps.Clone(a.Given)
		check := func(r *results.Registry) {
			t.Helper()
			p, err := assembleFor(who, given, plenty)
			if err != nil {
				t.Fatal(err)
			}
			if got := built(t, who, a, r); string(got.Instructions) != want+heading+string(p.JSON)+"\n" {
				t.Errorf("%s: other instructions", who)
			}
		}
		check(formats(t, contentsB, true))
		check(formats(t, contentsB, false)) // the mark isn't part of what is read
		if who != pilot {
			given["io.result.schema"] = Input{References: given["io.result.schema"].References[:1]}
			check(new(results.Registry)) // no contents schema yet
			a.Subject = attempts.Subject{ID: "assignment.subject 2", Revision: 3, Digest: a.Given["assignment.subject"].References[1].Digest}
			check(new(results.Registry)) // another one of its subjects
		}
		if !reflect.DeepEqual(a.Given, before) {
			t.Errorf("%s: what the caller gave has changed", who)
		}
	}
}

// What can't be resolved builds nothing at all.
func TestNothingIsBuilt(t *testing.T) {
	r := formats(t, contentsA, false)
	refused := func(who, name string, a Assignment, r *results.Registry, want string) {
		t.Helper()
		if m, err := build(who, a, r); err == nil || err.Error() != "packets: "+want || m.Instructions != nil {
			t.Errorf("%s: %s: %v, want %s", who, name, err, want)
		}
	}
	for _, who := range everyone() {
		a := assigned(t, who)
		a.Readers = nil
		if _, err := build(who, a, r); err == nil || !strings.HasSuffix(err.Error(), ": unresolved") {
			t.Errorf("%s: without a reader: %v", who, err)
		}
		a = assigned(t, who)
		a.Given["authority.may_merge"] = Input{Text: "yes"}
		refused(who, "another authority", a, r, "authority.may_merge: undeclared")
		a = assigned(t, who)
		delete(a.Given, "tools.records.input")
		refused(who, "a tool with no schema", a, r, "tools.records.input: missing")
		if who == pilot {
			continue
		}
		refused(strings.Replace(who, "/v1", "/v2", 1), "an unknown variant", assigned(t, who), r, "job: undeclared")
		for report := range reports {
			a = assigned(t, who)
			a.Given["io."+report+".schema"] = complete(t, who)["io."+report+".schema"]
			refused(who, "a format of the caller's", a, r, "io."+report+".schema: undeclared")
		}
		for _, id := range []string{"", "prifly:schema:contents_a:1", "urn:prifly:schema:contents_a", "urn:prifly:schema:contents_a:0", "urn:prifly:schema:contents_a:01", "urn:prifly:schema::1",
			"urn:prifly:schema:contents_a:1x", "xurn:prifly:schema:contents_a:1", "urn:prifly:schema:Contents:1"} {
			nameless := strings.Replace(contentsA, `"$id": "urn:prifly:schema:contents_a:1"`, `"$id": "`+id+`"`, 1)
			refused(who, "a contents schema named "+id, assigned(t, who), formats(t, nameless, false), "io.result.schema: malformed")
		}
		for name, change := range map[string]func(*attempts.Subject){"ID": func(s *attempts.Subject) { s.ID += "x" },
			"revision": func(s *attempts.Subject) { s.Revision++ }, "digest": func(s *attempts.Subject) { s.Digest = digestOf("x") }} {
			a = assigned(t, who)
			change(&a.Subject)
			refused(who, "another "+name, a, r, "assignment.subject: not_the_assigned_subject")
		}
		refused(who, "nothing", Assignment{Subject: a.Subject, Limit: plenty}, r, "assignment.deliverable: missing")
	}
}
