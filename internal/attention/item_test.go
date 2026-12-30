package attention

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func tid(prefix string, n int) string { return fmt.Sprintf("%s_%032x", prefix, n) }

var seen = []Ref{{"change_request", tid("chr", 1), 2}, {"change_request", tid("chr", 2), 1}}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

var planner = Author{Producer: "planner"}

// whole is a question with every part, by one author.
func whole(by Author) Parts {
	w := by.Sender.ID // whatever a sender writes differs from what the item's author did
	return Parts{"needed": {Author: by, Text: "n" + w}, "background": {Author: by, Text: "b" + w}, "what_happened": {Author: by, Facts: "h" + w, Evidence: seen}, "why_it_matters": {Author: by, Text: "w" + w},
		"options": {Author: by, Offered: []Option{{Option: "go", Consequence: "c" + w}, {Option: "wait", Consequence: "c" + w}}, Recommendation: Option{Option: "go", Reason: "r" + w}},
		"cost":    {Author: by, Options: []Option{{Option: "go", Cost: "1" + w, Undo: "u" + w}, {Option: "wait", Cost: "0" + w, Undo: "u" + w}}}}
}

// open is an item that asks the whole question.
func open(by Author) Item {
	return Item{Kind: "attention_item", SchemaVersion: 1, ID: tid("atn", 1), Revision: 1, Source: "OWNER_GATE", Author: by, Scope: seen, Urgency: "BLOCKING", Condition: "c",
		FirstRaisedAt: time.Unix(0, 1).UTC(), NextAction: "Decide.", State: "OPEN", Answer: "NEEDED", Parts: whole(by)}
}

// TestTheStoresExamplesReadBack reads the items that the store's own tests accept, and writes them again.
func TestTheStoresExamplesReadBack(t *testing.T) {
	var file struct{ Valid []json.RawMessage }
	b, err := os.ReadFile("../store/testdata/records/attention_item.json")
	if err = errors.Join(err, json.Unmarshal(b, &file)); err != nil || len(file.Valid) != 2 {
		t.Fatal(err)
	}
	var items [2]Item
	for n, raw := range file.Valid {
		var want map[string]any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := errors.Join(d.Decode(&want), json.Unmarshal(raw, &items[n])); err != nil {
			t.Fatal(err)
		}
		delete(want, "provenance")
		got, err := items[n].record()
		equal(t, []any{got, err}, []any{want, nil})
	}
	at, i := time.Date(2026, 12, 29, 3, 4, 5, 0, time.UTC), items[0]
	who, fixed := Author{Sender: Ref{Kind: "actor", ID: tid("act", 2)}}, Author{Template: "worker-blocker", Version: 1}
	equal(t, i, Item{Kind: "attention_item", SchemaVersion: 1, ID: tid("atn", 1), Revision: 2, Source: "WORKER_RESULT", Author: fixed, Scope: []Ref{{Kind: "work_item", ID: tid("wi", 1)}, {"validation_target", tid("vt", 1), 2}},
		Urgency: "BLOCKING", Condition: "blocker of wi 1", FirstRaisedAt: at, NextAction: "Choose an option", Deferral: i.Deferral, State: "OPEN", Answer: "NEEDED",
		Unclear: &Unclear{Ref{Kind: "actor", ID: tid("act", 3)}, at.Add(25*time.Minute + 55*time.Second), "Which archive?"}, OwnerAction: &Action{Ref{Kind: "owner_action", ID: tid("oac", 1)}, strings.Repeat("d", 64), "Give access"}, Parts: Parts{
			"needed":         {Author: who, Text: "Decide whether the worker may read the archive"},
			"background":     {Author: Author{Producer: "planner session 7"}, Text: "The archive holds last year's orders"},
			"what_happened":  {Author: fixed, Facts: "The worker reported that it has no access", Evidence: []Ref{{"attempt_report", tid("rpt", 2), 1}}},
			"why_it_matters": {Author: who, Text: "The import can't be finished"},
			"options":        {Author: who, Offered: []Option{{Option: "Give access", Consequence: "The import goes on"}, {Option: "Leave it out", Consequence: "Old orders are missing"}}, Recommendation: Option{Option: "Give access", Reason: "It is read-only"}},
			"cost":           {Author: who, Options: []Option{{Option: "Give access", Cost: "Nothing", Undo: "Take the access away"}, {Option: "Leave it out", Cost: "A day by hand", Undo: "Import them later"}}}}})
	equal(t, *items[1].Closed, Closed{at.Add(55*time.Minute + 55*time.Second + 500*time.Millisecond), "It ran in time again"})
	equal(t, [][]string{i.Missing(), items[1].Missing()}, [][]string{nil, {"why_it_matters"}})
}

