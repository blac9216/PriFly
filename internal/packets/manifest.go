package packets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/prompts"
	"github.com/blac9216/PriFly/schemas/worker"
)

// WrongSubject is a subject that the packet doesn't name.
const WrongSubject Reason = "not_the_assigned_subject"

// Assignment is what one attempt's manifest is built from.
type Assignment struct {
	// Subject is the record revision that the job works on. assignment.subject must name it.
	Subject attempts.Subject
	// Given, Readers and Limit are as for ForJob. The formats of the job's answers are not
	// given: Build adds them as io.result.schema and the schema of each of the three reports.
	Given   map[string]Input
	Readers map[string]Reader
	Limit   int
}

// Manifest says what one attempt is given. So far it only has the instructions: the second part
// of #534 adds what they are pinned by. Nothing may start a real Worker from it.
type Manifest struct {
	// Instructions is the exact text that the Worker or Pilot is started with.
	Instructions []byte
}

// reports holds the reports whose formats this repository defines, with their files.
var reports = map[string]string{"result": "result_body.1.json", "context_request": "context_request.1.json",
	"blocker": "blocker.1.json", "contract_error": "contract_error.1.json"}

// Build puts together the instructions of the job that planning bundles call name. The same
// assignment always gives the same bytes. A job whose contents schema formats doesn't hold is
// not refused.
func Build(ctx context.Context, name string, a Assignment, formats *results.Registry) (Manifest, error) {
	j, err := prompts.ForJob(name)
	if err != nil {
		return Manifest{}, refuse("job", Undeclared)
	}
	given := map[string]Input{}
	maps.Copy(given, a.Given)
	for _, report := range slices.Sorted(maps.Keys(reports)) {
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
	if raw, _ := formats.Contents(name); raw != nil {
		r := format(raw, "the member contents of that body")
		given["io.result.schema"] = Input{References: append(given["io.result.schema"].References, r)}
	}
	p, err := ForJob(ctx, name, given, a.Readers, a.Limit)
	if err != nil {
		return Manifest{}, err
	}
	if !slices.ContainsFunc(p.fields["assignment.subject"].References, func(r Resolved) bool {
		return r.ID == a.Subject.ID && r.Revision == strconv.FormatInt(a.Subject.Revision, 10) && r.Digest == a.Subject.Digest
	}) {
		return Manifest{}, refuse("assignment.subject", WrongSubject)
	}
	return Manifest{render([]prompts.Text{j.Shared, j.Role, j.Module}, "job_context", p)}, nil
}

// BuildForPilot does the same for Pilot, which has no subject and returns no result. The
// caller gives the format of each of its reports.
func BuildForPilot(ctx context.Context, a Assignment) (Manifest, error) {
	p, err := ForPilot(ctx, a.Given, a.Readers, a.Limit)
	if err != nil {
		return Manifest{}, err
	}
	return Manifest{render([]prompts.Text{prompts.ForPilot().Text}, "pilot_context", p)}, nil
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

// render returns the instructions, which are the texts and then the packet under heading.
func render(texts []prompts.Text, heading string, p Packet) []byte {
	var text strings.Builder
	for _, t := range texts {
		text.WriteString(t.Body + "\n")
	}
	text.WriteString("# " + heading + "\n\n" + string(p.JSON) + "\n")
	return []byte(text.String())
}
