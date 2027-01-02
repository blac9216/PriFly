//go:build linux

package correction

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/candidate"
	"github.com/blac9216/PriFly/internal/results"
	"github.com/blac9216/PriFly/internal/store"
)

// example is a correcting Implementer's result: the two examples together.
func example(t *testing.T) (body, contents, first object) {
	t.Helper()
	one, err := os.ReadFile("../../schemas/worker/examples/implementer.1.json")
	two, err2 := os.ReadFile("../../schemas/worker/examples/correction.1.json")
	if err := errors.Join(err, err2, json.Unmarshal(one, &body)); err != nil {
		t.Fatal(err)
	}
	contents = body["contents"].(object)
	if err := json.Unmarshal(two, &contents); err != nil { // into the same map
		t.Fatal(err)
	}
	return body, contents, contents["answers"].(list)[0].(object)
}

func TestTheFormOfACorrection(t *testing.T) {
	reg := &results.Registry{}
	if err := Register(reg, Correct); err != nil {
		t.Fatal(err)
	}
	schema, test := reg.Contents(Correct)
	if test {
		t.Error("it is still a test schema")
	}
	read := func(name string, how func(contents, first object), want error) {
		body, contents, first := example(t)
		how(contents, first)
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		_, err = reg.Parse(results.Promise{Job: Correct, Contents: fmt.Sprintf("%x", sha256.Sum256(schema))},
			attempts.Message{Kind: attempts.Result, Identity: attempts.Identity{Job: Correct}, Body: raw})
		if !errors.Is(err, want) || (err == nil) != (want == nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, status := range []string{"FIXED", "DISPUTED", "OPEN"} {
		read("the example, "+status, func(_, a object) { a["status"] = status }, nil)
	}
	for _, name := range []string{"corrects", "answers", "draft"} {
		read("no "+name, func(c, _ object) { delete(c, name) }, results.WrongContents)
	}
	for _, name := range []string{"finding", "revision", "status", "how", "checks"} {
		read("an answer with no "+name, func(_, a object) { delete(a, name) }, results.WrongContents)
	}
	for _, name := range []string{"role", "id", "more"} {
		read(name, func(c, _ object) { c[name] = "x" }, results.WrongContents)
		read(name+" in an answer", func(_, a object) { a[name] = "x" }, results.WrongContents)
	}
	for name, value := range (object{"finding": tid("rev", 1), "revision": 0, "status": "RESOLVED", "how": "", "checks": list{"e1", "e1"}}) {
		read("a wrong "+name, func(_, a object) { a[name] = value }, results.WrongContents)
	}
	read("a short commit", func(c, _ object) { c["corrects"] = "ddd" }, results.WrongContents)
	read("a check's ID that a record could have", func(_, a object) { a["checks"] = list{tid("evd", 1)} }, results.WrongContents)
	for _, number := range []string{"1.5", "1e0", "-0", "9223372036854775808"} {
		read(number, func(_, a object) { a["revision"] = json.RawMessage(number) }, results.Malformed)
	}
}

func TestAnswers(t *testing.T) {
	r := begin(t)
	r.judged(1, candidate.Admitted)
	r.found(1, nil)
	r.found(2, nil)
	r.attempt(5, "COMPLETED", object{"inputs": list{exact("verification_plan", tid("vpl", 1), 1), exact("finding", tid("fnd", 1), 1), exact("candidate", tid("cnd", 1), 1), exact("finding", tid("fnd", 2), 1)}})
	r.attempt(6, "COMPLETED", object{"inputs": list{exact("finding", tid("fnd", 1), 1)}})
	given := r.with(tid("cnd", 1), nil)["commit"].(string)
	lacks := func(attempt string, contents any) (out []string, err error) {
		t.Helper()
		raw, err := json.Marshal(contents)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Published.Read(func(v *store.View) error { out, err = Answers(ctx, v, attempt, raw); return nil })
		return out, err
	}
	one, two, other := tid("fnd", 1), tid("fnd", 2), strings.Repeat("9", 40)
	for name, c := range map[string]struct {
		how  func(contents, first object)
		want []string
	}{
		"all is answered": {func(_, _ object) {}, nil},
		"left open":       {func(_, a object) { a["status"], a["checks"] = "OPEN", list{} }, nil},
		"another commit, and not every Finding": {func(c, _ object) { c["corrects"], c["answers"] = other, c["answers"].(list)[1:] },
			[]string{"it corrects " + other + ", and " + given + " was given", "nothing is said of " + one}},
		"another Finding": {func(_, a object) { a["finding"] = tid("fnd", 3) },
			[]string{"it answers " + tid("fnd", 3) + " in revision 1, which was not given", "nothing is said of " + one}},
		"another revision":           {func(_, a object) { a["revision"] = 2 }, []string{"it answers " + one + " in revision 2, which was not given"}},
		"one twice":                  {func(c, a object) { c["answers"] = append(c["answers"].(list), a) }, []string{"it answers " + one + " twice"}},
		"none":                       {func(c, _ object) { c["answers"] = list{} }, []string{"nothing is said of " + one, "nothing is said of " + two}},
		"empty words":                {func(_, a object) { a["how"] = "TODO" }, []string{"the answer to " + one + ` says nothing: "TODO"`}},
		"DISPUTED, with empty words": {func(_, a object) { a["status"], a["how"] = "DISPUTED", "TODO" }, []string{"the answer to " + one + ` says nothing: "TODO"`}},
		"OPEN, with empty words":     {func(_, a object) { a["status"], a["how"] = "OPEN", "TODO" }, []string{"the answer to " + one + ` says nothing: "TODO"`}},
		"FIXED, unshown":             {func(_, a object) { a["checks"] = list{} }, []string{"no check shows that " + one + " is fixed"}},
		"an artifact":                {func(_, a object) { a["checks"] = list{"e1", "test-log"} }, []string{"the answer to " + one + ` names "test-log", which is no check`}},
		"a failed check, and what doesn't exist, in a DISPUTED one": {func(c, a object) {
			c["checks"].(list)[0].(object)["exit_code"], a["status"], a["checks"] = 3, "DISPUTED", list{"e1", "e9"}
		}, []string{"the answer to " + one + ` names check "e1", which ended with 3`, "the answer to " + one + ` names "e9", which is no check`}},
	} {
		_, contents, first := example(t)
		contents["corrects"] = given
		c.how(contents, first)
		if got, err := lacks(tid("att", 5), contents); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	if got, err := lacks(tid("att", 5), "x"); err != nil || got != nil {
		t.Errorf("contents that can't be read: %q %v", got, err)
	}
	if got, err := lacks(att1, object{}); err != nil || got != nil {
		t.Errorf("a first attempt: %q %v", got, err)
	}
	for name, attempt := range map[string]string{"Findings of no candidate": tid("att", 6), "no such attempt": tid("att", 9)} {
		if _, err := lacks(attempt, object{}); err == nil {
			t.Error(name)
		}
	}
}
