package release

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// some gives bytes that are the same for the same seed.
func some(seed uint64, size int) []byte {
	b := make([]byte, size)
	rand.NewChaCha8([32]byte{byte(seed)}).Read(b)
	return b
}

func TestTheManifest(t *testing.T) {
	d := func(c string) string { return strings.Repeat(c, 64) }
	good := Manifest{Schema: Schema, Commit: strings.Repeat("a", 40), Database: strings.Repeat("2", 20) + "_first-change", Tools: map[string]string{"x": "1"},
		Images: map[string]Image{}, Files: map[string]Part{}, Archive: Archive{Part{d("c"), 7}, []Part{{d("1"), 3}, {d("2"), 4}}}}
	for _, s := range Services {
		good.Images[s] = Image{"sha256:" + d("a"), "sha256:" + d("b")}
	}
	for _, f := range Files {
		good.Files[f] = Part{d("f"), 5}
	}
	b, err := good.Bytes()
	must(t, err)
	digest := sum(b)
	if m, err := Parse(b, digest); err != nil || !reflect.DeepEqual(m, good) {
		t.Errorf("%+v, %v", m, err)
	}
	if name := good.Images["launcher"].name("launcher"); name != "prifly/launcher:"+d("a") {
		t.Error(name)
	}
	if _, err := Parse(b, sum([]byte("another"))); !errors.Is(err, ErrNotIt) {
		t.Error("another manifest is taken")
	}
	bads := []string{string(b) + "{}", "", "null", strings.TrimSpace(string(b))}
	for _, r := range [][2]string{
		{`"tools"`, `"more": 1, "tools"`},                         // an unknown field
		{`"commit"`, `"commit": "` + d("e")[:40] + `", "commit"`}, // each of these twice
		{`"launcher"`, `"launcher": {}, "launcher"`},
		{`"config"`, `"config": "", "config"`},
		{`"commit"`, `"COMMIT"`},
	} {
		bad := strings.Replace(string(b), r[0], r[1], 1)
		if bad == string(b) {
			t.Fatal("not found:", r[0])
		}
		bads = append(bads, bad)
	}
	for n, lines := 0, strings.SplitAfter(string(b), "\n"); n < len(lines)-1; n++ { // each field, value and bracket left out, and given twice
		bads = append(bads, strings.Join(slices.Concat(lines[:n], lines[n+1:]), ""), strings.Join(slices.Concat(lines[:n+1], lines[n:]), ""))
	}
	for _, bad := range bads {
		if m, err := Parse([]byte(bad), sum([]byte(bad))); !errors.Is(err, ErrNotIt) || !reflect.DeepEqual(m, Manifest{}) {
			t.Errorf("taken: %s", bad)
		}
	}
	for what, change := range map[string]func(m *Manifest){
		"form":          func(m *Manifest) { m.Schema = "prifly.release/v2" },
		"commit":        func(m *Manifest) { m.Commit = "main" },
		"database":      func(m *Manifest) { m.Database = "" },
		"database form": func(m *Manifest) { m.Database += ".sql" },
		"commit's end":  func(m *Manifest) { m.Commit += "\n" },
		"image's end": func(m *Manifest) {
			m.Images["launcher"] = Image{m.Images["launcher"].Manifest + "0", m.Images["launcher"].Config}
		},
		"digest's case":  func(m *Manifest) { m.Archive.SHA256 = strings.ToUpper(m.Archive.SHA256) },
		"tools":          func(m *Manifest) { m.Tools = nil },
		"tool's version": func(m *Manifest) { m.Tools["y"] = "" },
		"tool's name":    func(m *Manifest) { m.Tools[""] = "1" },
		"missing image":  func(m *Manifest) { delete(m.Images, "launcher") },
		"unknown image":  func(m *Manifest) { m.Images["other"] = m.Images["launcher"] },
		"an image's tag": func(m *Manifest) { m.Images["launcher"] = Image{"latest", m.Images["launcher"].Config} },
		"no config":      func(m *Manifest) { m.Images["launcher"] = Image{Manifest: m.Images["launcher"].Manifest} },
		"missing file":   func(m *Manifest) { delete(m.Files, "prifly") },
		"file's way out": func(m *Manifest) { m.Files["../x"] = m.Files["prifly"]; delete(m.Files, "prifly") },
		"file's digest":  func(m *Manifest) { m.Files["prifly"] = Part{"", 3} },
		"file's size":    func(m *Manifest) { m.Files["prifly"] = Part{m.Archive.SHA256, 0} },
		"large part": func(m *Manifest) {
			m.Archive.Parts[1].Size, m.Archive.Size = PartSize+1, m.Archive.Size+1+PartSize-m.Archive.Parts[1].Size
		},
		"missing part":     func(m *Manifest) { m.Archive.Parts = m.Archive.Parts[1:] },
		"no archive":       func(m *Manifest) { m.Archive.Parts, m.Archive.Size = nil, 0 },
		"archive's digest": func(m *Manifest) { m.Archive.SHA256 = "" },
	} {
		m, err := Parse(b, digest)
		must(t, err)
		change(&m)
		if _, err := m.Bytes(); err == nil {
			t.Error(what, "is taken")
		}
	}
}

func TestTheParts(t *testing.T) {
	body := some(1, PartSize+PartSize/2)
	cut := func(at ...int) ([]byte, []Part) { // writes the bytes in runs that end at these places, and cuts at 9
		var out bytes.Buffer
		c, from := &cutter{w: &out, whole: sha256.New(), part: sha256.New()}, 0
		for _, to := range append(at, len(body)) {
			n, err := c.Write(body[from:to])
			must(t, err)
			if from += n; from == 9 {
				c.cut()
				c.cut() // there is no empty part
			}
		}
		c.cut()
		if got := hex.EncodeToString(c.whole.Sum(nil)); got != sum(body) || c.a.Size != int64(len(body)) {
			t.Errorf("the whole is %s, %d bytes", got, c.a.Size)
		}
		return out.Bytes(), c.a.Parts
	}
	b, parts := cut(9)
	want := []Part{{sum(body[:9]), 9}, {sum(body[9 : 9+PartSize]), PartSize}, {sum(body[9+PartSize:]), int64(len(body)) - 9 - PartSize}}
	if !bytes.Equal(b, body) || !slices.Equal(parts, want) {
		t.Errorf("parts: %+v", parts)
	}
	if _, more := cut(9, 10, PartSize, PartSize+11); !slices.Equal(more, want) {
		t.Errorf("other writes give other parts: %+v", more)
	}
	for size, want := range map[int]int{PartSize - 1: 1, PartSize: 1, PartSize + 1: 2, 0: 0} {
		c := &cutter{w: io.Discard, whole: sha256.New(), part: sha256.New()}
		_, err := c.Write(body[:size])
		must(t, err)
		if c.cut(); len(c.a.Parts) != want || c.a.Size != int64(size) {
			t.Errorf("%d bytes are %d parts of %d bytes", size, len(c.a.Parts), c.a.Size)
		}
	}
	if n, err := (&cutter{w: refuses{}, whole: sha256.New(), part: sha256.New()}).Write(body); err == nil || n != 0 {
		t.Error("a disk that is full:", n, err)
	}
}

type refuses struct{}

func (refuses) Write([]byte) (int, error) { return 0, io.ErrShortWrite }
