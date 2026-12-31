package packets

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/prompts"
)

const (
	pilot    = "Pilot"
	reviewer = "reviewer.implementation/v1"
)

// emptiable is the lists of #568 and #533: what each may be given empty, by the field's last name.
var emptiable = map[string]string{
	"implementer.implementation/v1":           always + "dependency_versions pr_template size_exception size_statement",
	"implementer.current-correction/v1":       always + "dependency_versions pr_template",
	reviewer:                                  always + "prior_reviews correction_responses finding_set expected_state",
	"rebaser.semantic-conflict-correction/v1": always + "prior_review",
	"validator.target-execution/v1":           always + "evaluations fixture_and_secret_handles roots baseline_and_head expected_state",
	pilot:                                     "intake project_baseline attention review_package owner_action question waiting_work age owner_actions",
}

const always = "vocabulary repository_instructions exclusions parent_scope delegation protected_surfaces " +
	"dependency_manifests services evidence unresolved_requests changes "

const report = "@schema @example destination receipt"

// outside lists the fields outside the inputs, by group. An @ marks one that holds references.
var outside = map[string]string{
	"identity":     "factory project job_id attempt run generation snapshot",
	"assignment":   "@subject goal scope exclusions deliverable success_conditions stopping_conditions parent_scope",
	"authority":    "@release @delegation phase allowed_actions protected_surfaces execution_allowance cancellation",
	"environment":  "@dependency_manifests roots baseline_and_head expected_state output_locations runtime services restrictions",
	"continuation": "@checkpoints @evidence @current_subject completed_work unresolved_requests remaining_allowance changes",
	"io.result":    report, "io.context_request": report, "io.blocker": report, "io.submission_status": report, "io.contract_error": report,
}

var outsidePilot = map[string]string{"identity": "session factory", "authority": "permissions", "inputs.attention": "@question @owner_actions waiting_work age",
	"io.registration": report, "io.orientation": report, "io.status": report}

var contents = map[string]Content{} // what the reader called records holds, by ID

var inAttempt = context.WithValue(context.Background(), attempt{}, true)

// The reader called records answers only in the attempt's context. The same one called
// not_given is no tool of the job.
var records = map[string]Reader{"records": func(ctx context.Context, args map[string]string) Content {
	if ctx.Value(attempt{}) == nil {
		return Content{Unavailable: true}
	}
	return contents[args["first"]+args["rest"]]
}}

func init() { records["not_given"] = records["records"] }

// about returns a reference to content of its own, through the reader for every second one.
func about(id string, n int) Reference {
	text := strings.Repeat("content of "+id+", with ${x} and {{x}}\n", 10)
	c := Content{Bytes: []byte(text), Digest: digestOf(text), Revision: "3"}
	contents[id] = c
	r := Reference{Kind: "record", ID: id, Source: "factory", Authority: "governing", Scope: "all of it", Revision: "3", Digest: c.Digest, Attached: &c}
	if n%2 == 0 {
		r.Attached, r.Reader, r.Args = nil, "records", map[string]string{"first": id[:1], "rest": id[1:]}
	}
	return r
}

const pilotKinds = "session_registration orientation query intake_write work_request action_preparation status"

// toolFor names the tool of the category kinds[i]. The last one is the reader.
func toolFor(kinds []string, i int) string {
	if i == len(kinds)-1 {
		return "records"
	}
	return "tool_" + strconv.Itoa(i)
}

