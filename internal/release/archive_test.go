package release

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var shared = some(1, 3<<20) // a layer that several images have, in every release
var platform = map[string]string{"os": "linux", "architecture": "amd64"}

// image writes an OCI layout with these layers, and returns the image's two digests.
func image(t *testing.T, dir string, layers ...[]byte) Image {
	t.Helper()
	must(t, os.MkdirAll(filepath.Join(dir, "blobs/sha256"), 0o755))
	put := func(kind string, b []byte) descriptor {
		must(t, os.WriteFile(filepath.Join(dir, "blobs/sha256", sum(b)), b, 0o644))
		return descriptor{MediaType: kind, Digest: "sha256:" + sum(b), Size: int64(len(b))}
	}
	encode := func(v any) []byte { b, err := json.Marshal(v); must(t, err); return b }
	var ds []descriptor
	for _, l := range layers {
		ds = append(ds, put("application/vnd.oci.image.layer.v1.tar+gzip", l))
	}
	config := put("application/vnd.oci.image.config.v1+json", encode(map[string]any{"os": platform["os"], "architecture": platform["architecture"], "for": filepath.Base(dir)}))
	m := put(ociManifest, encode(map[string]any{"schemaVersion": 2, "config": config, "layers": ds}))
	must(t, os.WriteFile(filepath.Join(dir, "index.json"), encode(map[string]any{"manifests": []descriptor{m}}), 0o644))
	return Image{m.Digest, config.Digest}
}

// layouts makes an image for each service, the last one first. Only the controller's own layer depends on seed.
func layouts(t *testing.T, seed uint64, size int) map[string]string {
	t.Helper()
	in, all := t.TempDir(), map[string]string{}
	for _, s := range slices.Backward(Services) {
		own := []byte("a small layer of " + s)
		if s == "controller" {
			own = some(seed, size)
		}
		all[s] = filepath.Join(in, s)
		image(t, all[s], shared, own)
	}
	return all
}

func TestTheArchive(t *testing.T) {
	pack := func(seed uint64, when time.Time) ([]byte, map[string]Image, Archive) {
		var out bytes.Buffer
		from := layouts(t, seed, PartSize+5)
		must(t, filepath.WalkDir(filepath.Dir(from["herdr"]), func(path string, _ os.DirEntry, err error) error {
			return errors.Join(err, os.Chtimes(path, when, when), os.Chmod(path, 0o700))
		}))
		images, a, err := Pack(&out, from)
		must(t, err)
		return out.Bytes(), images, a
	}
	b, images, a := pack(1, time.Unix(1, 0))
	whole := b
	if again, _, _ := pack(1, time.Now()); !bytes.Equal(b, again) {
		t.Error("the same images give another archive")
	}
	_, _, other := pack(2, time.Now())
	if sum(b) != a.SHA256 || int64(len(b)) != a.Size {
		t.Error("the archive is not what it says")
	}
	for _, p := range a.Parts {
		if sum(b[:p.Size]) != p.SHA256 || p.Size > PartSize {
			t.Errorf("part %+v", p)
		}
		b = b[p.Size:]
	}
	differ := 0
	for _, p := range other.Parts {
		if !slices.Contains(a.Parts, p) {
			differ++
		}
	}
	if len(b) != 0 || differ != 3 || len(a.Parts) != 5 || a.Size-a.Parts[0].Size != 512+3<<20+PartSize+2*1024 { // the head, two of the changed layer; the layer that stayed, the end
		t.Errorf("%d of %d parts differ, and %d bytes are left", differ, len(a.Parts), len(b))
	}

	in := map[string][]byte{}
	for r := tar.NewReader(bytes.NewReader(whole)); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		must(t, err)
		if in[h.Name] != nil || h.ModTime.Unix() != 0 || h.Uid+h.Gid != 0 || h.Uname+h.Gname != "" || h.Mode != 0o644 {
			t.Errorf("twice, or not as the others: %+v", h)
		}
		in[h.Name], err = io.ReadAll(r)
		must(t, err)
		if d, ok := strings.CutPrefix(h.Name, "blobs/sha256/"); ok && sum(in[h.Name]) != d {
			t.Error("other bytes:", h.Name)
		}
	}
	var index, load []string // as an engine reads them, written by hand
	for _, s := range []string{"claude-code", "codex-cli", "controller", "herdr", "launcher"} {
		id, own := images[s].Manifest[7:], []byte("a small layer of "+s)
		if s == "controller" {
			own = some(1, PartSize+5)
		}
		index = append(index, fmt.Sprintf(`{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"sha256:%s","size":%d,"annotations":{"io.containerd.image.name":"docker.io/prifly/%s:%s","org.opencontainers.image.ref.name":"%[1]s"}}`, id, len(in["blobs/sha256/"+id]), s, id))
		load = append(load, fmt.Sprintf(`{"Config":"blobs/sha256/%s","Layers":["blobs/sha256/%s","blobs/sha256/%s"],"RepoTags":["prifly/%s:%s"]}`, images[s].Config[7:], sum(shared), sum(own), s, id))
	}
	for name, want := range map[string]string{
		"index.json":    `{"manifests":[` + strings.Join(index, ",") + `],"mediaType":"application/vnd.oci.image.index.v1+json","schemaVersion":2}`,
		"manifest.json": "[" + strings.Join(load, ",") + "]",
		"oci-layout":    `{"imageLayoutVersion":"1.0.0"}`,
	} {
		if string(in[name]) != want {
			t.Errorf("%s is\n%s, not\n%s", name, in[name], want)
		}
	}
	if len(in) != 3+5+5+1+5 { // the images' manifests, settings and layers, of which they share one
		t.Errorf("%d entries", len(in))
	}
}

