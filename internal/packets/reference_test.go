package packets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
)

const material = "source material with ${x} and {{x}}\n"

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

// resolve resolves r with one reader, called records, that answers with c.
func resolve(r Reference, c Content) (Resolved, Reason) {
	return r.resolve(context.Background(), map[string]Reader{"none": nil,
		"records": func(_ context.Context, args map[string]string) Content {
			if args["id"] != "a work item" {
				return Content{Unavailable: true}
			}
			args["id"] = "changed by the reader"
			return c
		}})
}

func refused(t *testing.T, r Reference, c Content, want Reason) {
	t.Helper()
	if got, why := resolve(r, c); why != want || !reflect.DeepEqual(got, Resolved{}) {
		t.Errorf("got %+v, %q; want nothing and %q", got, why, want)
	}
}

func TestExactContentIsAccepted(t *testing.T) {
	for how, r := range map[string]Reference{"attached": attached(), "read": read()} {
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
				if got, why := resolve(r, c); why != "" || !reflect.DeepEqual(got, want) {
					t.Errorf("%s: got %+v, %q; want %+v", how, got, why, want)
				}
			}
		}
	}
}

// TestOrdinaryInputIsAccepted holds inputs that a rule could refuse by being too strict.
func TestOrdinaryInputIsAccepted(t *testing.T) {
	const odd = "größe\n$HOME {x} }} $ {" // no placeholder
	r := attached()
	r.Kind, r.ID, r.Source, r.Scope = odd, odd, odd, odd
	for name, content := range map[string]string{"text": odd, "empty": "", "NUL": "a\x00b"} {
		r.Digest = digestOf(content)
		r.Attached = &Content{Bytes: []byte(content), Digest: r.Digest, Revision: "3"}
		r.Args = map[string]string{}
		if got, why := resolve(r, Content{}); why != "" || got.Text != content || got.ID != odd {
			t.Errorf("%s: got %+v, %q", name, got, why)
		}
	}

	r = read()
	r.Args["path"], r.Args["größe"] = odd, "2"
	r.Digest = digestOf("\xff\x00")
	got, why := resolve(r, Content{Bytes: []byte("\xff\x00"), Digest: r.Digest, Revision: "3"})
	if why != "" || got.Text != "" {
		t.Errorf("binary content behind a reader: got %+v, %q", got, why)
	}
	want := map[string]string{"id": "a work item", "path": odd, "größe": "2"}
	r.Args["id"] = "changed by the caller"
	if !reflect.DeepEqual(got.Args, want) {
		t.Errorf("the arguments became %q", got.Args)
	}
}

// TestReaderIsAsked checks what the named reader receives, and that no reader is asked for a
// malformed reference.
func TestReaderIsAsked(t *testing.T) {
	type key struct{}
	asked := 0
	readers := map[string]Reader{"records": func(ctx context.Context, args map[string]string) Content {
		if asked++; ctx.Value(key{}) != "the attempt" || !reflect.DeepEqual(args, read().Args) {
			t.Errorf("the reader was given %v, %q", ctx.Value(key{}), args)
		}
		return whole("3")
	}, "files": func(context.Context, map[string]string) Content {
		t.Error("another reader was asked")
		return Content{}
	}}
	ctx := context.WithValue(context.Background(), key{}, "the attempt")
	if _, why := read().resolve(ctx, readers); why != "" || asked != 1 {
		t.Errorf("got %q after %d reads", why, asked)
	}
	bad := read()
	bad.Scope = ""
	if _, why := bad.resolve(ctx, readers); why != Malformed || asked != 1 {
		t.Errorf("got %q after %d reads", why, asked)
	}
}

// TestOtherContentIsRefused changes what a reader returned or what was attached.
func TestOtherContentIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		want  Reason
		spoil func(*Content)
	}{
		"one byte short":                {Truncated, func(c *Content) { c.Bytes = c.Bytes[:len(c.Bytes)-1] }},
		"no bytes":                      {Truncated, func(c *Content) { c.Bytes = nil }},
		"no digest":                     {Truncated, func(c *Content) { c.Digest = "" }},
		"digest in capitals":            {Truncated, func(c *Content) { c.Digest = strings.ToUpper(c.Digest) }},
		"other content":                 {WrongDigest, func(c *Content) { c.Bytes, c.Digest = []byte("other"), digestOf("other") }},
		"short, with its own digest":    {WrongDigest, func(c *Content) { c.Bytes, c.Digest = c.Bytes[:9], digestOf(material[:9]) }},
		"empty, with its own digest":    {WrongDigest, func(c *Content) { c.Bytes, c.Digest = nil, digestOf("") }},
		"a later revision":              {WrongRevision, func(c *Content) { c.Revision = "4" }},
		"an earlier revision":           {WrongRevision, func(c *Content) { c.Revision = "2" }},
		"no revision":                   {WrongRevision, func(c *Content) { c.Revision = "" }},
		"unavailable":                   {Unavailable, func(c *Content) { *c = Content{Unavailable: true} }},
		"unavailable, with the content": {Unavailable, func(c *Content) { c.Unavailable = true }},
		"nothing said":                  {WrongRevision, func(c *Content) { *c = Content{} }},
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
	short := whole(commit)
	short.Bytes = short.Bytes[1:]
	refused(t, r, short, Truncated)
	refused(t, r, whole(strings.Repeat("b2", 20)), WrongRevision)
	r.Digest = digestOf("other")
	refused(t, r, whole(commit), WrongDigest)
}

func TestMalformedReferences(t *testing.T) {
	for name, c := range map[string]struct {
		want   Reason
		from   func() Reference
		change func(*Reference)
	}{
		"attached and a reader": {Malformed, attached, func(r *Reference) { r.Reader = "records" }},
		"attached with args":    {Malformed, attached, func(r *Reference) { r.Args = read().Args }},
		"neither":               {Malformed, attached, func(r *Reference) { r.Attached = nil }},
		"unknown reader":        {Unresolved, read, func(r *Reference) { r.Reader = "record" }},
		"nil reader":            {Unresolved, read, func(r *Reference) { r.Reader = "none" }},
		"other authority":       {Malformed, attached, func(r *Reference) { r.Authority = "Governing" }},
		"no identity":           {Malformed, attached, func(r *Reference) { r.Revision, r.Attached.Revision = "", "" }},
		"no digest":             {Malformed, attached, func(r *Reference) { r.Digest = "" }},
		"short digest":          {Malformed, attached, func(r *Reference) { r.Digest = r.Digest[1:] }},
		"digest in capitals":    {Malformed, attached, func(r *Reference) { r.Digest = strings.ToUpper(r.Digest) }},
		"long digest":           {Malformed, attached, func(r *Reference) { r.Digest += "0" }},
		"both identities":       {Malformed, attached, func(r *Reference) { r.Commit, r.Attached.Revision = commit, commit }},
		"not UTF-8": {NotText, attached, func(r *Reference) {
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
		refused(t, r, c, Malformed)
	}
	for _, moving := range []string{"HEAD", "main", commit[1:], commit + "0", strings.ToUpper(commit)} {
		r, c := read(), whole(moving)
		r.Revision, r.Commit = "", moving
		refused(t, r, c, Malformed)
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
		for value, want := range map[string]Reason{"a ${b} c": Placeholder, "${b": Placeholder, "{{b}}": Placeholder,
			"\xff": NotText, " \n": Malformed, "": Malformed} {
			if value == "" && name == "commit" {
				continue // a reference by revision has none
			}
			r := read()
			put(&r, value)
			refused(t, r, whole("3"), want)
		}
	}
}
