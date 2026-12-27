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

const allSchemas = "../../tests/fixtures/bundles/all-schemas/"

// readShape reads content as the only file of a bundle, of the given schema.
func readShape(schema string, content []byte) (c checker, w workItems) {
	w = workItems{digest: map[string]int{}, schemaIDs: map[string]bool{}, trusted: Profile{{"fixture producer session", "fixture reviewer session"}}}
	w.read(&c, "$", schema, "", content)
	return c, w
}

// edits calls each with doc unedited, then once per edit of one member of doc,
// which it undoes: the path edited, its name (the path without indexes), what was
// done, and the value before. Each value in more also replaces every string and number.
func edits(doc any, each func(path, name, edit string, was any), more ...any) {
	each("", "", "unedited", doc)
	var walk func(v any, path, name string, set func(any))
	walk = func(v any, path, name string, set func(any)) {
		try := func(edit string, bad any) {
			set(bad)
			each(path, name, edit, v)
			set(v)
		}
		if path != "" {
			try("mistyped", true)
			try("null", nil)
		}
		switch v := v.(type) {
		case string:
			try("empty", "")
		case json.Number:
			try("negative", json.Number("-1"))
		case []any:
			try("emptied", []any{})
			for i, item := range v {
				walk(item, fmt.Sprintf("%s[%d]", path, i), name, func(x any) { v[i] = x })
			}
			return
		case map[string]any:
			v["zz"] = true
			each(path+".zz", name+".zz", "unknown", nil)
			delete(v, "zz")
			for _, k := range slices.Sorted(maps.Keys(v)) {
				item, full := v[k], strings.TrimPrefix(name+"."+k, ".")
				delete(v, k)
				each(path+"."+k, full, "absent", item)
				v[k] = item
				walk(item, path+"."+k, full, func(x any) { v[k] = x })
			}
			return
		}
		for _, x := range more {
			try(fmt.Sprintf("now %v", x), x)
		}
	}
	walk(doc, "", "", nil)
}

// checkShape makes every edit of the all-schemas artifact file, and
// asserts that each edit is reported at the path of what it changed. The file is
// the statement of the shape, so a field dropped from the table is unknown here
// and a check removed is silent here: free names the members that may be absent, or one
// by its path, and empty the lists that may hold nothing. Every member of the shape must be in
// the file, or have an exact-output case, and every list must hold an item. A looser check can pass, such as text
// for a digest, exact for ref or an added enum value: exact-output cases must pin those.
func checkShape(t *testing.T, schema, file string, free, empty []string) {
	raw, err := os.ReadFile(allSchemas + "artifacts/" + file)
	doc, ok := DecodeJSON(raw)
	if err != nil || !ok {
		t.Fatal(err, ok)
	}
	edits(doc, func(path, name, edit string, was any) {
		content, _ := json.Marshal(doc)
		c, _ := readShape(schema, content)
		if l, isList := was.([]any); isList && len(l) == 0 && edit == "emptied" {
			t.Errorf("%s holds no item in %s, so the rule on its items is not tested", path, file)
		}
		silent := edit == "unedited" || edit == "absent" && (slices.Contains(free, name) || slices.Contains(free, path)) || edit == "emptied" && slices.Contains(empty, name)
		at := slices.ContainsFunc(c, func(d Diagnostic) bool { return d.Path == "$.content"+path })
		if silent && len(c) > 0 || !silent && !at {
			t.Errorf("%s %s: got %v, want silent=%v", path, edit, c, silent)
		}
	})
}

func TestEstimateShape(t *testing.T) {
	checkShape(t, "Estimate/v1", "est.json", []string{"tokens", "predecessor"}, []string{"comparables", "assumptions", "exclusions"})
}
