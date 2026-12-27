package packets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

var material = strings.Repeat("source material with ${x} and {{x}}\n", 2000)

var commit = strings.Repeat("a1", 20)

func digestOf(s string) string { d := sha256.Sum256([]byte(s)); return hex.EncodeToString(d[:]) }

func whole(revision string) Content {
	return Content{Bytes: []byte(material), Digest: digestOf(material), Revision: revision}
}

// attached and read return a reference to material, by revision and digest.
func attached() Reference {
	c := whole("3")
	return Reference{Kind: "record", ID: "a work item", Source: "factory", Authority: "governing", Scope: "all of it",
		Revision: "3", Digest: digestOf(material), Attached: &c}
}

func read() Reference {
	r := attached()
	r.Attached, r.Reader, r.Args = nil, "records", map[string]string{"id": "a work item"}
	return r
}

type attempt struct{}

// resolve resolves r with a reader called records that answers with c. It reports whether
// that reader was asked. The reader answers only in the attempt's context.
func resolve(r Reference, c Content) (got Resolved, why Reason, asked bool) {
	readers := map[string]Reader{"none": nil, "records": func(ctx context.Context, args map[string]string) Content {
		if asked = true; ctx.Value(attempt{}) == nil || args["id"] != r.Args["id"] {
			return Content{Unavailable: true}
		}
		clear(args)
		return c
	}}
	got, why = r.resolve(context.WithValue(context.Background(), attempt{}, true), readers)
	return got, why, asked
}

func refused(t *testing.T, r Reference, c Content, want Reason) {
	t.Helper()
	got, why, asked := resolve(r, c)
	if why != want || !reflect.DeepEqual(got, Resolved{}) {
		t.Errorf("got %+v, %q; want nothing and %q", got, why, want)
	}
	if asked && (want == Malformed || want == NotText || want == Placeholder) {
		t.Errorf("a reader was asked for a reference refused as %q", want)
	}
}

func TestExactContentIsAccepted(t *testing.T) {
	bare := read()
	bare.Args = nil
	for how, r := range map[string]Reference{"attached": attached(), "read": read(), "read without arguments": bare} {
		for _, id := range []struct{ revision, commit, digest string }{
			{"3", "", digestOf(material)}, {"9223372036854775807", "", digestOf(material)},
			{"", commit, digestOf(material)}, {"", commit, ""}, {"", digestOf("a commit"), ""},
		} {
			for _, authority := range []string{"governing", "evidence"} {
				r.Revision, r.Commit, r.Digest, r.Authority = id.revision, id.commit, id.digest, authority
				c, want := whole(id.revision+id.commit), Resolved{Reference: r}
				if r.Attached != nil {
					r.Attached, want.Attached, want.Text = &c, nil, material
				}
				want.Digest = digestOf(material)
				if got, why, _ := resolve(r, c); why != "" || !reflect.DeepEqual(got, want) {
					t.Errorf("%s: got %+v, %q; want %+v", how, got, why, want)
				}
			}
		}
	}
}

// TestOrdinaryInputIsAccepted holds inputs that a rule could refuse by being too strict.
func TestOrdinaryInputIsAccepted(t *testing.T) {
	odd := strings.Repeat("größe\n$HOME {x} }} $ {", 200) // no placeholder
	r := attached()
	r.Kind, r.ID, r.Source, r.Scope = odd, odd, odd, odd
	for name, content := range map[string]string{"text": odd, "empty": "", "NUL": "a\x00b"} {
		r.Digest = digestOf(content)
		r.Attached = &Content{Bytes: []byte(content), Digest: r.Digest, Revision: "3"}
		r.Args = map[string]string{}
		if got, why, _ := resolve(r, Content{}); why != "" || got.Text != content || got.ID != odd {
			t.Errorf("%s: got %+v, %q", name, got, why)
		}
	}

	r = read()
	r.Args["path"], r.Args["größe"] = odd, "2"
	r.Digest = digestOf("\xff\x00")
	got, why, _ := resolve(r, Content{Bytes: []byte("\xff\x00"), Digest: r.Digest, Revision: "3"})
	if why != "" || got.Text != "" {
		t.Errorf("binary content behind a reader: got %+v, %q", got, why)
	}
	want := map[string]string{"id": "a work item", "path": odd, "größe": "2"}
	r.Args["id"] = "changed by the caller"
	if !reflect.DeepEqual(got.Args, want) {
		t.Errorf("the arguments became %q", got.Args)
	}
}

