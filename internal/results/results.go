// Package results reads the bodies of a Worker's messages: its result, and the three
// reports of a Worker that can't go on. It refuses a body that is malformed or claims
// authority, and a result that is not from the job that was promised. An accepted result is
// well formed and from the right job. It is never evidence that the work is right.
package results

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/schemas/worker"
)

// Refusal says why a body was refused. It gives no detail, because a detail could quote
// the body.
type Refusal string

func (r Refusal) Error() string { return "worker message refused: " + string(r) }

const (
	NotResult     Refusal = "not_a_result"
	NotReport     Refusal = "not_a_report"
	WrongJob      Refusal = "wrong_job"
	WrongSubject  Refusal = "wrong_subject"
	WrongOutput   Refusal = "wrong_output"
	Malformed     Refusal = "malformed"
	BadLocalID    Refusal = "local_id"
	NoContents    Refusal = "no_contents_schema"
	WrongContents Refusal = "contents"
	// OtherContents is a registered contents schema that is not the promised one.
	OtherContents Refusal = "contents_schema"
)

// Promise is what Factory asked the attempt for. Job has the outer message's spelling.
type Promise struct {
	Job     string
	Subject attempts.Subject
	Output  string // the output manifest digest, as in attempts.Manifests
	// Contents is the SHA-256 of the contents schema that the attempt was given, in hex.
	Contents string
}

// Body is a result's body, as schemas/worker/result_body.1.json defines it.
type Body struct {
	SchemaVersion int             `json:"schema_version"`
	Artifacts     []Artifact      `json:"artifacts"`
	Evidence      []Evidence      `json:"evidence"`
	Findings      []Finding       `json:"findings"`
	Usage         Usage           `json:"usage"`
	Limitations   []string        `json:"limitations"`
	Contents      json.RawMessage `json:"contents"`
}

// Artifact gives an artifact reference a local ID.
type Artifact struct {
	ID  string `json:"id"`
	Ref struct {
		Digest      string `json:"digest"`
		Size        int64  `json:"size"`
		MediaType   string `json:"media_type"`
		Location    string `json:"location"`
		Access      string `json:"access"`
		Requirement string `json:"requirement"`
		Retention   string `json:"retention"`
	} `json:"artifact"`
}

// Evidence is one statement and the Worker's own account of where it comes from.
type Evidence struct {
	ID         string   `json:"id"`
	Statement  string   `json:"statement"`
	Basis      string   `json:"basis"`
	Source     string   `json:"source"`
	ObservedAt string   `json:"observed_at"`
	Artifacts  []string `json:"artifacts"` // local IDs
}

// Finding is a proposed Finding. It is not a stored one and has no record ID.
type Finding struct {
	ID       string `json:"id"`
	Proposal string `json:"proposal"`
	Claim    string `json:"claim"`
	Violated []struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
	} `json:"violated"`
	Scenario string   `json:"scenario"`
	Evidence []string `json:"evidence"` // local IDs
	Severity struct {
		Assessment string `json:"assessment"`
		Reason     string `json:"reason"`
	} `json:"severity"`
	Impact   string   `json:"impact"`
	Affected []string `json:"affected"`
}

// Usage is what the Worker observed. Nil is UNKNOWN, never zero.
type Usage struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	WallSeconds  *int64 `json:"wall_seconds"`
}

// Result is an accepted body.
type Result struct {
	Body
	Digest [sha256.Size]byte // of the body's exact bytes
	// Test reports that the contents were checked against a test schema only.
	Test bool
}

// Registry holds the contents schema of each job that has one. The zero Registry is empty.
type Registry struct{ jobs map[string]contents }

type contents struct {
	schema *jsonschema.Schema
	raw    []byte
	test   bool
}

// Contents returns the exact bytes of job's contents schema, nil if it has none, and whether
// it is a test schema. The caller must not change them.
func (r *Registry) Contents(job string) (schema []byte, test bool) {
	c := r.jobs[job]
	return c.raw, c.test
}

