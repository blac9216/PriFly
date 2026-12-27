package packets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/prompts"
)

const (
	pilot    = "pilot"
	reviewer = "reviewer.implementation/v1"
	plenty   = 1 << 20
)

var everyone = append(prompts.Jobs(), pilot)

// groups lists the fields of the groups that the job table does not name. An @ marks a field
// that holds references, and a ? one that may be empty.
var groups = map[string]string{
	"identity":      "factory project attempt run generation snapshot",
	"assignment":    "@subject goal scope exclusions? deliverable success_conditions stopping_conditions parent_scope?",
	"authority":     "@release @delegation? phase allowed_actions protected_surfaces? execution_allowance cancellation",
	"inputs.common": "@governing @vocabulary? @repository_instructions? @evaluations",
	"environment": "@dependency_manifests? roots baseline_and_head expected_state output_locations runtime services? " +
		"restrictions",
	"continuation": "@checkpoints @evidence? @current_subject completed_work unresolved_requests? remaining_allowance changes?",
	"io.result":    "@schema @example destination receipt", "io.context_request": "@schema @example destination receipt",
	"io.blocker": "@schema @example destination receipt", "io.submission_status": "@schema @example destination receipt",
	"io.contract_error": "@schema @example destination receipt",
}

var pilotGroups = map[string]string{
	"identity": "session factory", "authority": "permissions",
	"inputs":          "@orientation @intake? @project_baseline? @attention? @review_package? @owner_action?",
	"io.registration": "@schema @example destination receipt", "io.orientation": "@schema @example destination receipt",
	"io.status": "@schema @example destination receipt",
}

// emptiable lists the further fields that one job may be given empty.
var emptiable = map[string]string{
	"implementer.implementation/v1":           "dependency_versions pr_template",
	"implementer.current-correction/v1":       "dependency_versions pr_template",
	reviewer:                                  "prior_reviews correction_responses finding_set roots baseline_and_head expected_state",
	"rebaser.semantic-conflict-correction/v1": "prior_review",
	"validator.target-execution/v1":           "evaluations fixture_and_secret_handles roots baseline_and_head expected_state",
}

const tool = "@input @output category purpose effects invocation errors"

func digest(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }

// a source holds content by ID and gives it through the reader called read.
type source map[string]Content

func (s source) readers() map[string]Reader {
	return map[string]Reader{"read": func(_ context.Context, args map[string]string) Content { return s[args["id"]] }}
}

// scenario is a complete set of inputs, and the fields of each of its groups.
type scenario struct {
	who    string
	given  map[string]Fields
	fields map[string]string
	source source
}

// complete makes up every input of who. References in an inputs group and in continuation
// go through the reader; the others are attached.
func complete(t *testing.T, who string) scenario {
	t.Helper()
	s := scenario{who, map[string]Fields{}, maps.Clone(groups), source{}}
	kinds := pilotTools
	if who == pilot {
		s.fields = maps.Clone(pilotGroups)
	} else {
		j, err := prompts.ForJob(who)
		if err != nil {
			t.Fatal(err)
		}
		s.fields["inputs.task"] = "@" + strings.Join(j.Inputs, " @")
		kinds = append(j.Tools, "ContextRead")
	}
	for i, kind := range kinds {
		name := fmt.Sprintf("tool_%d", i)
		if i == len(kinds)-1 {
			name = "read"
		}
		s.fields["tools."+name] = tool
		defer func() { s.given["tools."+name]["category"] = Field{Text: kind} }()
	}
	for name, fields := range s.fields {
		s.given[name] = Fields{}
		for _, f := range strings.Fields(fields) {
			f, isRef := strings.CutPrefix(strings.TrimSuffix(f, "?"), "@")
			s.given[name][f] = Field{Text: "made-up " + f}
			if isRef {
				read := strings.HasPrefix(name, "inputs") || name == "continuation"
				s.given[name][f] = Field{References: []Reference{s.source.reference(name+"."+f, read)}}
			}
		}
		if strings.HasPrefix(name, "io.") {
			s.given[name]["destination"] = Field{Text: "read"}
		}
	}
	return s
}

