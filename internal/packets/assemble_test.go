package packets

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/prompts"
)

const plenty = 1 << 24

// TestEverythingIsThere compares the whole encoding with what was given, first with every field
// and then with all that may be empty marked so at once.
func TestEverythingIsThere(t *testing.T) {
	large := strings.Repeat("größe <&> \u2028 {x}\n", 25000) // 500,000 bytes
	for who := range emptiable {
		given := complete(t, who)
		given["identity.factory"] = Input{Text: large}
		many := []Reference{about("large", 1)} // a collection keeps its order, and may name the same content twice
		many[0].Digest, many[0].Attached = digestOf(large), &Content{[]byte(large), digestOf(large), "3", false}
		for i := range 400 {
			many = append(many, about(strconv.Itoa(999-i), i))
		}
		for _, name := range []string{"inputs.common.governing", "inputs.orientation", "continuation.checkpoints"} {
			if _, ok := given[name]; ok {
				given[name] = Input{References: append(many, many[1])}
			}
		}
		everythingIsThere(t, who, given)
		markEmpty(given, who)
		everythingIsThere(t, who, given)
	}
	given := complete(t, reviewer)
	given["authority.release"].References[0] = Reference{Kind: "x", ID: "x", Source: "x", Authority: "evidence", Scope: "x", Commit: commit,
		Attached: &Content{Digest: digestOf(""), Revision: commit}}
	got, err := assembleFor(reviewer, given, plenty)
	want := map[string]any{"kind": "x", "id": "x", "source": "x", "authority": "evidence", "scope": "x", "commit": commit, "digest": digestOf(""), "text": ""}
	if r := decode(got)["references"].(map[string]any)["authority.release.1"]; err != nil || !reflect.DeepEqual(r, want) {
		t.Errorf("empty content by commit became %v, %v", r, err)
	}
	r := about("no arguments", 0)
	r.Args, contents[""] = nil, contents[r.ID]
	given["authority.release"].References[0] = r
	got, err = assembleFor(reviewer, given, plenty)
	if !strings.Contains(string(got.JSON), `{"arguments":null,"authority":"governing","digest":"`+r.Digest) {
		t.Errorf("a reader without arguments: %v", err)
	}
}

func everythingIsThere(t *testing.T, who string, given map[string]Input) {
	t.Helper()
	got, err := assembleFor(who, given, plenty)
	again, _ := assembleFor(who, given, plenty)
	if err != nil || !bytes.Equal(got.JSON, again.JSON) {
		t.Fatalf("%s: %v, or other bytes the second time", who, err)
	}
	want := map[string]any{"identity.schema_version": map[string]any{"text": "1"}, "identity.digest": map[string]any{"text": got.Digest}}
	if j, err := prompts.ForJob(who); err == nil {
		for name, text := range map[string]string{"job": who, "role": j.Role.Name, "shared_text": j.Shared.Name, "job_text": j.Module.Name} {
			want["identity."+name] = map[string]any{"text": text}
		}
	} else {
		want["identity.pilot_text"] = map[string]any{"text": prompts.ForPilot().Text.Name}
	}
	references := map[string]any{}
	for name, in := range given {
		var names []any
		for i, r := range in.References {
			names = append(names, name+"."+strconv.Itoa(i+1))
			m := map[string]any{"kind": r.Kind, "id": r.ID, "source": r.Source, "authority": r.Authority, "scope": r.Scope, "revision": r.Revision, "digest": r.Digest}
			if r.Attached != nil {
				m["text"] = string(r.Attached.Bytes)
			} else {
				m["reader"], m["arguments"] = r.Reader, map[string]any{"first": r.ID[:1], "rest": r.ID[1:]}
			}
			references[names[i].(string)] = m
		}
		want[name] = map[string]any{"text": in.Text, "empty": in.Empty, "references": names}
		maps.DeleteFunc(want[name].(map[string]any), func(k string, v any) bool { return v == "" || k == "references" && names == nil })
	}
	top := decode(got)
	if !reflect.DeepEqual(top["references"], references) {
		t.Errorf("%s: other references", who)
	}
	delete(top, "references")
	have := map[string]any{}
	flatten(have, "", top)
	for name := range have {
		if !reflect.DeepEqual(have[name], want[name]) {
			t.Errorf("%s: %s became %.300v, want %.300v", who, name, have[name], want[name])
		}
	}
	stated := `"digest":{"text":"` + got.Digest + `"},`
	if len(have) != len(want) || digestOf(strings.Replace(string(got.JSON), stated, "", 1)) != got.Digest {
		t.Errorf("%s: %d fields, want %d, or another digest than %s", who, len(have), len(want), got.Digest)
	}
}