// TestOtherContentIsRefused changes what a reader returned or what was attached.
func TestOtherContentIsRefused(t *testing.T) {
	says := func(revision string) func(*Content) { return func(c *Content) { c.Revision = revision } }
	for name, c := range map[string]struct {
		want  Reason
		spoil func(*Content)
	}{
		"one byte short":             {"truncated", func(c *Content) { c.Bytes = c.Bytes[:len(c.Bytes)-1] }},
		"no bytes":                   {"truncated", func(c *Content) { c.Bytes = nil }},
		"no digest":                  {"truncated", func(c *Content) { c.Digest = "" }},
		"digest in capitals":         {"truncated", func(c *Content) { c.Digest = strings.ToUpper(c.Digest) }},
		"other content":              {"wrong_digest", func(c *Content) { c.Bytes, c.Digest = []byte("other"), digestOf("other") }},
		"short, with its own digest": {"wrong_digest", func(c *Content) { c.Bytes, c.Digest = c.Bytes[:9], digestOf(material[:9]) }},
		"empty, with its own digest": {"wrong_digest", func(c *Content) { c.Bytes, c.Digest = nil, digestOf("") }},
		"no revision":                {"wrong_revision", says("")}, "a later one": {"wrong_revision", says("30")}, "an earlier one": {"wrong_revision", says("2")},
		"a space after it": {"wrong_revision", says("3 ")}, "a zero before it": {"wrong_revision", says("03")},
		"unavailable":                   {"unavailable", func(c *Content) { *c = Content{Unavailable: true} }},
		"unavailable, with the content": {"unavailable", func(c *Content) { c.Unavailable = true }},
		"nothing said":                  {"wrong_revision", func(c *Content) { *c = Content{} }},
	} {
		t.Run(name, func(t *testing.T) {
			spoiled := whole("3")
			c.spoil(&spoiled)
			refused(t, read(), spoiled, c.want)
			r := attached()
			r.Attached = &spoiled
			refused(t, r, Content{}, c.want)
		})
	}
	r := read()
	r.Revision, r.Commit, r.Digest = "", commit, ""
	refused(t, r, Content{Bytes: []byte(material[1:]), Digest: digestOf(material), Revision: commit}, "truncated")
	for _, other := range []string{strings.Repeat("b2", 20), strings.ToUpper(commit), commit + "0", commit[:39], " " + commit} {
		refused(t, r, whole(other), "wrong_revision")
	}
	r.Digest = digestOf("other")
	refused(t, r, whole(commit), "wrong_digest")
}

func TestMalformedReferences(t *testing.T) {
	for name, c := range map[string]struct {
		want   Reason
		from   func() Reference
		change func(*Reference)
	}{
		"attached and a reader": {"malformed", attached, func(r *Reference) { r.Reader = "records" }},
		"attached with args":    {"malformed", attached, func(r *Reference) { r.Args = read().Args }},
		"neither":               {"malformed", attached, func(r *Reference) { r.Attached = nil }},
		"unknown reader":        {"unresolved", read, func(r *Reference) { r.Reader = "record" }},
		"nil reader":            {"unresolved", read, func(r *Reference) { r.Reader = "none" }},
		"other authority":       {"malformed", attached, func(r *Reference) { r.Authority = "Governing" }},
		"no identity":           {"malformed", attached, func(r *Reference) { r.Revision, r.Attached.Revision = "", "" }},
		"no digest":             {"malformed", attached, func(r *Reference) { r.Digest = "" }},
		"short digest":          {"malformed", attached, func(r *Reference) { r.Digest = r.Digest[1:] }},
		"digest in capitals":    {"malformed", attached, func(r *Reference) { r.Digest = strings.ToUpper(r.Digest) }},
		"long digest":           {"malformed", attached, func(r *Reference) { r.Digest += "0" }},
		"both identities":       {"malformed", attached, func(r *Reference) { r.Commit, r.Attached.Revision = commit, commit }},
		"not UTF-8": {"not_text", attached, func(r *Reference) {
			*r.Attached = Content{[]byte{0xff}, digestOf("\xff"), "3", false}
			r.Digest = digestOf("\xff")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := c.from()
			c.change(&r)
			refused(t, r, whole("3"), c.want)
		})
	}
	for _, moving := range []string{"latest", "0", "03", "-3", "3.0", "3 ", "+3", "9223372036854775808", "main", commit} {
		r, c := read(), whole(moving)
		r.Revision = moving
		refused(t, r, c, "malformed")
	}
	for _, moving := range []string{"HEAD", "main", commit[1:], commit + "0", strings.ToUpper(commit)} {
		r, c := read(), whole(moving)
		r.Revision, r.Commit = "", moving
		refused(t, r, c, "malformed")
	}
}

// TestEveryTextIsChecked puts a bad value into each text of a reference in turn.
func TestEveryTextIsChecked(t *testing.T) {
	texts := map[string]func(*Reference, string){
		"kind": func(r *Reference, v string) { r.Kind = v }, "ID": func(r *Reference, v string) { r.ID = v },
		"source": func(r *Reference, v string) { r.Source = v }, "authority": func(r *Reference, v string) { r.Authority = v },
		"scope": func(r *Reference, v string) { r.Scope = v }, "revision": func(r *Reference, v string) { r.Revision = v },
		"commit": func(r *Reference, v string) { r.Commit = v }, "digest": func(r *Reference, v string) { r.Digest = v },
		"reader": func(r *Reference, v string) { r.Reader = v }, "argument": func(r *Reference, v string) { r.Args["more"] = v },
		"argument name": func(r *Reference, v string) { r.Args[v] = "x" },
	}
	for name, put := range texts {
		for value, want := range map[string]Reason{"a ${b} c": "placeholder", "${b": "placeholder", "{{b}}": "placeholder",
			"\xff": "not_text", " \n": "malformed", "": "malformed"} {
			if value == "" && name == "commit" {
				continue // a reference by revision has none
			}
			r := read()
			put(&r, value)
			refused(t, r, whole("3"), want)
		}
	}
}
