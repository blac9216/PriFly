package packets

import (
	"context"
	"errors"
	"maps"
	"reflect"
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

// emptiable is the list of the issue: what each may be given empty, by the input's last name.
var emptiable = map[string]string{
	"implementer.implementation/v1":           "vocabulary repository_instructions dependency_versions pr_template",
	"implementer.current-correction/v1":       "vocabulary repository_instructions dependency_versions pr_template",
	reviewer:                                  "vocabulary repository_instructions prior_reviews correction_responses finding_set",
	"rebaser.semantic-conflict-correction/v1": "vocabulary repository_instructions prior_review",
	"validator.target-execution/v1":           "vocabulary repository_instructions evaluations fixture_and_secret_handles",
	pilot:                                     "intake project_baseline attention review_package owner_action",
}

var contents = map[string]Content{} // what the reader called records holds, by ID

var inAttempt = context.WithValue(context.Background(), attempt{}, true)

// The reader called records answers only in the attempt's context.
var records = map[string]Reader{"records": func(ctx context.Context, args map[string]string) Content {
	if ctx.Value(attempt{}) == nil {
		return Content{Unavailable: true}
	}
	return contents[args["first"]+args["rest"]]
}}

// about returns a reference to content of its own, through the reader for every second one.
func about(id string, n int) Reference {
	text := strings.Repeat("content of "+id+"\n", 10)
	c := Content{Bytes: []byte(text), Digest: digestOf(text), Revision: "3"}
	contents[id] = c
	r := Reference{Kind: "record", ID: id, Source: "factory", Authority: "governing", Scope: "all of it", Revision: "3", Digest: c.Digest, Attached: &c}
	if n%2 == 0 {
		r.Attached, r.Reader, r.Args = nil, "records", map[string]string{"first": id[:1], "rest": id[1:]}
	}
	return r
}

// complete returns every input that who must be given.
func complete(t *testing.T, who string) map[string]Input {
	t.Helper()
	names := []string{"inputs.orientation", "inputs.intake", "inputs.project_baseline", "inputs.attention",
		"inputs.review_package", "inputs.owner_action"}
	if who != pilot {
		names = []string{"inputs.common.governing", "inputs.common.vocabulary", "inputs.common.repository_instructions",
			"inputs.common.evaluations"}
		j, err := prompts.ForJob(who)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range j.Inputs {
			names = append(names, "inputs.task."+name)
		}
	}
	given := map[string]Input{}
	for i, name := range names {
		given[name] = Input{References: []Reference{about(name, i)}}
	}
	return given
}

func resolveFor(who string, given map[string]Input) (map[string]ResolvedInput, error) {
	if who == pilot {
		return PilotInputs(inAttempt, given, records)
	}
	return JobInputs(inAttempt, who, given, records)
}

func refusedInput(t *testing.T, who string, given map[string]Input, name string, want Reason) {
	t.Helper()
	got, err := resolveFor(who, given)
	var r *Refusal
	if !errors.As(err, &r) || *r != (Refusal{name, want}) || got != nil || err.Error() != "packets: "+name+": "+string(want) {
		t.Errorf("%s: got %v, %v; want %s refused as %q", who, got, err, name, want)
	}
}

// each calls check for every input of every job and of Pilot, with a complete set to change.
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

// TestEveryInputIsResolved gives every input, and then marks all that may be empty at once, as
// a first review can.
func TestEveryInputIsResolved(t *testing.T) {
	for who, names := range emptiable {
		given := complete(t, who)
		// A collection keeps its order, and may name the same content twice.
		first := slices.Sorted(maps.Keys(given))[0]
		many := given[first].References
		for i := range 400 {
			many = append(many, about(strconv.Itoa(999-i), i))
		}
		given[first] = Input{References: append(many, many[0])}
		for range 2 {
			got, err := resolveFor(who, given)
			if err != nil || len(got) != len(given) {
				t.Fatalf("%s: %d inputs of %d, %v", who, len(got), len(given), err)
			}
			for name, in := range given {
				if got[name].Empty != in.Empty || len(got[name].References) != len(in.References) {
					t.Fatalf("%s: %s became %+v", who, name, got[name])
				}
				for i, r := range in.References {
					if want, _ := r.resolve(inAttempt, records); !reflect.DeepEqual(got[name].References[i], want) || want.ID != r.ID {
						t.Errorf("%s: %s became %+v", who, name, got[name])
					}
				}
				if slices.Contains(strings.Fields(names), name[strings.LastIndex(name, ".")+1:]) {
					given[name] = Input{Empty: "there is no " + name}
				}
			}
		}
	}
}

func TestMissingInputIsNamed(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		delete(given, name)
		refusedInput(t, who, given, name, "missing")
		given[name] = Input{}
		refusedInput(t, who, given, name, "missing")
	})
	for who := range emptiable {
		if got, err := resolveFor(who, nil); err == nil || got != nil {
			t.Errorf("%s: no input at all gave %v", who, got)
		}
	}
}

