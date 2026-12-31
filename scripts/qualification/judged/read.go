package judged

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Criterion is one thing that a run has to show. Needs are the parts of the evidence that it rests on, such
// as "cases.one", or "cases.*.at" for that of every case.
type Criterion[R any] struct {
	Name  string
	Needs []string
	Judge func(*R, *Verdict)
}

// Report is what is known after a run.
type Report struct {
	Is       string             `json:"is"`
	Label    string             `json:"label"`
	Criteria map[string]Verdict `json:"criteria"`
}

// Local is the label of a run on a stand-in. It is judged by the same rules.
const Local = "LOCAL: a stand-in was used, so this qualifies nothing"

var secret = regexp.MustCompile(`AWS4-HMAC|Credential=|gh[a-z]_[A-Za-z0-9]{8}|github_pat_|PRIVATE KEY|[Bb]earer [A-Za-z0-9]|[Ss]ecret_?[Aa]ccess_?[Kk]ey`)

// Judge reads evidence into run and judges it by each of the criteria. label names the real service, or is Local. A value that is
// missing or null makes each criterion UNKNOWN that needs its part, unless its type lets it out. A value that the form doesn't
// know is an error.
func Judge[R any](evidence []byte, run *R, label func(*R) string, criteria []Criterion[R]) (Report, error) {
	var raw any
	d := json.NewDecoder(bytes.NewReader(evidence))
	d.DisallowUnknownFields()
	if err := d.Decode(run); err != nil {
		return Report{}, err
	} else if err := json.Unmarshal(evidence, &raw); err != nil { // also if something stands behind it
		return Report{}, err
	}
	r := Report{Is: Pass, Label: label(run), Criteria: map[string]Verdict{}}
	missing := absent(raw, reflect.TypeFor[R](), "")
	hidden := Criterion[R]{"no secret", nil, func(_ *R, v *Verdict) {
		v.No(secret.Match(evidence), "the evidence holds something that looks like a key")
	}}
	for _, c := range append([]Criterion[R]{hidden}, criteria...) {
		v := Verdict{Is: Pass}
		for _, m := range missing {
			v.Unsure(slices.ContainsFunc(c.Needs, func(part string) bool { // it is in the part, or the part would be in it
				a, b := strings.Split(m, "."), strings.Split(part, ".")
				n := min(len(a), len(b))
				return slices.EqualFunc(a[:n], b[:n], func(a, b string) bool { return a == b || b == "*" })
			}), "%s is not recorded", m)
		}
		if v.Is == Pass { // a rule that reads a value which isn't there would call it zero
			c.Judge(run, &v)
		}
		if r.Criteria[c.Name] = v; v.Is == Fail || v.Is == Unknown && r.Is == Pass {
			r.Is = v.Is
		}
	}
	return r, nil
}

// absent names each value of type t that raw lacks, or has as null.
func absent(raw any, t reflect.Type, at string) (names []string) {
	if raw == nil {
		return []string{at}
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	below := func(name any) string { return strings.TrimPrefix(fmt.Sprint(at, ".", name), ".") }
	switch m, _ := raw.(map[string]any); {
	case t.Kind() == reflect.Struct && t != reflect.TypeFor[time.Time]():
		for i := range t.NumField() {
			name, may, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
			if _, there := m[name]; there || may == "" {
				names = append(names, absent(m[name], t.Field(i).Type, below(name))...)
			}
		}
	case t.Kind() == reflect.Map:
		for k, v := range m {
			names = append(names, absent(v, t.Elem(), below(k))...)
		}
	case t.Kind() == reflect.Slice:
		list, _ := raw.([]any)
		for i, v := range list {
			names = append(names, absent(v, t.Elem(), below(i))...)
		}
	}
	slices.Sort(names)
	return names
}
