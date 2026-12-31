package packets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

// The reasons that concern a manifest.
const (
	WrongSubject Reason = "not_the_assigned_subject" // one that the packet doesn't name
	TestSchema   Reason = "test_schema"
	NotBuilt     Reason = "not_as_built" // a manifest that was put together or changed outside Build
	// LongLine is content that no harness would show whole.
	LongLine Reason = "line_too_long"
)

// Pin names one exact revision of something that a manifest covers and doesn't hold.
type Pin struct {
	ID       string
	Revision int64
	Digest   string
}

// Assignment is what one attempt's manifest is built from.
type Assignment struct {
	// Subject is the record revision that the job works on. assignment.subject must name it.
	Subject attempts.Subject
	// Given, Readers and Limit are as for ForJob. The formats of the job's answers are not
	// given: Build adds them as io.result.schema and the schema of each other report.
	Given   map[string]Input
	Readers map[string]Reader
	Limit   int
	// Files says whether the job's result contract asks for separate files, as for ForJob.
	Files bool
	// Folder is where the Worker finds files beside its instructions, and Tool the one that it reads them with. Content that
	// isn't short goes there, if both are set.
	Folder, Tool string
	// Harness is the harness configuration, and Fixtures the evidence from the test runs of
	// these instructions. Nil is missing. The manifest says so and can't be dispatched.
	Harness, Fixtures *Pin
}

// Manifest pins everything that one attempt is given.
type Manifest struct {
	// JSON is the canonical encoding, as schemas/worker/manifest.1.json defines it, and
	// Digest its SHA-256. Only that digest covers the harness configuration and the fixtures.
	JSON   []byte
	Digest string
	// Sections holds the digests that the attempt's secret is bound to.
	Sections attempts.Manifests
	// Instructions is the exact text that the Worker or Pilot is started with.
	Instructions []byte
	// Beside holds the files that belong into the Assignment's Folder, by name.
	Beside map[string][]byte

	promise results.Promise
	gap     error
	checked string // the digest that gap was found for
}

// ForDispatch returns nil if the manifest may start a real Worker, or the first gap. Only the one that
// Build or BuildForPilot returned may, or a copy of it. One that was put together again from its fields
// is refused, even if it has no gap, because nobody checked it.
func (m Manifest) ForDispatch() error {
	if m.Digest == "" {
		return refuse("manifest", Missing)
	}
	if m.checked != m.Digest || digestOf(string(m.JSON)) != m.Digest {
		return refuse("manifest", NotBuilt)
	}
	return m.gap
}

// Promise is what the attempt's result is held to: hand it to results.Parse, or to what reads
// that job's results. No result fits Pilot's.
func (m Manifest) Promise() results.Promise { return m.promise }

// reports holds the reports whose formats this repository defines, with their files.
var reports = map[string]string{"result": "result_body.1.json", "context_request": "context_request.1.json",
	"blocker": "blocker.1.json", "contract_error": "contract_error.1.json", "progress": "size_statement.1.json"}

// Build puts together the instructions and the manifest of the job that planning bundles call
// name. The same assignment always gives the same bytes. A job whose contents schema formats
// doesn't hold gets a manifest that says so and can't be dispatched.
func Build(ctx context.Context, name string, a Assignment, formats *results.Registry) (Manifest, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return Manifest{}, refuse("job", Undeclared)
	}
	given := map[string]Input{}
	maps.Copy(given, a.Given)
	for _, report := range slices.Sorted(maps.Keys(reports)) {
		if report == "progress" && name != newWork {
			continue
		}
		field := "io." + report + ".schema"
		if _, ok := given[field]; ok {
			return Manifest{}, refuse(field, Undeclared)
		}
		raw, err := worker.Files.ReadFile(reports[report])
		if err != nil {
			return Manifest{}, err
		}
		given[field] = Input{References: []Reference{format(raw, "the body of the message")}}
	}
	var contents map[string]any // nil is missing
	raw, test := formats.Contents(name)
	if raw != nil {
		r := format(raw, "the member contents of that body")
		given["io.result.schema"] = Input{References: append(given["io.result.schema"].References, r)}
		contents = map[string]any{"id": r.ID, "digest": r.Digest, "test": test}
	}
	beside, err := a.move(given)
	if err != nil {
		return Manifest{}, err
	}
	p, err := ForJob(ctx, name, given, a.Readers, a.Limit, a.Files)
	if err != nil {
		return Manifest{}, err
	}
	if !slices.ContainsFunc(p.fields["assignment.subject"].References, func(r Resolved) bool {
		return r.ID == a.Subject.ID && r.Revision == strconv.FormatInt(a.Subject.Revision, 10) && r.Digest == a.Subject.Digest
	}) {
		return Manifest{}, refuse("assignment.subject", WrongSubject)
	}
	m, err := pin(name, []prompts.Text{j.Shared, j.Role, j.Module}, "job_context", p, a, contents)
	if err != nil {
		return Manifest{}, err
	}
	if !shown(m.Instructions) { // of a text that isn't a reference's
		return Manifest{}, refuse("instructions", LongLine)
	}
	m.Beside = beside
	m.promise = results.Promise{Job: name, Subject: a.Subject, Output: m.Sections.Output}
	if contents != nil {
		m.promise.Contents = contents["digest"].(string)
	}
	switch {
	case m.gap != nil: // the first one is named
	case contents == nil:
		m.gap = refuse("io.result.schema", Missing)
	case test:
		m.gap = refuse("io.result.schema", TestSchema)
	}
	return m, nil
}