// complete returns everything that who must be given.
func complete(t *testing.T, who string) map[string]Input {
	t.Helper()
	kinds, names := strings.Fields(pilotKinds), []string{"inputs.orientation", "inputs.intake", "inputs.project_baseline", "inputs.attention",
		"inputs.review_package", "inputs.owner_action"}
	if who != pilot {
		names = []string{"inputs.common.governing", "inputs.common.vocabulary", "inputs.common.repository_instructions",
			"inputs.common.evaluations"}
		j, err := prompts.ForJob(who)
		if err != nil {
			t.Fatal(err)
		}
		kinds = append(j.Tools, "ContextRead")
		for _, name := range j.Inputs {
			names = append(names, "inputs.task."+name)
		}
	}
	groups, given := maps.Clone(outside), map[string]Input{}
	if who == pilot {
		groups = maps.Clone(outsidePilot)
	}
	if who == newWork {
		groups["io.progress"], groups["inputs.task.implementation_envelope"] = report, "change_size_limit size_exception size_statement"
	}
	for i := range kinds {
		groups["tools."+toolFor(kinds, i)] = "@input @output category exposed_name need purpose effects invocation errors"
	}
	for _, group := range slices.Sorted(maps.Keys(groups)) { // so that each run gives the same
		for _, f := range strings.Fields(groups[group]) {
			if name, ok := strings.CutPrefix(f, "@"); ok {
				names = append(names, group+"."+name)
			} else {
				given[group+"."+f] = Input{Text: strings.Repeat("größe <"+group+"."+f+"> ", 20)}
			}
		}
	}
	for i, kind := range kinds {
		given["tools."+toolFor(kinds, i)+".category"] = Input{Text: kind}
		given["tools."+toolFor(kinds, i)+".need"] = Input{Text: []string{"required", "optional"}[i%2]}
	}
	for _, name := range strings.Fields("result context_request blocker submission_status contract_error registration orientation status progress") {
		if name = "io." + name + ".destination"; given[name].Text != "" {
			given[name] = Input{Text: "/out/" + given[name].Text}
		}
	}
	for i, name := range names {
		given[name] = Input{References: []Reference{about(name, i), about(name+" 2", i+1)}}
	}
	return given
}

// writes says whether the table gives the job ArtifactWrite, as complete does.
func writes(who string) bool {
	j, _ := prompts.ForJob(who)
	return slices.Contains(j.Tools, "ArtifactWrite")
}

func assembleFor(who string, given map[string]Input, limit int) (Packet, error) {
	if who == pilot {
		return ForPilot(inAttempt, given, records, limit)
	}
	return ForJob(inAttempt, who, given, records, limit, writes(who))
}

func refusedField(t *testing.T, who string, given map[string]Input, limit int, name string, want Reason) {
	t.Helper()
	got, err := assembleFor(who, given, limit)
	var r *Refusal
	if !errors.As(err, &r) || *r != (Refusal{name, want}) || got.JSON != nil || got.Digest != "" || err.Error() != "packets: "+name+": "+string(want) {
		t.Errorf("%s: got %s, %v; want %s refused as %q", who, got.JSON, err, name, want)
	}
}

// each calls check for every field of every job and of Pilot, with a complete set to change.
func each(t *testing.T, check func(who, name string, given map[string]Input)) {
	t.Helper()
	if want := append(prompts.Jobs(), pilot); len(want) != len(emptiable) {
		t.Fatalf("%d lists for %d", len(emptiable), len(want))
	}
	for who := range emptiable {
		for name := range complete(t, who) {
			check(who, name, complete(t, who))
		}
	}
}

func TestMissingInputIsNamed(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		delete(given, name)
		refusedField(t, who, given, plenty, name, "missing")
		given[name] = Input{}
		refusedField(t, who, given, plenty, name, "missing")
	})
	for who := range emptiable {
		if got, err := assembleFor(who, nil, plenty); err == nil || got.JSON != nil {
			t.Errorf("%s: nothing at all gave %s", who, got.JSON)
		}
	}
}

func TestEmptyInputs(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		allowed := slices.Contains(strings.Fields(emptiable[who]), name[strings.LastIndex(name, ".")+1:])
		for reason, want := range map[string]Reason{strings.Repeat("there are none: größe. ", 200): "", "": "empty_without_reason", " \n": "empty_without_reason", "see {{x}}": "placeholder", "\xff": "not_text"} {
			given[name] = Input{References: []Reference{}, Empty: reason}
			if !allowed {
				refusedField(t, who, given, plenty, name, "may_not_be_empty")
			} else if want != "" {
				refusedField(t, who, given, plenty, name, want)
			} else {
				everythingIsThere(t, who, given)
			}
		}
		for _, in := range []Input{{References: []Reference{about(name, 1)}, Empty: "there are none"},
			{Text: "a text", Empty: "there are none"}, {References: []Reference{about(name, 1)}, Text: "a text"}} {
			given[name] = in
			refusedField(t, who, given, plenty, name, "malformed")
		}
	})
}

