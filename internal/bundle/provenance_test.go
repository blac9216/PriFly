package bundle

import (
	"slices"
	"testing"
)

// TestProvenanceTrustsOnlyAProfilePair inspects the all-schemas fixture, whose
// one evaluation is by producer P and reviewer R, under each profile: only a
// profile naming exactly P then R, in any position, trusts it. This is the
// positive path the CLI cannot reach while it holds no profile.
func TestProvenanceTrustsOnlyAProfilePair(t *testing.T) {
	const p, r = "fixture producer session", "fixture reviewer session"
	untrusted := []Diagnostic{{"$.artifacts[7].content", "untrusted-binding",
		`producer "` + p + `" and reviewer "` + r + `" are not a pair the owner-attested trust profile names`}}
	for _, c := range []struct {
		name    string
		profile Profile
		want    []Diagnostic
	}{
		{"pair", Profile{{p, r}}, nil},
		{"pair after another", Profile{{"x", "y"}, {p, r}}, nil},
		{"no profile", nil, untrusted},
		{"empty profile", Profile{}, untrusted},
		{"reversed", Profile{{r, p}}, untrusted},
		{"producer only", Profile{{p, "x"}}, untrusted},
		{"reviewer only", Profile{{"x", r}}, untrusted},
		{"split across pairs", Profile{{p, "x"}, {"y", r}}, untrusted},
		{"inexact name", Profile{{p + " ", r}}, untrusted},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _, _ := Inspect("../../tests/fixtures/bundles/all-schemas", c.profile); !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestProvenanceRefusesSelfReview pins producer != reviewer, compared as exact
// strings, independently of the profile: a profile naming the same identity
// twice does not admit it, names differing only in case are not the same
// identity, and a trust list inside the evaluation grants nothing.
func TestProvenanceRefusesSelfReview(t *testing.T) {
	const results = `, "profile": "p", "phase": "INTAKE", "method": "m", "limitations": [], "results": [{"criterion": "c", "result": "PASS", "reason": "r", "evidence": {"id": "bsl_6e73c229223db574a3c8fa28dd5a1a5a", "revision": 1, ` +
		`"sha256": "70e2a30e1b5a5d53b311faf4e2eb50acaed9c4be464fdca8f8eb72c6416efe34"}}]}`
	for _, c := range []struct {
		name, content string
		profile       Profile
		want          []Diagnostic
	}{
		{"self-review trusted", `{"producer": "s", "reviewer": "s"` + results, Profile{{"s", "s"}},
			[]Diagnostic{{"$.content.reviewer", "self-review", `reviewer "s" is the producer; a producer cannot review its own work`}}},
		{"names differing only in case", `{"producer": "s", "reviewer": "S"` + results, Profile{{"s", "S"}}, nil},
		{"self-vouching", `{"producer": "a", "reviewer": "b", "trusted": [{"producer": "a", "reviewer": "b"}]` + results, nil, []Diagnostic{
			{"$.content", "untrusted-binding", `producer "a" and reviewer "b" are not a pair the owner-attested trust profile names`},
			{"$.content.trusted", "unknown-field", "field is not part of QualityEvaluation/v1"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ch checker
			w := workItems{digest: map[string]int{}, trusted: c.profile}
			w.read(&ch, "$", "QualityEvaluation/v1", "", []byte(c.content))
			want := append(c.want, Diagnostic{"$.content.subject", "missing-field", "required field is absent"})
			if slices.SortFunc(want, order); !slices.Equal(ch.done(true), want) {
				t.Errorf("got %v, want %v", ch.done(true), want)
			}
		})
	}
}