// Register sets the contents schema of job, once. A test schema stands in until the job's
// own schema exists. The schema is read as draft 2020-12, reaches no other file, and must
// have the closed form: each value has one type, fixed values, or a $ref to
// "#/$defs/<name>" with no "%" or "/" in the name; each object has additionalProperties
// false; each array has items. "number", patternProperties and prefixItems are not in that
// form. A refused schema changes nothing. Register every schema before the first Parse.
func (r *Registry) Register(job string, schema []byte, test bool) error {
	if _, ok := r.jobs[job]; ok {
		return fmt.Errorf("job %+q already has a contents schema", job)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return fmt.Errorf("contents schema of job %+q: %w", job, err)
	}
	if !closed(doc) {
		return fmt.Errorf("contents schema of job %+q is not in the closed form that Register describes", job)
	}
	s, err := compile(doc)
	if err != nil {
		return fmt.Errorf("contents schema of job %+q: %w", job, err)
	}
	if r.jobs == nil {
		r.jobs = map[string]contents{}
	}
	r.jobs[job] = contents{s, bytes.Clone(schema), test}
	return nil
}

// A "%" could hide a "/", and so a place that closed doesn't look at.
var localRef = regexp.MustCompile(`^#/\$defs/[^/%]+$`)

// closed reports whether the schema node, and every schema below it that describes a
// member, an item or a definition, has the form that Register describes. It passes over
// the other keywords, such as allOf and if, because they can only refuse more. An older
// draft would ignore some of these keywords, so none of these schemas may name one.
func closed(node any) bool {
	s, _ := node.(map[string]any) // true and false describe nothing, and fail below
	draft, named := s["$schema"]
	if named && draft != "https://json-schema.org/draft/2020-12/schema" || s["patternProperties"] != nil || s["prefixItems"] != nil {
		return false
	}
	for _, key := range []string{"properties", "$defs"} {
		below, _ := s[key].(map[string]any)
		for _, n := range below {
			if !closed(n) {
				return false
			}
		}
	}
	switch s["type"] {
	case "object":
		return s["additionalProperties"] == false
	case "array":
		return closed(s["items"])
	case "string", "integer", "boolean", "null":
		return true
	}
	ref, _ := s["$ref"].(string)
	_, fixed := s["const"] // it may be null
	return localRef.MatchString(ref) || fixed || s["enum"] != nil
}

// Parse reads the body of m, a message that attempts.Decide accepted, as the result that
// p promises. Every error is a Refusal.
func (r *Registry) Parse(p Promise, m attempts.Message) (Result, error) {
	switch {
	case m.Kind != attempts.Result:
		return Result{}, NotResult
	case m.Job != p.Job:
		return Result{}, WrongJob
	case m.Subject != p.Subject:
		return Result{}, WrongSubject
	case m.Manifests.Output != p.Output:
		return Result{}, WrongOutput
	}
	b, err := read[Body](m.Body, bodySchema)
	if err != nil {
		return Result{}, err
	}
	c, ok := r.jobs[p.Job]
	sum := sha256.Sum256(c.raw)
	switch {
	case !b.resolves():
		return Result{}, BadLocalID
	case !ok:
		return Result{}, NoContents
	case hex.EncodeToString(sum[:]) != p.Contents:
		return Result{}, OtherContents
	case !valid(c.schema, b.Contents):
		return Result{}, WrongContents
	}
	return Result{Body: b, Digest: sha256.Sum256(m.Body), Test: c.test}, nil
}