// TestOtherContentIsNamed spoils the last reference of each field, or its text.
func TestOtherContentIsNamed(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		if given[name].Text != "" {
			for text, want := range map[string]Reason{" \n": "malformed", "\xff": "not_text", "a {{x}}": "placeholder"} {
				given[name] = Input{Text: text}
				refusedField(t, who, given, plenty, name, want)
			}
			given[name] = Input{References: []Reference{about(name, 1)}}
			refusedField(t, who, given, plenty, name, "malformed")
			return
		}
		given[name] = Input{Text: "a text"}
		refusedField(t, who, given, plenty, name, "malformed")
		for want, spoil := range map[Reason]func(*Reference){
			"wrong_revision": func(r *Reference) { r.Revision = "30" }, "wrong_digest": func(r *Reference) { r.Digest = digestOf("other") },
			"unavailable": func(r *Reference) { r.Attached = &Content{Unavailable: true} }, "truncated": func(r *Reference) { r.Attached.Bytes = nil },
			"malformed": func(r *Reference) { r.Scope = "" }, "unresolved": func(r *Reference) { r.Attached, r.Reader = nil, "files" },
		} {
			last := about(name, 1)
			spoil(&last)
			given[name] = Input{References: []Reference{about("first", 1), last}}
			refusedField(t, who, given, plenty, name, want)
		}
	})
}

func TestUndeclaredInputs(t *testing.T) {
	for who := range emptiable {
		for _, name := range []string{"inputs.task.producer_transcript", "inputs.common.producer_transcript", "inputs.memories",
			"inputs.task", "governing", "common.governing", "inputs.common.governin", "inputs.common.governing2", "inputs.common.work_item", "inputs.task.release_candidates",
			"identity.token", "identity.job", "identity.role", "identity.shared_text", "identity.job_text", "identity.pilot_text", "identity.digest", "identity.schema_version",
			"assignment.secret", "authority.token", "environment.secret", "continuation.token", "io.result.secret", "tools.records.token", "io.archive.schema", "references.x", strings.Repeat("a_1.z", 12)} {
			for _, in := range []Input{{References: []Reference{about(name, 1)}}, {Empty: "there are none"}, {}} {
				given := complete(t, who)
				given[name] = in
				refusedField(t, who, given, plenty, name, "undeclared")
			}
		}
		for _, name := range []string{"a Secret value", "a secret value", "inputs.Token", "sk-1", "1-sk", "größe", "", strings.Repeat("a", 61)} {
			given := complete(t, who)
			given[name] = Input{}
			refusedField(t, who, given, plenty, "an input whose name is not plain", "undeclared")
		}
	}
	given := complete(t, "implementer.implementation/v1")
	given["inputs.task.diff"] = complete(t, reviewer)["inputs.task.diff"]
	refusedField(t, "implementer.implementation/v1", given, plenty, "inputs.task.diff", "undeclared")
	for _, job := range []string{"", pilot + " ", "review.candidate/v2", "reviewer.implementation/v2"} {
		refusedField(t, job, complete(t, reviewer), plenty, "job", "undeclared")
	}
}

// TestNothingIsReadForARefusedSet leaves out the input that comes last.
func TestNothingIsReadForARefusedSet(t *testing.T) {
	given := complete(t, reviewer)
	delete(given, "inputs.task.work_item")
	_, err := ForJob(context.Background(), reviewer, given, map[string]Reader{"records": func(context.Context, map[string]string) Content {
		t.Error("a reader was asked")
		return Content{}
	}}, plenty, true)
	if err == nil {
		t.Error("the set was accepted")
	}
}