// Each image is what its own folder says, also where another image's folder has right bytes of the same name.
func TestImagesThatShareAFile(t *testing.T) {
	for what, spoil := range map[string]func(dir string, i Image){
		"the image": func(dir string, i Image) {
			must(t, os.WriteFile(filepath.Join(dir, in(i.Manifest)), regexp.MustCompile(`"layers":\[.*\]`).ReplaceAll(readFile(t, dir, in(i.Manifest)), []byte(`"layers":[]`)), 0o644))
		},
		"its settings": func(dir string, i Image) {
			must(t, os.WriteFile(filepath.Join(dir, in(i.Config)), []byte(`{"os":"linux","architecture":"amd64"}`), 0o644))
		},
		"a layer's size": func(dir string, i Image) {
			b := bytes.Replace(readFile(t, dir, in(i.Manifest)), []byte(`"size":3}`), []byte(`"size":4}`), 1)
			at := bytes.Replace(readFile(t, dir, "index.json"), []byte(i.Manifest[7:]), []byte(sum(b)), 1)
			must(t, errors.Join(os.WriteFile(filepath.Join(dir, in("sha256:"+sum(b))), b, 0o644), os.WriteFile(filepath.Join(dir, "index.json"), at, 0o644)))
		},
	} {
		all := map[string]string{"a": filepath.Join(t.TempDir(), "x"), "b": filepath.Join(t.TempDir(), "x")}
		image(t, all["b"], []byte("one"))
		i := image(t, all["a"], []byte("one"))
		if _, _, err := Pack(io.Discard, all); err != nil {
			t.Fatal(err)
		}
		spoil(all["a"], i)
		if _, _, err := Pack(io.Discard, all); err == nil {
			t.Error("taken:", what)
		}
	}
}

func readFile(t *testing.T, dir, name string) []byte {
	b, err := os.ReadFile(filepath.Join(dir, name))
	must(t, err)
	return b
}

func TestAnImageThatIsNotWhatItSays(t *testing.T) {
	if _, _, err := Pack(io.Discard, nil); err == nil {
		t.Error("an archive of nothing is made")
	}
	index := func(old, new string) func(string, Image) {
		return func(dir string, _ Image) {
			must(t, os.WriteFile(filepath.Join(dir, "index.json"), regexp.MustCompile(old).ReplaceAll(readFile(t, dir, "index.json"), []byte(new)), 0o644))
		}
	}
	for what, spoil := range map[string]func(dir string, i Image){
		"other bytes": func(dir string, _ Image) {
			must(t, os.WriteFile(filepath.Join(dir, "blobs/sha256", sum([]byte("one"))), []byte("two"), 0o644))
		},
		"a layer is missing":      func(dir string, _ Image) { must(t, os.Remove(filepath.Join(dir, "blobs/sha256", sum([]byte("one"))))) },
		"no index":                func(dir string, _ Image) { must(t, os.Remove(filepath.Join(dir, "index.json"))) },
		"several platforms":       index("image.manifest", "image.index"),
		"two images":              index(`\[(.*)\]`, "[$1,$1]"),
		"another size":            index(`"size":`, `"size":1`),
		"another processor":       func(dir string, _ Image) { platform["architecture"] = "arm64"; image(t, dir, []byte("one")) },
		"another system":          func(dir string, _ Image) { platform["os"] = "windows"; image(t, dir, []byte("one")) },
		"no processor":            func(dir string, _ Image) { platform["architecture"] = ""; image(t, dir, []byte("one")) },
		"a way out of the folder": index("sha256:.*?\"", `sha256:../../index.json"`),
	} {
		t.Run(what, func(t *testing.T) {
			dir := t.TempDir()
			t.Cleanup(func() { platform["os"], platform["architecture"] = "linux", "amd64" })
			i := image(t, dir, []byte("one"))
			if _, _, err := Pack(io.Discard, map[string]string{"controller": dir}); err != nil {
				t.Fatal(err)
			}
			spoil(dir, i)
			if _, _, err := Pack(io.Discard, map[string]string{"controller": dir}); err == nil {
				t.Error("taken")
			}
		})
	}
}