// BuildForPilot does the same for Pilot, which has no subject and returns no result. The
// caller gives the format of each of its reports.
func BuildForPilot(ctx context.Context, a Assignment) (Manifest, error) {
	p, err := ForPilot(ctx, a.Given, a.Readers, a.Limit)
	if err != nil {
		return Manifest{}, err
	}
	return pin(pilotJob, []prompts.Text{prompts.ForPilot().Text}, "pilot_context", p, a, nil)
}

const pilotJob = "pilot"

const (
	short = 2000
	// longest is a line that both harnesses showed whole when that was measured, Codex CLI 0.177.4 and Claude Code 2.1.346.
	longest = 30_000
)

// shown says that a harness shows every line whole.
func shown(text []byte) bool {
	for line := range bytes.Lines(text) {
		if len(bytes.TrimSuffix(line, []byte("\n"))) > longest {
			return false
		}
	}
	return true
}

// move takes what isn't short out of given, and returns it as files. a's readers then read them. A digest is of the content
// as it is saved, which for JSON isn't laid out in lines.
func (a *Assignment) move(given map[string]Input) (map[string][]byte, error) {
	if a.Folder == "" || a.Tool == "" {
		return nil, nil
	}
	files, contents := map[string][]byte{}, map[string]Content{}
	readers := map[string]Reader{}
	maps.Copy(readers, a.Readers)
	a.Readers = readers
	a.Readers[a.Tool] = func(_ context.Context, args map[string]string) Content { return contents[args["path"]] }
	for _, field := range slices.Sorted(maps.Keys(given)) {
		in := given[field]
		in.References = slices.Clone(in.References)
		for i, r := range in.References {
			if r.Attached == nil || len(r.Attached.Bytes) <= short || !utf8.Valid(r.Attached.Bytes) {
				continue
			}
			text := r.Attached.Bytes
			var lines bytes.Buffer // a record is saved as one line, and says the same in many
			if json.Indent(&lines, text, "", " ") == nil {
				text = lines.Bytes()
			}
			if !shown(text) {
				return nil, refuse(field, LongLine)
			}
			name := "input-" + digestOf(r.ID + " " + r.Attached.Revision + " " + r.Attached.Digest)[:16]
			at := a.Folder + "/" + name
			files[name], contents[at] = text, *r.Attached
			r.Attached, r.Reader, r.Args = nil, a.Tool, map[string]string{"path": at}
			in.References[i] = r
		}
		given[field] = in
	}
	return files, nil
}

var schemaID = regexp.MustCompile(`^urn:prifly:schema:[a-z_]+:([1-9][0-9]*)$`)

// format refers to a schema by its own $id, which holds its name and version. Without a
// right one the reference is malformed, so the job is refused.
func format(raw []byte, scope string) Reference {
	var s struct {
		ID string `json:"$id"`
	}
	_ = json.Unmarshal(raw, &s) // then the ID is ""
	r := Reference{Kind: "schema", ID: s.ID, Source: "factory", Authority: "governing", Scope: scope, Digest: digestOf(string(raw))}
	if version := schemaID.FindStringSubmatch(s.ID); version != nil {
		r.Revision = version[1]
	}
	r.Attached = &Content{Bytes: raw, Digest: r.Digest, Revision: r.Revision}
	return r
}

func digestOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// scope names the packet's fields that say what a job may use its tools for, and when it stops.
var scope = words("authority.allowed_actions authority.protected_surfaces authority.permissions authority.execution_allowance " +
	"authority.cancellation environment.restrictions assignment.stopping_conditions")

// pin renders the instructions, which are the texts and then the packet under heading, and
// pins them, the packet's references and tools, and the formats.
func pin(job string, texts []prompts.Text, heading string, p Packet, a Assignment, contents map[string]any) (Manifest, error) {
	if !a.Harness.right() {
		return Manifest{}, refuse("harness", Malformed)
	} else if !a.Fixtures.right() {
		return Manifest{}, refuse("fixtures", Malformed)
	}
	var text strings.Builder
	var modules []any
	for _, t := range texts {
		text.WriteString(t.Body + "\n")
		modules = append(modules, map[string]any{"name": t.Name, "digest": digestOf(t.Body)})
	}
	var lines bytes.Buffer // a harness shows its model nothing of a line that is too long
	if err := json.Indent(&lines, p.JSON, "", " "); err != nil {
		return Manifest{}, err
	}
	text.WriteString("# " + heading + "\n\n" + lines.String() + "\n")
	m := Manifest{Instructions: []byte(text.String())}

	artifacts, tools, readers, scopes, schemas := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	for name, field := range p.fields {
		tool := strings.HasPrefix(name, "tools.")
		switch {
		case tool && field.Text != "":
			tools[name] = field.Text
		case tool && field.Empty != "":
			tools[name] = field.Empty
		case slices.Contains(scope, name) && field.Empty != "":
			scopes[name+".empty"] = field.Empty // the reason isn't a rule
		case slices.Contains(scope, name):
			scopes[name] = field.Text
		}
		for i, r := range field.References {
			name, pinned := name+"."+strconv.Itoa(i+1), r.encode()
			if r.Reader != "" {
				readers[name] = map[string]any{"tool": r.Reader, "arguments": pinned["arguments"]}
			}
			for _, member := range words("text reader arguments") {
				delete(pinned, member)
			}
			artifacts[name] = pinned
			switch {
			case tool:
				tools[name] = pinned
			case strings.Contains(name, ".schema."): // only reports have one
				schemas[name] = pinned
			}
		}
	}
	section := func(digest *string, v map[string]any) map[string]any {
		b, err := store.Canonical(v)
		if err != nil {
			panic(err) // every value in it was encoded in the packet
		}
		*digest = digestOf(string(b))
		return v
	}
	top := map[string]any{"schema_version": 1, "job": job, "subject": nil,
		"harness": a.Harness.encode(), "fixtures": a.Fixtures.encode(),
		"prompt": section(&m.Sections.Prompt, map[string]any{"instructions": digestOf(text.String()), "texts": modules, "artifacts": artifacts}),
		"tool":   section(&m.Sections.Tool, map[string]any{"tools": tools, "readers": readers, "scope": scopes}),
		"output": section(&m.Sections.Output, map[string]any{"schemas": schemas, "contents": contents})}
	if job != pilotJob {
		top["subject"] = map[string]any{"id": a.Subject.ID, "revision": a.Subject.Revision, "digest": a.Subject.Digest}
	}
	b, err := store.Canonical(top)
	if err != nil {
		return Manifest{}, err
	}
	m.JSON, m.Digest = b, digestOf(string(b))
	m.checked = m.Digest
	switch {
	case a.Harness == nil:
		m.gap = refuse("harness", Missing)
	case a.Fixtures == nil:
		m.gap = refuse("fixtures", Missing)
	}
	return m, nil
}

// right reports whether p is missing or names something exact.
func (p *Pin) right() bool {
	return p == nil || flaw(p.ID) == "" && p.Revision > 0 && digestForm.MatchString(p.Digest)
}

// encode returns p's members, or nil if p is missing.
func (p *Pin) encode() any {
	if p == nil {
		return nil
	}
	return map[string]any{"id": p.ID, "revision": p.Revision, "digest": p.Digest}
}
