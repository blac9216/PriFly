package packets

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"testing"
)

const kept = "/run/given"

func moved(t *testing.T, who string, content string) (Manifest, error) {
	t.Helper()
	a := assigned(t, who)
	a.Folder, a.Tool = kept, "tool_0"
	r := Reference{Kind: "file", ID: "x.md", Source: "the repository", Authority: "evidence", Scope: "all", Commit: strings.Repeat("a", 40), Digest: digestOf(content),
		Attached: &Content{Bytes: []byte(content), Digest: digestOf(content), Revision: strings.Repeat("a", 40)}}
	a.Given["inputs.common.governing"] = Input{References: []Reference{r}}
	return Build(inAttempt, who, a, formats(t, contentsB, true))
}

func TestLongContentIsAFileOfItsOwn(t *testing.T) {
	who := "implementer.implementation/v1"
	text := strings.Repeat("a line with ${x}\n", 200)
	m, err := moved(t, who, text)
	if err != nil {
		t.Fatal(err)
	}
	var packet struct {
		References map[string]struct {
			Text      *string
			Digest    string
			Reader    string
			Arguments map[string]string
		}
	}
	_, after, _ := bytes.Cut(m.Instructions, []byte("# job_context\n\n"))
	if err := json.Unmarshal(after, &packet); err != nil {
		t.Fatal(err)
	}
	one := packet.References["inputs.common.governing.1"]
	if one.Text != nil || one.Reader != "tool_0" || path.Dir(one.Arguments["path"]) != kept || string(m.Beside[path.Base(one.Arguments["path"])]) != text || one.Digest != digestOf(text) {
		t.Errorf("%+v", one)
	}
	files := 0
	for name, r := range packet.References {
		if r.Text != nil && len(*r.Text) > short {
			t.Error(name, "is still in the instructions")
		}
		if r.Reader == "tool_0" {
			files++
			if m.Beside[path.Base(r.Arguments["path"])] == nil {
				t.Error(name, "has no file")
			}
		}
	}
	if files < 2 || bytes.Contains(m.Instructions, []byte("a line with")) {
		t.Error(files, "files")
	}
}

func TestTwoRevisionsAreTwoFiles(t *testing.T) {
	a := assigned(t, "implementer.implementation/v1")
	a.Folder, a.Tool = kept, "tool_0"
	var refs []Reference
	for _, revision := range []string{"1", "2"} {
		text := strings.Repeat("revision "+revision+"\n", 300)
		refs = append(refs, Reference{Kind: "record", ID: "x", Source: "factory", Authority: "governing", Scope: "all", Revision: revision, Digest: digestOf(text),
			Attached: &Content{Bytes: []byte(text), Digest: digestOf(text), Revision: revision}})
	}
	a.Given["inputs.common.governing"] = Input{References: refs}
	m, err := Build(inAttempt, "implementer.implementation/v1", a, formats(t, contentsB, true))
	if err != nil {
		t.Fatal(err)
	}
	given := 0
	for _, b := range m.Beside {
		if strings.HasPrefix(string(b), "revision ") {
			given++
		}
	}
	if given != 2 {
		t.Error(given, "files")
	}
	if refs[0].Attached == nil || refs[0].Reader != "" || records["tool_0"] != nil {
		t.Error("the caller's own references or readers were changed")
	}
}

func TestNoLineIsLongerThanAHarnessShows(t *testing.T) {
	who := "implementer.implementation/v1"
	list := "[" + strings.TrimSuffix(strings.Repeat(`"0123456789",`, longest/10), ",") + "]"
	m, err := moved(t, who, list)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, b := range m.Beside {
		var out bytes.Buffer
		found = found || json.Compact(&out, b) == nil && out.String() == list && bytes.Count(b, []byte("\n")) > longest/10
	}
	if !found {
		t.Error("the list isn't there in lines")
	}
	for n, want := range map[int]Reason{longest: "", longest + 1: LongLine} {
		_, err := moved(t, who, strings.Repeat("x", n))
		var no *Refusal
		if errors.As(err, &no) != (want != "") || no != nil && no.Reason != want {
			t.Error(n, err)
		}
	}
	a := assigned(t, who)
	a.Given["assignment.goal"] = Input{Text: strings.Repeat("x", longest)} // and its quotes
	var no *Refusal
	if _, err := Build(inAttempt, who, a, formats(t, contentsB, true)); !errors.As(err, &no) || no.Reason != LongLine {
		t.Error("a goal that no harness shows:", err)
	}
	for n, stays := range map[int]bool{short: true, short + 1: false} {
		if m, err := moved(t, who, strings.Repeat("y", n)); err != nil || bytes.Contains(m.Instructions, []byte(strings.Repeat("y", n))) != stays {
			t.Error(n, "bytes stay in the instructions, or don't:", err)
		}
	}
	if _, err := moved(t, who, strings.Repeat("\xff", short+1)); err == nil {
		t.Error("it isn't text")
	}
}