func TestEmptyInputs(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		allowed := slices.Contains(strings.Fields(emptiable[who]), name[strings.LastIndex(name, ".")+1:])
		for reason, want := range map[string]Reason{strings.Repeat("there are none: größe. ", 200): "", "": "empty_without_reason", " \n": "empty_without_reason", "see {{x}}": "placeholder", "\xff": "not_text"} {
			given[name] = Input{References: []Reference{}, Empty: reason}
			if !allowed {
				refusedInput(t, who, given, name, "may_not_be_empty")
			} else if want != "" {
				refusedInput(t, who, given, name, want)
			} else if got, err := resolveFor(who, given); err != nil || !reflect.DeepEqual(got[name], ResolvedInput{Empty: reason}) {
				t.Errorf("%s: %s may be empty, but gave %+v, %v", who, name, got[name], err)
			}
		}
		given[name] = Input{References: []Reference{about(name, 1)}, Empty: "there are none"}
		refusedInput(t, who, given, name, "malformed")
	})
}

// TestOtherContentIsNamed spoils the last reference of each input.
func TestOtherContentIsNamed(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		for want, spoil := range map[Reason]func(*Reference){
			"wrong_revision": func(r *Reference) { r.Revision = "30" }, "wrong_digest": func(r *Reference) { r.Digest = digestOf("other") },
			"unavailable": func(r *Reference) { r.Attached = &Content{Unavailable: true} }, "truncated": func(r *Reference) { r.Attached.Bytes = nil },
			"malformed": func(r *Reference) { r.Scope = "" }, "unresolved": func(r *Reference) { r.Attached, r.Reader = nil, "files" },
		} {
			last := about(name, 1)
			spoil(&last)
			given[name] = Input{References: []Reference{about("first", 1), last}}
			refusedInput(t, who, given, name, want)
		}
	})
}

func TestUndeclaredInputs(t *testing.T) {
	for who := range emptiable {
		for _, name := range []string{"inputs.task.producer_transcript", "inputs.common.producer_transcript", "inputs.memories",
			"inputs.task", "governing", "common.governing", "inputs.common.governin", "inputs.common.governing2", "inputs.common.work_item", "inputs.task.release_candidates", strings.Repeat("a_1.z", 12)} {
			for _, in := range []Input{{References: []Reference{about(name, 1)}}, {Empty: "there are none"}, {}} {
				given := complete(t, who)
				given[name] = in
				refusedInput(t, who, given, name, "undeclared")
			}
		}
		for _, name := range []string{"a Secret value", "a secret value", "inputs.Token", "sk-1", "1-sk", "größe", "", strings.Repeat("a", 61)} {
			given := complete(t, who)
			given[name] = Input{}
			refusedInput(t, who, given, "an input whose name is not plain", "undeclared")
		}
	}
	given := complete(t, "implementer.implementation/v1")
	given["inputs.task.diff"] = complete(t, reviewer)["inputs.task.diff"]
	refusedInput(t, "implementer.implementation/v1", given, "inputs.task.diff", "undeclared")
	for _, job := range []string{"", pilot, "review.candidate/v2", "reviewer.implementation/v2"} {
		refusedInput(t, job+" ", complete(t, reviewer), "job", "undeclared")
	}
}

// TestNothingIsReadForARefusedSet leaves out the input that comes last.
func TestNothingIsReadForARefusedSet(t *testing.T) {
	given := complete(t, reviewer)
	delete(given, "inputs.task.work_item")
	_, err := JobInputs(context.Background(), reviewer, given, map[string]Reader{"records": func(context.Context, map[string]string) Content {
		t.Error("a reader was asked")
		return Content{}
	}})
	if err == nil {
		t.Error("the set was accepted")
	}
}
