package packets

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

const (
	snapshots = "testdata/manifests.jsonl" // one line for each job in the table's order, then Pilot's
	contentsA = `{"$id": "urn:prifly:schema:contents_a:1", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`
	contentsB = `{"$id": "urn:prifly:schema:contents_b:12", "type": "object", "additionalProperties": false, "properties": {"example": {"type": "boolean"}}}`
)

var update = flag.Bool("update", false, "write "+snapshots+" instead of comparing it")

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
	a := Assignment{Given: complete(t, who), Readers: records, Limit: plenty, Files: writes(who),
		Harness: &Pin{"hc_1", 2, digestOf("harness")}, Fixtures: &Pin{"ev_1", 1, digestOf("fixtures")}}
	for name, in := range a.Given { // once is enough for a snapshot
		if short := " <" + name + "> "; strings.Count(in.Text, short) > 1 {
			a.Given[name] = Input{Text: "/" + name} // a destination is a path
		}
	}
	lack(a.Given, "extra", map[bool]string{true: "query", false: "ContextRead"}[who == pilot])
	if who != pilot {
		a.Given["authority.protected_surfaces"] = Input{Empty: "none is named"} // the only part of scope that may be empty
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

var manifestSchema = sync.OnceValue(func() *jsonschema.Schema {
	c := jsonschema.NewCompiler()
	file, _ := worker.Files.ReadFile("manifest.1.json")
	doc, _ := jsonschema.UnmarshalJSON(bytes.NewReader(file))
	_ = c.AddResource("m.json", doc)
	return c.MustCompile("m.json")
})

// built returns the manifest, which must fit its schema.
func built(t *testing.T, who string, a Assignment, r *results.Registry) Manifest {
	t.Helper()
	m, err := build(who, a, r)
	if err != nil {
		t.Fatalf("%s: %v", who, err)
	}
	value, _ := jsonschema.UnmarshalJSON(bytes.NewReader(m.JSON))
	if err := manifestSchema().Validate(value); err != nil {
		t.Errorf("%s: %v", who, err)
	}
	return m
}

func everyone() []string { return append(prompts.Jobs(), pilot) }

func TestSnapshots(t *testing.T) {
	var lines []byte
	for _, who := range everyone() {
		a := assigned(t, who)
		m := built(t, who, a, formats(t, contentsA, true))
		again := a
		again.Given = map[string]Input{}
		for _, name := range slices.Backward(slices.Sorted(maps.Keys(a.Given))) {
			again.Given[name] = a.Given[name]
		}
		if n := built(t, who, again, formats(t, contentsA, true)); !bytes.Equal(n.JSON, m.JSON) || !bytes.Equal(n.Instructions, m.Instructions) ||
			n.Digest != m.Digest || n.Sections != m.Sections {
			t.Errorf("%s: a second run gives another manifest", who)
		}
		lines = append(append(lines, m.JSON...), '\n')
		// The digests are of what they say.
		var top struct {
			Prompt, Tool, Output json.RawMessage
		}
		_ = json.Unmarshal(m.JSON, &top)
		if m.Digest != digestOf(string(m.JSON)) || m.Sections != (attempts.Manifests{Prompt: digestOf(string(top.Prompt)),
			Tool: digestOf(string(top.Tool)), Output: digestOf(string(top.Output))}) ||
			!strings.Contains(string(top.Prompt), `"instructions":"`+digestOf(string(m.Instructions))+`"`) {
			t.Errorf("%s: a digest is not of what it names", who)
		}
	}
	if *update {
		if err := os.WriteFile(snapshots, lines, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if want, err := os.ReadFile(snapshots); err != nil || !bytes.Equal(want, lines) {
		t.Errorf("a manifest is not its snapshot (%v). If that is meant, run this test with -update", err)
	}
}

// A digest is of the bytes that a stored record would have, also of a text that encoding/json would escape.
func TestTextsStayAsTheyAre(t *testing.T) {
	const odd = "a <b> && c"
	for _, who := range everyone() {
		a := assigned(t, who)
		a.Harness.ID, a.Given["tools.records.purpose"] = odd, Input{Text: odd}
		for name, in := range a.Given {
			if strings.HasPrefix(name, "io.") && strings.HasSuffix(name, ".schema") {
				in.References[0].Scope = odd
			}
		}
		m := built(t, who, a, formats(t, contentsA, false))
		var top map[string]json.RawMessage
		_ = json.Unmarshal(m.JSON, &top)
		for name, digest := range map[string]string{"prompt": m.Sections.Prompt, "tool": m.Sections.Tool, "output": m.Sections.Output, "harness": digestOf(string(top["harness"]))} {
			if digest != digestOf(string(top[name])) || !strings.Contains(string(top[name]), odd) {
				t.Errorf("%s: %s is %s", who, name, top[name])
			}
		}
	}
}

// The schema refuses every member that it doesn't know, that is missing, or that has a wrong value.
func TestTheManifestsSchema(t *testing.T) {
	var top map[string]any
	d := json.NewDecoder(bytes.NewReader(built(t, reviewer, assigned(t, reviewer), formats(t, contentsA, false)).JSON))
	d.UseNumber()
	if err := d.Decode(&top); err != nil {
		t.Fatal(err)
	}
	tried := map[string]bool{}
	try := func(what string, fits bool) {
		if tried[what] = true; (manifestSchema().Validate(top) == nil) != fits {
			t.Errorf("%s: it fits: %t", what, !fits)
		}
	}
	hex, null := strings.Repeat("a", 64), words("subject harness fixtures contents arguments")
	wrong := map[string][]any{"digest": {hex[1:], hex + "a", strings.ToUpper(hex)}, "revision": {json.Number("0"), "0", "01", "x"}, "authority": {"owner"}, "commit": {hex[1:], hex[:39]}, "schema_version": {json.Number("2")}, "test": {"true"}, "texts": {[]any{}}}
	wrong["instructions"] = wrong["digest"]
	var walk func(string, map[string]any)
	walk = func(path string, o map[string]any) {
		open := slices.Contains(words("tools readers scope arguments schemas artifacts"), path[strings.LastIndex(path, "/")+1:])
		o["another"] = json.Number("1")
		try(path+" with another", false)
		delete(o, "another")
		for _, name := range slices.Sorted(maps.Keys(o)) {
			was, at := o[name], path+"/"+name
			delete(o, name)
			try(at+" missing", open || name == "revision" && strings.Contains(path, ".") || name == "commit")
			for _, bad := range append([]any{"", nil, json.Number("-1"), []any{"x"}}, wrong[name]...) {
				o[name] = bad
				try(fmt.Sprintf("%s as %v", at, bad), bad == nil && slices.Contains(null, name))
			}
			o[name] = was
			if all, is := was.([]any); is {
				was = all[0]
			}
			if inner, is := was.(map[string]any); is {
				walk(at, inner)
			}
		}
	}
	artifact := top["prompt"].(map[string]any)["artifacts"].(map[string]any)["assignment.subject.1"].(map[string]any)
	artifact["commit"] = hex[:40]
	walk("", top)
	if try("the whole", true); !tried["/prompt/artifacts/assignment.subject.1/commit as "] || !tried["/output/contents/test as true"] || !tried["/tool/readers/assignment.subject.2/arguments/first missing"] {
		t.Error("it didn't go everywhere")
	}
}

func inLines(b []byte) string {
	var out bytes.Buffer
	_ = json.Indent(&out, b, "", " ")
	return out.String()
}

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
			for report, name := range map[string]string{"result": "result_body", "context_request": "context_request", "blocker": "blocker", "contract_error": "contract_error", "progress": "size_statement"} {
				if name == "size_statement" && who != newWork {
					continue
				}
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
			if got := built(t, who, a, r); string(got.Instructions) != want+heading+inLines(p.JSON)+"\n" {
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

// Every change moves the digest of the whole, and of the sections given: p, t and o.
func TestOneChange(t *testing.T) {
	text := func(name string) func(*Assignment) {
		return func(a *Assignment) { a.Given[name] = Input{Text: a.Given[name].Text + "."} }
	}
	other := func(name string, n int) func(*Assignment) { // another content, attached if n is odd
		return func(a *Assignment) { a.Given[name] = Input{References: []Reference{about(name+" 3", n)}} }
	}
	type change struct {
		name, moves string
		do          func(*Assignment)
	}
	changes := []change{
		{"harness.id", "", func(a *Assignment) { a.Harness.ID += "." }},
		{"harness.revision", "", func(a *Assignment) { a.Harness.Revision++ }},
		{"harness.digest", "", func(a *Assignment) { a.Harness.Digest = digestOf("x") }},
		{"no harness", "", func(a *Assignment) { a.Harness = nil }},
		{"fixtures.id", "", func(a *Assignment) { a.Fixtures.ID += "." }},
		{"fixtures.revision", "", func(a *Assignment) { a.Fixtures.Revision++ }},
		{"fixtures.digest", "", func(a *Assignment) { a.Fixtures.Digest = digestOf("x") }},
		{"no fixtures", "", func(a *Assignment) { a.Fixtures = nil }},
		{"tools.records.input", "pt", other("tools.records.input", 1)},
		{"tools.records.output", "pt", other("tools.records.output", 1)},
		{"why a tool is unavailable", "pt", func(a *Assignment) { a.Given["tools.extra.unavailable"] = Input{Empty: "x"} }},
		{"a reader's arguments", "pt", func(a *Assignment) {
			for name, in := range a.Given {
				for i, r := range in.References {
					if r.Reader != "" {
						in = Input{References: slices.Clone(in.References)}
						in.References[i].Args = map[string]string{"first": r.ID[:2], "rest": r.ID[2:]}
						a.Given[name] = in
						return
					}
				}
			}
		}},
	}
	for _, name := range words("exposed_name purpose effects invocation errors") {
		changes = append(changes, change{"tools.records." + name, "pt", text("tools.records." + name)})
	}
	for _, who := range everyone() {
		a := assigned(t, who)
		mine := slices.Clone(changes)
		for name, in := range a.Given {
			switch {
			case strings.HasPrefix(name, "tools."):
			case slices.Contains(scope, name):
				mine = append(mine, change{name, "pt", text(name)})
				if in.Empty != "" {
					mine = append(mine, change{"another reason", "pt", func(a *Assignment) { a.Given[name] = Input{Empty: in.Empty + "."} }},
						change{"the same words as a rule", "pt", func(a *Assignment) { a.Given[name] = Input{Text: in.Empty} }})
				}
			case in.Text != "":
				mine = append(mine, change{name, "p", text(name)})
			case name != "assignment.subject":
				in := Input{References: slices.Clone(in.References)}
				i := slices.IndexFunc(in.References, func(r Reference) bool { return r.Attached != nil })
				if i < 0 {
					t.Fatalf("%s: nothing is attached", name)
				}
				in.References[i] = about(name+" 3", 1)
				moves := "p"
				if strings.HasPrefix(name, "io.") && strings.HasSuffix(name, ".schema") {
					moves = "po"
				}
				mine = append(mine, change{name, moves, func(a *Assignment) { a.Given[name] = in }})
			}
		}
		r := formats(t, contentsA, true)
		before := built(t, who, a, r)
		compare := func(name, moves string, after Manifest) {
			got := ""
			for _, s := range [][3]string{{"p", before.Sections.Prompt, after.Sections.Prompt}, {"t", before.Sections.Tool, after.Sections.Tool},
				{"o", before.Sections.Output, after.Sections.Output}} {
				if s[1] != s[2] {
					got += s[0]
				}
			}
			if got != moves || after.Digest == before.Digest || bytes.Equal(after.Instructions, before.Instructions) == strings.Contains(moves, "p") {
				t.Errorf("%s: %s moves %q, want %q", who, name, got, moves)
			}
		}
		for _, c := range mine {
			a := assigned(t, who)
			c.do(&a)
			compare(c.name, c.moves, built(t, who, a, r))
		}
		if who != pilot {
			compare("the contents schema", "po", built(t, who, a, formats(t, contentsB, true)))
			compare("the test mark", "o", built(t, who, a, formats(t, contentsA, false)))
			compare("no contents schema", "po", built(t, who, a, new(results.Registry)))
		}
	}
}

// A contents schema may have the name of one of this repository's formats. Each is still pinned as what it is.
func TestAContentsSchemaWithAFormatsName(t *testing.T) {
	same := strings.Replace(contentsA, "contents_a", "worker_result_body", 1)
	for _, who := range prompts.Jobs() {
		var top struct {
			Output struct {
				Schemas  map[string]struct{ ID, Digest string }
				Contents struct{ ID, Digest string }
			}
		}
		if err := json.Unmarshal(built(t, who, assigned(t, who), formats(t, same, false)).JSON, &top); err != nil {
			t.Fatal(err)
		}
		body, _ := worker.Files.ReadFile("result_body.1.json")
		o, id := top.Output, "urn:prifly:schema:worker_result_body:1"
		if first, second := o.Schemas["io.result.schema.1"], o.Schemas["io.result.schema.2"]; first.ID != id || first.Digest != digestOf(string(body)) ||
			second.ID != id || second.Digest != digestOf(same) || o.Contents != second {
			t.Errorf("%s: %+v", who, o)
		}
	}
}

func TestForDispatch(t *testing.T) {
	if err := (Manifest{}).ForDispatch(); err == nil || err.Error() != "packets: manifest: missing" {
		t.Error("no manifest at all:", err)
	}
	for _, who := range everyone() {
		for name, c := range map[string]struct {
			want string
			r    *results.Registry
			do   func(*Assignment)
		}{
			"complete":                           {"", formats(t, contentsA, false), func(*Assignment) {}},
			"no harness":                         {"packets: harness: missing", formats(t, contentsA, false), func(a *Assignment) { a.Harness = nil }},
			"no fixtures":                        {"packets: fixtures: missing", formats(t, contentsA, false), func(a *Assignment) { a.Fixtures = nil }},
			"no harness, and a test schema":      {"packets: harness: missing", formats(t, contentsA, true), func(a *Assignment) { a.Harness = nil }},
			"neither":                            {"packets: harness: missing", formats(t, contentsA, false), func(a *Assignment) { a.Harness, a.Fixtures = nil, nil }},
			"no fixtures and no contents schema": {"packets: fixtures: missing", new(results.Registry), func(a *Assignment) { a.Fixtures = nil }},
			"a test schema":                      {"packets: io.result.schema: test_schema", formats(t, contentsA, true), func(*Assignment) {}},
			"no contents schema":                 {"packets: io.result.schema: missing", new(results.Registry), func(*Assignment) {}},
		} {
			if who == pilot && strings.HasPrefix(c.want, "packets: io.") {
				c.want = "" // Pilot returns no result
			}
			a := assigned(t, who)
			c.do(&a)
			got := ""
			if err := built(t, who, a, c.r).ForDispatch(); err != nil {
				got = err.Error()
			}
			if got != c.want {
				t.Errorf("%s: %s: %q, want %q", who, name, got, c.want)
			}
			m := built(t, who, a, c.r)
			for how, other := range map[string]Manifest{"put together again": {JSON: m.JSON, Digest: m.Digest, Sections: m.Sections, Instructions: m.Instructions},
				"with other bytes": {JSON: []byte("{}"), Digest: m.Digest, checked: m.checked}, "with another digest": {JSON: m.JSON, Digest: digestOf("x"), checked: m.checked},
				"with both": {JSON: []byte("{}"), Digest: digestOf("{}"), checked: m.checked}} {
				if err := other.ForDispatch(); err == nil || err.Error() != "packets: manifest: not_as_built" {
					t.Errorf("%s: %s, %s: %v", who, name, how, err)
				}
			}
		}
	}
}

// What can't be resolved builds nothing at all.
func TestNothingIsBuilt(t *testing.T) {
	r := formats(t, contentsA, false)
	refused := func(who, name string, a Assignment, r *results.Registry, want string) {
		t.Helper()
		if m, err := build(who, a, r); err == nil || err.Error() != "packets: "+want || m.JSON != nil || m.Instructions != nil || m.ForDispatch() == nil {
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
		for name, p := range map[string]*Pin{"no ID": {"", 1, digestOf("x")}, "no revision": {"x", 0, digestOf("x")}, "a negative one": {"x", -1, digestOf("x")}, "no digest": {"x", 1, ""},
			"a placeholder": {"{{x}}", 1, digestOf("x")}, "a short digest": {"x", 1, digestOf("x")[1:]}, "in capitals": {"x", 1, strings.ToUpper(digestOf("x"))}} {
			a = assigned(t, who)
			a.Harness = p
			refused(who, name, a, r, "harness: malformed")
			a = assigned(t, who)
			a.Fixtures = p
			refused(who, name, a, r, "fixtures: malformed")
		}
		a = assigned(t, who)
		text, own := built(t, who, a, r).Instructions, bytes.Buffer{}
		_ = json.Compact(&own, text[bytes.LastIndex(text, []byte("\n\n")):])
		a.Limit = own.Len() // the packet's own length
		built(t, who, a, r)
		a.Limit--
		refused(who, "a packet over the limit", a, r, "limit: over_the_size_limit")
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

func TestResultIsHeldToItsManifest(t *testing.T) {
	body, err := os.ReadFile("../../schemas/worker/examples/result_body.1.json")
	if err != nil {
		t.Fatal(err)
	}
	r := formats(t, contentsA, false)
	implementer, a := prompts.Jobs()[0], assigned(t, reviewer)
	m := built(t, reviewer, a, r)
	message := func(job string, m Manifest, s attempts.Subject) attempts.Message {
		return attempts.Message{Kind: attempts.Result, Body: body, Identity: attempts.Identity{Job: job, Subject: s, Manifests: m.Sections}}
	}
	own := message(reviewer, m, a.Subject)
	if got, err := r.Parse(m.Promise(), own); err != nil || got.Test {
		t.Errorf("its own result: %v", err)
	}
	another := a
	another.Given = maps.Clone(a.Given)
	another.Given["assignment.subject"] = Input{References: []Reference{about("another", 1)}}
	another.Subject = attempts.Subject{ID: "another", Revision: 3, Digest: another.Given["assignment.subject"].References[0].Digest}
	for name, c := range map[string]struct {
		m    Manifest
		r    *results.Registry
		msg  attempts.Message
		want results.Refusal
	}{
		"another job":            {m, r, message(implementer, built(t, implementer, assigned(t, implementer), r), a.Subject), results.WrongJob},
		"another subject":        {built(t, reviewer, another, r), r, own, results.WrongSubject},
		"another format":         {built(t, reviewer, a, formats(t, contentsB, false)), r, own, results.WrongOutput},
		"another registered one": {m, formats(t, contentsB, false), own, results.OtherContents},
		"none was listed":        {built(t, reviewer, a, new(results.Registry)), r, message(reviewer, built(t, reviewer, a, new(results.Registry)), a.Subject), results.OtherContents},
		"Pilot's":                {built(t, pilot, assigned(t, pilot), r), r, own, results.WrongJob},
	} {
		if _, err := c.r.Parse(c.m.Promise(), c.msg); err != error(c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}
