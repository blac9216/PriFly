package release

import (
	"archive/tar"
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// alone is from how many bytes on a file in the archive begins a part and ends one. So a layer that the last release had
// too is the same parts again, and is not sent again.
const alone = 1 << 20

// file is one of an image's files, as large as every image says that has it. The archive's writer refuses another size.
type file struct {
	path string
	size int64
}

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

const (
	ociManifest = "application/vnd.oci.image.manifest.v1+json"
	ociIndex    = "application/vnd.oci.image.index.v1+json"
)

// Pack writes the images, each an OCI layout in a folder of its own, as one archive that docker load takes. The same
// images give the same bytes.
func Pack(w io.Writer, layouts map[string]string) (map[string]Image, Archive, error) {
	if len(layouts) == 0 {
		return nil, Archive{}, errors.New("there is no image")
	}
	images, blobs := map[string]Image{}, map[string]file{}
	var index []descriptor
	var load []map[string]any // what an engine reads that keeps images in the older way
	for _, service := range slices.Sorted(maps.Keys(layouts)) {
		d, config, layers, err := layout(layouts[service], blobs)
		if err != nil {
			return nil, Archive{}, fmt.Errorf("the image of %s: %w", service, err)
		}
		i := Image{d.Digest, config}
		d.Annotations = map[string]string{"io.containerd.image.name": "docker.io/" + i.name(service), "org.opencontainers.image.ref.name": strings.TrimPrefix(d.Digest, "sha256:")}
		images[service], index = i, append(index, d)
		load = append(load, map[string]any{"Config": in(config), "RepoTags": []string{i.name(service)}, "Layers": layers})
	}
	c := &cutter{w: w, whole: sha256.New(), part: sha256.New()}
	t := tar.NewWriter(c)
	put := func(name string, size int64, from io.Reader) error {
		if err := t.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0o644, Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		_, err := io.Copy(t, from)
		return err
	}
	for _, f := range []struct {
		name string
		what any
	}{{"index.json", map[string]any{"schemaVersion": 2, "mediaType": ociIndex, "manifests": index}}, {"manifest.json", load}, {"oci-layout", map[string]string{"imageLayoutVersion": "1.0.0"}}} {
		b, err := json.Marshal(f.what)
		if err == nil {
			err = put(f.name, int64(len(b)), bytes.NewReader(b))
		}
		if err != nil {
			return nil, Archive{}, err
		}
	}
	large := func(digest string) int { return min(1, int(blobs[digest].size/alone)) }
	for _, digest := range slices.SortedFunc(maps.Keys(blobs), func(a, b string) int { return cmp.Or(large(a)-large(b), cmp.Compare(a, b)) }) {
		if large(digest) == 1 {
			if err := t.Flush(); err != nil {
				return nil, Archive{}, err
			}
			c.cut()
		}
		err := read(blobs[digest].path, func(f io.Reader) error {
			sum := sha256.New()
			if err := put(in(digest), blobs[digest].size, io.TeeReader(f, sum)); err != nil {
				return err
			} else if "sha256:"+hex.EncodeToString(sum.Sum(nil)) != digest {
				return fmt.Errorf("%s holds other bytes", digest)
			}
			return nil
		})
		if err != nil {
			return nil, Archive{}, err
		}
	}
	if err := t.Flush(); err != nil {
		return nil, Archive{}, err
	}
	c.cut() // the archive's end is no part of the last layer's
	if err := t.Close(); err != nil {
		return nil, Archive{}, err
	}
	c.cut()
	c.a.SHA256 = hex.EncodeToString(c.whole.Sum(nil))
	return images, c.a, nil
}

func in(digest string) string { return "blobs/sha256/" + strings.TrimPrefix(digest, "sha256:") }

func read(path string, with func(io.Reader) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return with(f)
}

// layout reads what a folder says of its one image, which must be for linux/amd64. Pack checks that each digest is its
// bytes'. It adds the image's files to blobs.
func layout(dir string, blobs map[string]file) (d descriptor, config string, layers []string, err error) {
	var index struct{ Manifests []descriptor }
	var image struct {
		Config descriptor
		Layers []descriptor
	}
	parse := func(name, digest string, into any) error {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		} else if digest != "" && digest != "sha256:"+sum(b) { // another image's folder may have the right bytes
			return fmt.Errorf("%s holds other bytes", digest)
		}
		return json.Unmarshal(b, into)
	}
	if err = parse("index.json", "", &index); err != nil {
		return
	} else if len(index.Manifests) != 1 || index.Manifests[0].MediaType != ociManifest {
		return d, "", nil, errors.New("not exactly one image for one platform")
	}
	d = index.Manifests[0]
	if err = parse(in(d.Digest), d.Digest, &image); err != nil {
		return
	}
	var machine struct{ OS, Architecture string }
	if err = parse(in(image.Config.Digest), image.Config.Digest, &machine); err != nil {
		return
	} else if machine.OS != "linux" || machine.Architecture != "amd64" {
		return d, "", nil, fmt.Errorf("it is for %q, not for linux/amd64", machine)
	}
	for n, b := range append([]descriptor{d, image.Config}, image.Layers...) {
		if had, is := blobs[b.Digest]; is && had.size != b.Size {
			return d, "", nil, fmt.Errorf("%s has %d bytes in one image and %d in another", b.Digest, had.size, b.Size)
		}
		blobs[b.Digest] = file{filepath.Join(dir, in(b.Digest)), b.Size}
		if n > 1 {
			layers = append(layers, in(b.Digest))
		}
	}
	return d, image.Config.Digest, layers, nil
}
