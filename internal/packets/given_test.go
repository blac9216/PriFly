package packets

import (
	"fmt"
	"testing"
)

func TestReadBack(t *testing.T) {
	for _, who := range everyone() {
		a := assigned(t, who)
		m := built(t, who, a, formats(t, contentsA, false))
		g, err := ReadBack(m.JSON, m.Digest, m.Instructions)
		if err != nil {
			t.Fatal(who, err)
		}
		if want := map[bool]string{true: "", false: digestOf(contentsA)}[who == pilot]; g.Contents != want {
			t.Errorf("%s: contents %q, want %q", who, g.Contents, want)
		}
		for name, in := range a.Given {
			if text, empty := g.Text(name); text != in.Text || empty != in.Empty {
				t.Errorf("%s: %s is %q, %q, want %q, %q", who, name, text, empty, in.Text, in.Empty)
			}
		}
		for _, name := range words("no.such.field identity.job_id.text.text references") {
			if text, empty := g.Text(name); text != "" || empty != "" {
				t.Errorf("%s: %s is %q, %q", who, name, text, empty)
			}
		}
		space := []byte(" ")
		for _, wrong := range []struct {
			why          string
			manifest     []byte
			digest       string
			instructions []byte
		}{
			{"manifest", append(space, m.JSON...), m.Digest, m.Instructions},
			{"manifest", nil, digestOf(""), m.Instructions},
			{"instructions", m.JSON, m.Digest, append(space, m.Instructions...)},
			{"instructions", m.JSON, m.Digest, nil},
		} {
			if g, err := ReadBack(wrong.manifest, wrong.digest, wrong.instructions); fmt.Sprint(err) != "packets: "+wrong.why+": malformed" || g.packet != nil || g.Contents != "" {
				t.Errorf("%s: %+v %v, want %s", who, g, err, wrong.why)
			}
		}
	}
}
