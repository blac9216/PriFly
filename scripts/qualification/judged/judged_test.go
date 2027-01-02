package judged

import (
	"slices"
	"strings"
	"testing"
	"time"
)

type part struct {
	Name string         `json:"name"`
	Of   map[string]int `json:"of"`
}

type run struct {
	Real  bool            `json:"real"`
	At    time.Time       `json:"at"`
	Parts []part          `json:"parts"`
	May   *part           `json:"may,omitempty"`
	Cases map[string]part `json:"cases,omitempty"`
	Two   [2]int          `json:"two,omitempty"`
}

var rules = []Criterion[run]{
	{"first", []string{"parts"}, func(r *run, v *Verdict) { v.No(r.Parts[0].Name == "bad", "it is %s", r.Parts[0].Name) }},
	{"second", []string{"at", "may", "cases.*.name", "two"}, func(r *run, v *Verdict) { v.Unsure(r.At.IsZero(), "when") }},
}

const good = `{"real": true, "at": "2026-12-31T00:00:00Z", "parts": [{"name": "a", "of": {"x": 0}}]}`

func judge(evidence string) (Report, run, error) {
	var got run
	r, err := Judge([]byte(evidence), &got, func(r *run) string { return map[bool]string{true: "real", false: Local}[r.Real] }, rules)
	return r, got, err
}

func TestWhatIsMissingIsUnknownWhereItIsNeeded(t *testing.T) {
	for _, c := range []struct{ old, new, first, second, says string }{
		{"", "", Pass, Pass, ""},
		{"true", "false", Pass, Pass, ""},
		{`"name": "a", `, "", Unknown, Pass, "UNKNOWN: parts.0.name is not recorded"},
		{`"x": 0`, `"x": null`, Unknown, Pass, "UNKNOWN: parts.0.of.x is not recorded"},
		{`"x": 0`, `"z": null, "y": null, "x": null`, Unknown, Pass, "UNKNOWN: parts.0.of.x is not recorded; UNKNOWN: parts.0.of.y is not recorded; UNKNOWN: parts.0.of.z is not recorded"},
		{`{"x": 0}`, "null", Unknown, Pass, "UNKNOWN: parts.0.of is not recorded"},
		{`[{"name": "a", "of": {"x": 0}}]`, "null", Unknown, Pass, "UNKNOWN: parts is not recorded"},
		{`{"name": "a", "of": {"x": 0}}`, "null", Unknown, Pass, "UNKNOWN: parts.0 is not recorded"},
		{`"at": "2026-12-31T00:00:00Z", `, "", Pass, Unknown, "UNKNOWN: at is not recorded"},
		{`"real"`, `"may": null, "real"`, Pass, Unknown, "UNKNOWN: may is not recorded"},
		{`"real"`, `"may": {"name": "b"}, "real"`, Pass, Unknown, "UNKNOWN: may.of is not recorded"},
		{`"real"`, `"cases": {"one.b": {"of": {}}}, "real"`, Pass, Unknown, "UNKNOWN: cases.one.b.name is not recorded"},
		{`"real"`, `"two": [1, null], "real"`, Pass, Unknown, "UNKNOWN: two.1 is not recorded"},
		{`"a"`, `"bad"`, Fail, Pass, "it is bad"},
		{`2026-`, `0001-`, Pass, Pass, ""},
		{`2026-12-31`, `0001-01-01`, Pass, Unknown, "UNKNOWN: when"},
	} {
		r, got, err := judge(strings.Replace(good, c.old, c.new, 1))
		says := append(slices.Clone(r.Criteria["first"].Reasons), r.Criteria["second"].Reasons...)
		is := Pass
		if c.first == Fail || c.first == Unknown || c.second == Unknown {
			is = map[bool]string{true: Fail, false: Unknown}[c.first == Fail]
		}
		if err != nil || r.Criteria["first"].Is != c.first || r.Criteria["second"].Is != c.second || r.Is != is || strings.Join(says, "; ") != c.says {
			t.Errorf("%q in place of %q: %+v, %v", c.new, c.old, r, err)
		}
		if (r.Label == Local) == got.Real {
			t.Errorf("%v is labelled %q", got.Real, r.Label)
		}
	}
	if r, _, _ := judge(`{"parts": [{"name": "bad", "of": {}}]}`); r.Is != Fail || r.Criteria["second"].Is != Unknown {
		t.Errorf("an unknown one hides one that fails: %+v", r)
	}
}

func TestAPartOfAPartIsNeeded(t *testing.T) {
	var got run
	ok := func(*run, *Verdict) {}
	r, err := Judge([]byte(strings.Replace(good, `{"x": 0}`, `{"x": 0, "y": null}`, 1)), &got, func(*run) string { return "" }, []Criterion[run]{
		{"the part", []string{"parts.0"}, ok}, {"what is in the part", []string{"parts.0.of.y.z"}, ok}, {"each", []string{"parts.*.of.y"}, ok}, {"another", []string{"parts.0.of.x", "parts.0.o", "parts.1", "parts.*.name", "*.0.name"}, ok}})
	if err != nil || r.Criteria["the part"].Is != Unknown || r.Criteria["what is in the part"].Is != Unknown || r.Criteria["each"].Is != Unknown || r.Criteria["another"].Is != Pass {
		t.Errorf("%+v, %v", r, err)
	}
}

func TestEvidenceThatIsNotOfTheFormIsAnError(t *testing.T) {
	for _, bad := range []string{"", "[]", "null", good + "{}", strings.Replace(good, `"real"`, `"PARTS": null, "real"`, 1), strings.Replace(good, `"at"`, `"at": null, "at"`, 1), strings.Replace(good, `"real"`, `"verdict": "PASS", "real"`, 1), strings.Replace(good, `"a"`, "1", 1)} {
		if _, _, err := judge(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestAKeyInTheEvidenceFails(t *testing.T) {
	for _, s := range []string{"AWS4-HMAC-SHA256", "Credential=x", "ghs_abcdefgh1", "github_pat_x", "BEGIN PRIVATE KEY", "Bearer abc", "SecretAccessKey", "secret_access_key"} {
		if r, _, err := judge(strings.Replace(good, `"a"`, `"`+s+`"`, 1)); err != nil || r.Is != Fail || r.Criteria["no secret"].Is != Fail {
			t.Errorf("%s: %+v, %v", s, r, err)
		}
	}
}

func TestAVerdict(t *testing.T) {
	v := Verdict{Is: Pass}
	v.No(false, "a")
	v.Unsure(false, "b")
	if v.Is != Pass || v.Reasons != nil {
		t.Errorf("%+v", v)
	}
	v.Unsure(true, "c %d", 1)
	v.Unsure(true, "c %d", 1)
	if v.Is != Unknown || !slices.Equal(v.Reasons, []string{"UNKNOWN: c 1"}) {
		t.Errorf("%+v", v)
	}
	v.No(true, "d")
	v.Unsure(true, "e")
	if v.Is != Fail || !slices.Equal(v.Reasons, []string{"UNKNOWN: c 1", "d", "UNKNOWN: e"}) {
		t.Errorf("%+v", v)
	}
}