func (s source) reference(id string, read bool) Reference {
	b := []byte("content of " + id + " with ${x} and {{x}}")
	c := Content{Bytes: b, Digest: digest(b), Revision: "3"}
	r := Reference{Kind: "record", ID: id, Source: "factory", Authority: "governing", Scope: "all of it", Revision: "3", Digest: c.Digest}
	if s[id] = c; read {
		r.Reader, r.Args = "read", map[string]string{"id": id}
	} else {
		r.Attached = &c
	}
	return r
}

func (s scenario) build(limit int) (Packet, error) {
	if s.who == pilot {
		return ForPilot(context.Background(), s.given, s.source.readers(), limit)
	}
	return ForJob(context.Background(), s.who, s.given, s.source.readers(), limit)
}

// refused fails unless s is refused for why, naming input.
func (s scenario) refused(t *testing.T, input string, why Reason) {
	t.Helper()
	p, err := s.build(plenty)
	var r *Refusal
	if !errors.As(err, &r) || *r != (Refusal{input, why}) || p.JSON != nil {
		t.Errorf("%s: got %v, want %s refused as %s", s.who, err, input, why)
	}
}

// documented returns the group names of the document's table that starts with header.
func documented(t *testing.T, header string) []string {
	t.Helper()
	doc, err := os.ReadFile("../../docs/reference/worker-prompts.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(doc), header)
	table, _, _ = strings.Cut(table, "\n\n")
	var names []string
	for _, m := range regexp.MustCompile("(?m)^\\| (`[^|]*`) \\|").FindAllStringSubmatch(table, -1) {
		names = append(names, strings.Split(strings.Trim(m[1], "`"), "`, `")...)
	}
	return names
}

func TestCompletePackets(t *testing.T) {
	for _, who := range everyone {
		s := complete(t, who)
		p, err := s.build(plenty)
		if err != nil {
			t.Fatal(who, err)
		}
		if again, _ := complete(t, who).build(plenty); !bytes.Equal(p.JSON, again.JSON) {
			t.Error(who, "gave other bytes the second time")
		}
		var top map[string]map[string]json.RawMessage
		if err := json.Unmarshal(p.JSON, &top); err != nil {
			t.Fatal(err)
		}
		want := documented(t, "| Field | Required supplied meaning |")
		if who == pilot {
			want = append(documented(t, "| Pilot context | Supplied content and use |"), "references")
		}
		if who != pilot && len(want) != 10 || who == pilot && len(want) != 11 {
			t.Fatalf("the document's table has %d groups", len(want))
		}
		for _, name := range want {
			outer, inner, nested := strings.Cut(name, ".")
			if len(top[outer]) == 0 || nested && top[outer][inner] == nil {
				t.Errorf("%s: no group %s", who, name)
			}
		}
		used := 0
		for name, fields := range s.fields {
			for _, f := range strings.Fields(fields) {
				f, isRef := strings.CutPrefix(strings.TrimSuffix(f, "?"), "@")
				v, place := p.Groups[name][f], name+"."+f
				if !isRef {
					if v.Text != s.given[name][f].Text {
						t.Errorf("%s: %s holds %q", who, place, v.Text)
					}
					continue
				}
				used++
				r, content := p.References[v.References[0]], s.source[place]
				if r.ID != place || r.Digest != content.Digest || r.Reader == "" && r.Content != string(content.Bytes) ||
					r.Reader != "" && r.Args["id"] != place {
					t.Errorf("%s: %s resolved to %+v", who, place, r)
				}
			}
		}
		if used != len(p.References) {
			t.Errorf("%s: %d references, want %d", who, len(p.References), used)
		}
		stated := p.Groups["identity"]["digest"].Text
		if digest(bytes.Replace(p.JSON, []byte(`"digest":{"text":"`+stated+`"},`), nil, 1)) != stated {
			t.Error(who, "states a digest that is not the packet's")
		}
	}
}

// TestEveryField removes each field and each group of every packet, then marks each field
// empty with a reason and without one, and adds a credential to each group.
func TestEveryField(t *testing.T) {
	for _, who := range everyone {
		for name, fields := range complete(t, who).fields {
			s := complete(t, who)
			delete(s.given, name)
			if kind, isTool := complete(t, who).given[name]["category"]; isTool {
				s.refused(t, "tools."+kind.Text, Missing)
			} else {
				s.refused(t, name, Missing)
			}
			for _, extra := range []string{"token", "secret", "producer_transcript"} {
				s = complete(t, who)
				s.given[name][extra] = Field{Text: "x"}
				s.refused(t, name+"."+extra, Undeclared)
			}
			for _, f := range strings.Fields(fields) {
				bare := strings.Trim(f, "@?")
				place := name + "." + bare
				s := complete(t, who)
				delete(s.given[name], bare)
				s.refused(t, place, Missing)
				s.given[name][bare] = Field{Empty: " "}
				s.refused(t, place, NoReason)
				s.given[name][bare] = Field{Empty: "there is none", References: []Reference{}}
				if strings.HasSuffix(f, "?") || slices.Contains(strings.Fields(emptiable[who]), bare) {
					if p, err := s.build(plenty); err != nil || p.Groups[name][bare].Empty != "there is none" {
						t.Errorf("%s: %s may be empty, got %v", who, place, err)
					}
				} else {
					s.refused(t, place, NotEmptiable)
				}
			}
		}
	}
}

// TestContentIsTheAssignedOne spoils one reference in each kind of place, and what its reader says.
func TestContentIsTheAssignedOne(t *testing.T) {
	short := func(c *Content) { c.Bytes = c.Bytes[:len(c.Bytes)-1] }
	for _, place := range []string{"inputs.common.governing", "inputs.task.diff", "authority.release", "authority.delegation",
		"assignment.subject", "environment.dependency_manifests", "continuation.checkpoints", "io.result.schema", "tools.read.input"} {
		for name, c := range map[string]struct {
			why   Reason
			spoil func(*Content)
		}{
			"short":             {Truncated, short},
			"nothing":           {Truncated, func(c *Content) { c.Bytes = nil }},
			"no digest":         {Truncated, func(c *Content) { c.Digest = "" }},
			"other content":     {WrongDigest, func(c *Content) { short(c); c.Digest = digest(c.Bytes) }},
			"another revision":  {WrongRevision, func(c *Content) { c.Revision = "4" }},
			"no revision":       {WrongRevision, func(c *Content) { c.Revision = "" }},
			"unavailable":       {Unavailable, func(c *Content) { c.Unavailable = true }},
			"unavailable, bare": {Unavailable, func(c *Content) { *c = Content{Unavailable: true} }},
		} {
			s := complete(t, reviewer)
			group, field := place[:strings.LastIndex(place, ".")], place[strings.LastIndex(place, ".")+1:]
			r := &s.given[group][field].References[0]
			if r.Attached != nil {
				c.spoil(r.Attached)
			} else {
				content := s.source[place]
				c.spoil(&content)
				s.source[place] = content
			}
			t.Run(place+" "+name, func(t *testing.T) { s.refused(t, place, c.why) })
		}
	}
}

// TestReferenceForm changes one attached and one read reference.
func TestReferenceForm(t *testing.T) {
	commit := strings.Repeat("a1", 20)
	for name, c := range map[string]struct {
		why    Reason
		change func(attached, read *Reference)
	}{
		"both":            {Malformed, func(a, _ *Reference) { a.Reader = "read" }},
		"args, no reader": {Malformed, func(a, _ *Reference) { a.Args = map[string]string{"id": "x"} }},
		"neither":         {Malformed, func(a, _ *Reference) { a.Attached = nil }},
		"no kind":         {Malformed, func(a, _ *Reference) { a.Kind = "" }},
		"no ID":           {Malformed, func(a, _ *Reference) { a.ID = "" }},
		"no source":       {Malformed, func(a, _ *Reference) { a.Source = "" }},
		"no scope":        {Malformed, func(a, _ *Reference) { a.Scope = " " }},
		"other authority": {Malformed, func(a, _ *Reference) { a.Authority = "Governing" }},
		"no revision":     {Malformed, func(a, _ *Reference) { a.Revision, a.Attached.Revision = "", "" }},
		"no digest":       {Malformed, func(a, _ *Reference) { a.Digest = "" }},
		"short digest":    {Malformed, func(a, _ *Reference) { a.Digest = a.Digest[1:] }},
		"short commit":    {Malformed, func(a, _ *Reference) { a.Revision, a.Commit, a.Attached.Revision = "", "a1", "a1" }},
		"two identities":  {Malformed, func(a, _ *Reference) { a.Commit = commit }},
		"other commit":    {WrongRevision, func(a, _ *Reference) { a.Revision, a.Commit = "", commit }},
		"commit alone":    {"", func(a, _ *Reference) { a.Revision, a.Digest, a.Commit, a.Attached.Revision = "", "", commit, commit }},
		"commit, digest": {WrongDigest, func(a, _ *Reference) {
			*a = Reference{a.Kind, a.ID, a.Source, "evidence", a.Scope, "", commit, commit + commit[:24], &Content{a.Attached.Bytes, a.Digest, commit, false}, "", nil}
		}},
		"unknown reader": {Unresolved, func(_, r *Reference) { r.Reader = "reader" }},
		"binary": {NotText, func(a, _ *Reference) {
			b := []byte{0xff}
			a.Attached.Bytes, a.Attached.Digest, a.Digest = b, digest(b), digest(b)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, place := complete(t, reviewer), "assignment.subject"
			if name == "unknown reader" {
				place = "inputs.task.diff"
			}
			c.change(&s.given["assignment"]["subject"].References[0], &s.given["inputs.task"]["diff"].References[0])
			if c.why != "" {
				s.refused(t, place, c.why)
			} else if _, err := s.build(plenty); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestSizeLimit(t *testing.T) {
	for _, who := range everyone {
		s := complete(t, who)
		p, err := s.build(plenty)
		if err != nil {
			t.Fatal(err)
		}
		for limit, why := range map[int]Reason{0: NoLimit, -1: NoLimit, len(p.JSON) - 1: TooLarge} {
			if got, err := s.build(limit); err == nil || *err.(*Refusal) != (Refusal{"packet", why}) || got.JSON != nil {
				t.Errorf("%s: limit %d gave %v, want %s", who, limit, err, why)
			}
		}
		if got, err := s.build(len(p.JSON)); err != nil || !bytes.Equal(got.JSON, p.JSON) {
			t.Error(who, "the exact size was refused:", err)
		}
	}
}

func TestTools(t *testing.T) {
	for name, c := range map[string]struct {
		input  string
		why    Reason
		change func(map[string]Fields)
	}{
		"kind of another job": {"tools.read.category", Undeclared, func(g map[string]Fields) { g["tools.read"]["category"] = Field{Text: "RepositoryWrite"} }},
		"a category as name":  {"tools.ContextRead", Unresolved, func(g map[string]Fields) { g["tools.ContextRead"] = g["tools.read"] }},
		"a needed one is unavailable": {"tools.CheckRun", Missing, func(g map[string]Fields) {
			g["tools.tool_1"] = Fields{"category": {Text: "CheckRun"}, "purpose": {Text: "x"}, "unavailable": {Empty: "not installed"}}
		}},
		"unavailable, no reason": {"tools.tool_1.unavailable", Malformed, func(g map[string]Fields) {
			g["tools.tool_1"] = Fields{"category": {Text: "CheckRun"}, "purpose": {Text: "x"}, "unavailable": {Text: "x"}}
		}},
		"reader that is no tool": {"continuation.checkpoints.1", Unresolved, func(g map[string]Fields) {
			g["tools.other"] = g["tools.read"]
			delete(g, "tools.read")
			for _, r := range reports {
				g["io."+r]["destination"] = Field{Text: "/out/x"}
			}
		}},
		"unknown destination": {"io.result.destination", Unresolved, func(g map[string]Fields) { g["io.result"]["destination"] = Field{Text: "submit"} }},
		"unknown group":       {"references", Undeclared, func(g map[string]Fields) { g["references"] = Fields{} }},
	} {
		s := complete(t, reviewer)
		c.change(s.given)
		t.Run(name, func(t *testing.T) { s.refused(t, c.input, c.why) })
	}
	s := complete(t, reviewer)
	s.given["continuation"] = Fields{"none": {Empty: "first attempt"}}
	s.given["tools.extra"] = Fields{"category": {Text: "CheckRun"}, "purpose": {Text: "x"}, "unavailable": {Empty: "not installed"}}
	if _, err := s.build(plenty); err != nil {
		t.Error(err)
	}
	if _, err := ForJob(context.Background(), "implement.new/v2", nil, nil, plenty); err == nil {
		t.Error("an unknown job was accepted")
	}
}

// eachText puts value into one text of who's inputs at a time, of a reference its first n texts,
// and calls check with the scenario and the name of the input.
func eachText(t *testing.T, who, value string, n int, check func(s scenario, place string)) {
	for name, fields := range complete(t, who).given {
		for field, f := range fields {
			for i := range max(1, n*len(f.References)) {
				s := complete(t, who)
				f := s.given[name][field]
				if f.References == nil {
					f.Text = value
				} else {
					r := &f.References[0]
					if r.Attached == nil {
						r.Args["more"] = "x"
					}
					texts := []*string{&r.Kind, &r.ID, &r.Source, &r.Authority, &r.Scope, &r.Revision, &r.Digest, &r.Reader, &r.Commit}
					if i < len(texts) {
						*texts[i] = value
					} else if r.Attached != nil {
						r.Attached.Bytes = []byte(value)
						r.Attached.Digest = digest(r.Attached.Bytes)
						r.Digest = r.Attached.Digest
					} else {
						r.Args["more"] = value
					}
				}
				s.given[name][field] = f
				check(s, name+"."+field)
			}
		}
	}
}

func TestPlaceholders(t *testing.T) {
	for _, value := range []string{"a ${name}", "{{x}}"} {
		for _, who := range everyone {
			eachText(t, who, value, 6, func(s scenario, place string) { s.refused(t, place, Placeholder) })
		}
		s := complete(t, reviewer)
		s.given["inputs.task"]["diff"].References[0].Args["id"] = value
		s.refused(t, "inputs.task.diff", Placeholder)
		s = complete(t, reviewer)
		s.given["inputs.task"]["prior_reviews"] = Field{Empty: value}
		s.refused(t, "inputs.task.prior_reviews", Placeholder)
	}
	for _, who := range prompts.Jobs() {
		j, _ := prompts.ForJob(who)
		if why := flaw(j.Shared.Body, j.Role.Body, j.Module.Body, prompts.ForPilot().Text.Body); why != "" {
			t.Errorf("a text of %s has a %s", who, why)
		}
	}
}

// TestNoSecretGetsIn hands an attempt's secret in at every place that takes a value.
func TestNoSecretGetsIn(t *testing.T) {
	made, _ := attempts.Bind(attempts.Identity{}, time.Time{})
	secret := string(made.Bytes())
	hidden := func(s scenario, place string) {
		p, err := s.build(plenty)
		if err == nil || p.JSON != nil {
			t.Errorf("%s: %s took the secret", s.who, place)
			return
		}
		for _, form := range []string{secret, fmt.Sprintf("%q", secret), fmt.Sprintf("%x", secret)} {
			if strings.Contains(err.Error(), strings.Trim(form, `"`)) {
				t.Errorf("%s: the refusal of %s shows the secret", s.who, place)
			}
		}
	}
	for _, who := range everyone {
		eachText(t, who, secret, 10, hidden)
		for name := range complete(t, who).given {
			s := complete(t, who)
			s.given[name][secret] = Field{Text: "x"}
			hidden(s, name)
		}
		for _, name := range []string{secret, "tools." + secret} {
			s := complete(t, who)
			s.given[name] = s.given["tools.read"]
			hidden(s, "a group's name")
		}
	}
}
