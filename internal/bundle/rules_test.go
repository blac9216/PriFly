package bundle

import (
	"slices"
	"testing"
)

const (
	hex32 = "00000000000000000000000000000000"
	wiRef = `{"id": "wi_` + hex32 + `", "revision": 1, "sha256": "` + hex32 + hex32 + `"}`
)

// TestRules drives each kind of rule with values it must accept, which list no
// diagnostics, and values it must refuse, and asserts the exact diagnostics.
func TestRules(t *testing.T) {
	const sha = hex32 + hex32
	for _, c := range []struct {
		name string
		rule rule
		json string
		want []string
	}{
		{"elsewhere", elsewhere, `[7]`, nil},
		{"text", text, `"a"`, nil},
		{"text empty", text, `""`, []string{"empty-text $: want a non-empty string"}},
		{"text type", text, `7`, []string{"invalid-type $: want string"}},
		{"enum", enum("A", "B"), `"B"`, nil},
		{"enum value", enum("A", "B"), `"b\u00e9"`, []string{`invalid-value $: want one of A, B, got "b\u00e9"`}},
		{"count", count, `0`, nil},
		{"count value", count, `-1`, []string{"invalid-count $: want integer >= 0, got -1"}},
		{"count fraction", count, `1.5`, []string{"invalid-count $: want integer >= 0, got 1.5"}},
		{"positive", positive, `10`, nil},
		{"positive value", positive, `0`, []string{"invalid-count $: want integer >= 1, got 0"}},
		{"digest", digest, `"` + sha + `"`, nil},
		{"digest value", digest, `"\u00e9"`, []string{`invalid-digest $: want 64 lowercase hex SHA-256, got "\u00e9"`}},
		{"commits", list(2, commit), `["` + sha[:40] + `", "` + sha + `"]`, nil},
		{"commit values", list(1, commit), `["` + sha[:41] + `", "A` + sha[:39] + `"]`, []string{`invalid-commit $[0]: want 40 or 64 lowercase hex, got "` + sha[:41] + `"`, `invalid-commit $[1]: want 40 or 64 lowercase hex, got "A` + sha[:39] + `"`}},
		{"timestamp", timestamp, `"2026-01-02T03:04:05.1Z"`, nil},
		{"timestamp value", timestamp, `"2026-13-02T03:04:05Z"`, []string{`invalid-timestamp $: want a UTC time such as 2026-01-02T03:04:05Z, got "2026-13-02T03:04:05Z"`}},
		{"typed ID", typedID("est"), `"est_` + hex32 + `"`, nil},
		{"typed ID prefix", typedID("est"), `"wi_` + hex32 + `"`, []string{`invalid-id $: want est_<32 lowercase hex>, got "wi_` + hex32 + `"`}},
		{"ref", ref("wi"), wiRef, nil},
		{"ref any", ref(""), wiRef, nil},
		{"ref prefix", ref("est"), wiRef, []string{`invalid-id $.id: want est_<32 lowercase hex>, got "wi_` + hex32 + `"`}},
		{"ref field", ref(""), wiRef[:len(wiRef)-1] + `, "x": 1}`, []string{"unknown-field $.x: field is not part of S"}},
		{"exact", exact("wi"), wiRef, nil},
		{"exact prefix", exact("est"), wiRef, []string{`invalid-id $.id: want est_<32 lowercase hex>, got "wi_` + hex32 + `"`}},
		{"path", list(1, inside), `["a", "a/b.go", "a/b/"]`, nil},
		{"path outside", inside, `"../\u00e9"`, []string{`invalid-path $: want a file or folder in the repository, relative to its top, got "../\u00e9"`}},
		{"list", list(0, text), `[]`, nil},
		{"list length", list(1, text), `["a"]`, nil},
		{"list empty", list(1, text), `[]`, []string{"empty-list $: want 1 or more items"}},
		{"list type", list(1, text), `{}`, []string{"invalid-type $: want array"}},
		{"list item", list(1, text), `["a", 7]`, []string{"invalid-type $[1]: want string"}},
		{"object", object(req("a", text), opt("b", text)), `{"a": "x"}`, nil},
		{"object fields", object(req("a", text), opt("b", text)), `{"b": "", "c": 1}`,
			[]string{"missing-field $.a: required field is absent", "empty-text $.b: want a non-empty string", "unknown-field $.c: field is not part of S"}},
		{"object type", object(), `[]`, []string{"invalid-type $: want object"}},
	} {
		v, _ := DecodeJSON([]byte(c.json))
		var k checker
		k.values(v, "$", "S", c.rule)
		var got []string
		for _, d := range k.done(true) {
			got = append(got, d.String())
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	var k checker
	if k.values([]any{"02026-01-02T03:04:05Z", "2026-01-02T03:04:05Zx", "2026-01-02T03:04:05", "2026-01-02T03:04:05+00:00", "2026-01-32T03:04:05Z", "2026-01-02T24:04:05Z", "2026-01-02T03:60:05Z", "2026-01-02T03:04:60Z", "2026-01-02T03:04:05.1234567890Z"}, "$", "S", list(9, timestamp)); len(k) != 9 {
		t.Errorf("times: got %v, want all nine refused", k)
	}
	k = nil
	if k.values([]any{"", "/a", "../a", "a/../b", "a//b", "a//", ".", "./", "/", `a\b`}, "$", "S", list(10, inside)); len(k) != 10 {
		t.Errorf("paths: got %v, want all ten refused", k)
	}
}

// TestEstimateRead reads an Estimate at MaxValues, whose reference to a Work Item
// is held for closure to resolve, after one held earlier, and the same one value past
// it, which is refused before it is decoded.
func TestEstimateRead(t *testing.T) {
	content := []byte(`{"work_items": [` + wiRef + `, {"id": "est_` + hex32 + `"}], "predecessor": {"id": "est_` + hex32 + `"}}`)
	for past := range 2 {
		var c checker
		w := workItems{digest: map[string]int{}, refs: make([]identity, 1), values: MaxValues - countValues(content) + past}
		w.read(&c, "$", "Estimate/v1", "", content)
		if past == 0 && (len(w.refs) != 2 || w.refs[1].path != "$.content.work_items[0]") {
			t.Errorf("at the cap: references held %v, want the earlier one and the Work Item one", w.refs)
		}
		if past == 1 && (len(c) != 1 || c[0].Code != "too-many-values" || len(w.refs) != 1) {
			t.Errorf("past the cap: got %v and references %v, want too-many-values and the earlier reference alone", c, w.refs)
		}
	}
}