func decode(got Packet) (top map[string]any) {
	_ = json.Unmarshal(got.JSON, &top)
	return top
}

// flatten puts the fields in m into out by their full names. A field's own members are no
// objects. Those that are belong to a field in it.
func flatten(out map[string]any, prefix string, m map[string]any) {
	own := map[string]any{}
	for name, v := range m {
		if inner, ok := v.(map[string]any); ok {
			flatten(out, prefix+name+".", inner)
		} else {
			own[name], out[strings.TrimSuffix(prefix, ".")] = v, own
		}
	}
}

func TestMissingGroupIsNamed(t *testing.T) {
	each(t, func(who, name string, given map[string]Input) {
		group := name[:strings.LastIndex(name, ".")+1]
		first, category := name, given[group+"category"].Text
		maps.DeleteFunc(given, func(n string, _ Input) bool {
			if strings.HasPrefix(n, group) {
				first = min(first, n)
			}
			return strings.HasPrefix(n, group)
		})
		if category != "" {
			first = "tools." + category
		}
		refusedField(t, who, given, plenty, first, "missing")
	})
}

// markEmpty marks everything that who may be given empty.
func markEmpty(given map[string]Input, who string) {
	for name := range given {
		if slices.Contains(strings.Fields(emptiable[who]), name[strings.LastIndex(name, ".")+1:]) {
			given[name] = Input{Empty: "there is no " + name}
		}
	}
}

// TestFirstAttempt gives one reason for the whole continuation, beside all other empty fields.
func TestFirstAttempt(t *testing.T) {
	for who := range emptiable {
		given := complete(t, who)
		markEmpty(given, who)
		maps.DeleteFunc(given, func(n string, _ Input) bool { return strings.HasPrefix(n, "continuation.") })
		for want, in := range map[Reason]Input{"": {Empty: "first attempt"}, "empty_without_reason": {Empty: " "}, "missing": {},
			"malformed": {Text: "first attempt"}, "placeholder": {Empty: "${x}"}} {
			if given["continuation"] = in; who == pilot {
				want = "undeclared"
			}
			if want != "" {
				refusedField(t, who, given, plenty, "continuation", want)
			} else {
				everythingIsThere(t, who, given)
			}
		}
		if who != pilot {
			given["continuation"] = Input{References: []Reference{about("first attempt", 1)}}
			refusedField(t, who, given, plenty, "continuation", "malformed")
			given["continuation"], given["continuation.changes"] = Input{Empty: "first attempt"}, Input{Text: "x"}
			refusedField(t, who, given, plenty, "continuation.changes", "undeclared")
		}
	}
}

func TestSizeLimit(t *testing.T) {
	for who := range emptiable {
		given := complete(t, who)
		whole, err := assembleFor(who, given, plenty)
		if err != nil {
			t.Fatal(err)
		}
		refusedField(t, who, given, 0, "limit", "no_size_limit")
		refusedField(t, who, given, -1, "limit", "no_size_limit")
		refusedField(t, who, given, len(whole.JSON)-1, "limit", "over_the_size_limit")
		if got, err := assembleFor(who, given, len(whole.JSON)); err != nil || !bytes.Equal(got.JSON, whole.JSON) {
			t.Errorf("%s: the exact size was refused: %v", who, err)
		}
	}
}