func TestWhatNobodyWroteIsMissing(t *testing.T) {
	i := open(planner)
	equal(t, i.Missing(), []string(nil))
	i.Parts = Parts{"background": i.Parts["background"]}
	equal(t, i.Missing(), []string{"needed", "what_happened", "why_it_matters", "options", "cost"})
	i.Answer, i.Parts = "NONE", nil
	equal(t, i.Missing(), []string{"what_happened", "why_it_matters"})
}

func TestABlankTextIsRefused(t *testing.T) {
	for _, text := range []string{"", " ", "\n\t\r", "\u00a0\u2003", "\u2028\v\f\u0085"} {
		i := open(planner)
		i.NextAction = text
		if _, err := i.record(); !errors.Is(err, ErrBlank) {
			t.Errorf("%q: %v", text, err)
		}
	}
	i := open(planner)
	i.Parts["cost"].Options[1].Undo = " "
	if _, err := i.record(); !errors.Is(err, ErrBlank) {
		t.Errorf("in a list: %v", err)
	}
	i = open(planner)
	for _, text := range []string{"<\n\\n", `a Worker's "words"`, `"`, ` " `} {
		i.NextAction = text
		if rec, err := i.record(); err != nil || rec["next_action"] != text {
			t.Error(rec, err)
		}
	}
}

func TestATemplateWritesItsOwnParts(t *testing.T) {
	text, evidence := `a "b" {{.x}}`, slices.Clone(seen)
	for _, c := range []struct {
		name, fact, source, happened, needed string
	}{
		{"factory_check", "found", "FACTORY_CHECK", `PriFly's own checks found this: a "b" {{.x}}`, ""},
		{"worker_result", "words", "WORKER_RESULT", `A Worker's result reports this, in the Worker's own words: "a \"b\" {{.x}}"`, ""},
		{"owner_gate", "decision", "OWNER_GATE", `PriFly has reached, or will reach, a decision that is yours alone: a "b" {{.x}}`,
			"Your direction on this decision: a \"b\" {{.x}}\nThis is not an approval. If a package has to be confirmed, one confirmation follows when it is ready."},
	} {
		f, by, parts, err := write(c.name, map[string]string{c.fact: text}, evidence)
		want := Parts{"what_happened": {Author: Author{Template: c.name, Version: 1}, Facts: c.happened, Evidence: seen}}
		if c.needed != "" {
			want["needed"] = Part{Author: Author{Template: c.name, Version: 1}, Text: c.needed}
		}
		equal(t, []any{f.source, by, parts, err}, []any{c.source, Author{Template: c.name, Version: 1}, want, nil})
	}
	for want, c := range map[string]struct {
		name  string
		facts map[string]string
	}{
		"no template":      {"x", map[string]string{"found": "f"}},
		"no entry":         {"factory_check", map[string]string{"words": "f"}},
		ErrBlank.Error():   {"factory_check", map[string]string{"found": " \n"}},
		"\"more\" of temp": {"factory_check", map[string]string{"found": "f", "more": ""}},
	} {
		if _, _, _, err := write(c.name, c.facts, nil); err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrBlank) != strings.Contains(err.Error(), "blank") {
			t.Errorf("%s: %v", want, err)
		}
	}
	if _, _, parts, _ := write("factory_check", map[string]string{"found": "f"}, nil); parts["what_happened"].Evidence == nil {
		t.Error("no evidence is saved as null")
	}
}
