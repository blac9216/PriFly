package bundle

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// checkShape edits the all-schemas artifact file, one member at a time, and
// asserts that each edit is reported at the path of what it changed. The file is
// the statement of the shape, so a field dropped from the table is unknown here
// and a check removed is silent here: free names the members that may be absent,
// and empty the lists that may hold nothing. Every member of the shape must be in
// the file, and every list must hold an item. A looser check can pass, such as text
// for a digest, exact for ref or an added enum value: exact-output cases must pin those.
func checkShape(t *testing.T, schema, file string, free, empty []string) {
	raw, err := os.ReadFile("../../tests/fixtures/bundles/all-schemas/artifacts/" + file)
	doc, ok := DecodeJSON(raw)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	// check reads doc as edited: silent wants nothing reported, else something at path.
	check := func(path, edit string, silent bool) {
		content, _ := json.Marshal(doc)
		var c checker
		w := workItems{digest: map[string]int{}, schemaIDs: map[string]bool{}, trusted: Profile{{"fixture producer session", "fixture reviewer session"}}}
		w.read(&c, "$", schema, "", content)
		at := slices.ContainsFunc(c, func(d Diagnostic) bool { return d.Path == "$.content"+path })
		if silent && len(c) > 0 || !silent && !at {
			t.Errorf("%s %s: got %v, want silent=%v", path, edit, c, silent)
		}
	}
	check("", "unedited", true)
	var walk func(v any, path, name string, set func(any))
	walk = func(v any, path, name string, set func(any)) {
		try := func(edit string, bad any, silent bool) {
			set(bad)
			check(path, edit, silent)
			set(v)
		}
		if path != "" {
			try("mistyped", true, false)
			try("null", nil, false)
		}
		switch v := v.(type) {
		case string:
			try("empty", "", false)
		case json.Number:
			try("negative", json.Number("-1"), false)
		case []any:
			if len(v) == 0 {
				t.Errorf("%s holds no item in %s, so the rule on its items is not tested", path, file)
			}
			try("empty", []any{}, slices.Contains(empty, name))
			for i, item := range v {
				walk(item, fmt.Sprintf("%s[%d]", path, i), name, func(x any) { v[i] = x })
			}
		case map[string]any:
			v["zz"] = true
			check(path+".zz", "unknown", false)
			delete(v, "zz")
			for _, k := range slices.Sorted(maps.Keys(v)) {
				item, full := v[k], strings.TrimPrefix(name+"."+k, ".")
				delete(v, k)
				check(path+"."+k, "absent", slices.Contains(free, full))
				v[k] = item
				walk(item, path+"."+k, full, func(x any) { v[k] = x })
			}
		}
	}
	walk(doc, "", "", nil)
}

func TestEstimateShape(t *testing.T) {
	checkShape(t, "Estimate/v1", "est.json", []string{"tokens", "predecessor"}, []string{"comparables", "assumptions", "exclusions"})
}