// Wrong says what is wrong with the form of a result's body, for the Worker that is to repair it, or "" if nothing
// is. Of a job without a contents schema only the common body is checked. What it says is at most detail bytes.
func (r *Registry) Wrong(m attempts.Message) string {
	b, err := read[Body](m.Body, bodySchema)
	switch c, ok := r.jobs[m.Job]; {
	case err != nil:
		var v Body
		if e := json.Unmarshal(m.Body, &v); e != nil {
			return short(e.Error())
		}
		if e := check(bodySchema, m.Body); e != nil {
			return where("", e)
		}
		return `an object repeats a member's name, or a number isn't a whole one of at most 64 bits`
	case !b.resolves():
		return "a local ID is given twice, or a reference names no item of the right sort"
	case ok && !valid(c.schema, b.Contents):
		return where("/contents", check(c.schema, b.Contents))
	}
	return ""
}

const detail = 1000

func short(s string) string { return strings.ToValidUTF8(s[:min(len(s), detail)], "") }

// where names the places that a schema refuses, below the place at.
func where(at string, err error) string {
	var v *jsonschema.ValidationError
	if !errors.As(err, &v) {
		return short(fmt.Sprint(err))
	}
	var all []string
	var walk func(*jsonschema.ValidationError)
	walk = func(v *jsonschema.ValidationError) {
		for _, c := range v.Causes {
			walk(c)
		}
		if len(v.Causes) == 0 {
			all = append(all, strings.Replace(v.Error(), "at '", "at '"+at, 1))
		}
	}
	walk(v)
	return short(strings.Join(all, "; "))
}

// read reads a body that s describes. Every error is a Refusal. The members of a result's
// contents are not checked here, except that none is repeated.
func read[T any](raw []byte, s *jsonschema.Schema) (T, error) {
	// plain comes before the schema check, because the schema library would expand a
	// number like 1e999999999.
	var b, none T
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if json.Unmarshal(raw, &b) != nil || !plain(d) || !valid(s, raw) {
		return none, Malformed
	}
	return b, nil
}

// plain reads one value of valid JSON and reports whether no object in it, at any depth,
// repeats a member name, and every number in it is an integer of at most 64 bits and not
// written "-0": the only form a record holds.
func plain(d *json.Decoder) bool {
	token, _ := d.Token()
	switch v := token.(type) {
	case json.Number:
		_, err := v.Int64()
		return err == nil && v != "-0"
	case json.Delim:
		for seen := map[any]bool{}; d.More(); {
			if v == '{' {
				name, _ := d.Token()
				if seen[name] {
					return false
				}
				seen[name] = true
			}
			if !plain(d) {
				return false
			}
		}
		d.Token() // the closing delimiter
	}
	return true
}

// resolves reports whether every local ID is given once, and every reference names an item
// of the right sort.
func (b Body) resolves() bool {
	sort := map[string]string{}
	give := func(id, of string) bool {
		_, taken := sort[id]
		sort[id] = of
		return !taken
	}
	ok := true
	for _, a := range b.Artifacts {
		ok = give(a.ID, "artifact") && ok
	}
	for _, e := range b.Evidence {
		ok = give(e.ID, "evidence") && ok
		for _, id := range e.Artifacts {
			ok = ok && sort[id] == "artifact"
		}
	}
	for _, f := range b.Findings {
		ok = give(f.ID, "finding") && ok
		for _, id := range f.Evidence {
			ok = ok && sort[id] == "evidence"
		}
	}
	return ok
}

func valid(s *jsonschema.Schema, raw []byte) bool {
	return check(s, raw) == nil
}

func check(s *jsonschema.Schema, raw []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return s.Validate(doc)
}

func compile(doc any) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.UseLoader(jsonschema.SchemeURLLoader{}) // it loads nothing: no file, no network
	if err := c.AddResource("schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("schema.json")
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// load compiles a schema of this repository. It runs at package start, so a broken schema
// stops the program there.
func load(name string) *jsonschema.Schema {
	return must(compile(must(jsonschema.UnmarshalJSON(bytes.NewReader(must(worker.Files.ReadFile(name)))))))
}

var bodySchema = load("result_body.1.json")
