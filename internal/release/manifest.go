// Package release describes a release of PriFly exactly, and packs its images. A release is the images of all
// services in one OCI archive, the files that an operator needs beside them, and a manifest that names each by its
// SHA-256. Whoever knows the manifest's own SHA-256 knows all of it. No name that can move is ever used.
package release

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Schema names the form of the manifest.
const Schema = "prifly.release/v1"

// Services are the images that every release has: PriFly's own services, and what each harness's Workers run in.
var Services = []string{"claude-code", "codex-cli", "controller", "herdr", "launcher"}

// Files are what every release has beside its images: the two settings of the stack, the owner's program, and the list
// of all software in the images.
var Files = []string{"compose.yaml", "prifly", "sbom.json", "worker-engine.yaml"}

// Image names one image in the two ways in which an engine may: by its manifest, or by its configuration. Which of
// them is the image's ID depends on how that engine keeps its images.
type Image struct {
	Manifest string `json:"manifest"`
	Config   string `json:"config"`
}

// Part is a run of bytes that is stored as one object, or a whole file.
type Part struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Archive is the OCI archive, and the parts that it is stored in, in their order.
type Archive struct {
	Part
	Parts []Part `json:"parts"`
}

// PartSize is the most bytes of one part. P12b allows 128 MiB for one object, all sends of it together, and a part may
// have to be sent twice.
const PartSize = 64 << 20

// Manifest says what a release is. Its SHA-256 is the release's identity: the owner puts it into the bootstrap
// repository, and nothing else is trusted.
type Manifest struct {
	Schema   string            `json:"schema"`
	Commit   string            `json:"commit"`   // that all of it was built from
	Database string            `json:"database"` // the last change of the database's form that its controller knows
	Tools    map[string]string `json:"tools"`    // that built it, each by its version and digest
	Images   map[string]Image  `json:"images"`
	Files    map[string]Part   `json:"files"`
	Archive  Archive           `json:"archive"`
}

var (
	commitForm = regexp.MustCompile(`^[0-9a-f]{40}$`)
	digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
	imageForm  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	changeForm = regexp.MustCompile(`^[0-9]{20}_[a-z0-9]+(-[a-z0-9]+)*$`)
)

// ErrNotIt says that bytes are not those that a digest names, or are no release that this program understands.
var ErrNotIt = errors.New("not the release that was asked for")

// Parse reads a manifest that must have this SHA-256.
func Parse(b []byte, digest string) (m Manifest, err error) {
	if sum(b) != digest {
		return m, fmt.Errorf("%w: the manifest has another digest", ErrNotIt)
	}
	var same []byte
	if err = json.Unmarshal(b, &m); err == nil {
		same, err = m.Bytes()
	}
	// A manifest has one spelling. So nothing in it is unknown, given twice, or named in another way.
	if err == nil && !bytes.Equal(same, b) {
		err = errors.New("it is not written as this program writes it")
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: its manifest: %w", ErrNotIt, err)
	}
	return m, nil
}

// Bytes is the manifest as it is stored. It fails for one that Parse would refuse.
func (m Manifest) Bytes() ([]byte, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	return append(b, '\n'), err
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (m Manifest) check() error {
	switch {
	case m.Schema != Schema:
		return fmt.Errorf("form %q is not known", m.Schema)
	case !commitForm.MatchString(m.Commit) || !changeForm.MatchString(m.Database) || len(m.Tools) == 0 || m.Tools[""] != "" || slices.Contains(slices.Collect(maps.Values(m.Tools)), ""):
		return errors.New("no commit or database change, or a tool without a name or a version")
	case !slices.Equal(slices.Sorted(maps.Keys(m.Images)), Services):
		return fmt.Errorf("the images are not those of %q", Services)
	case !slices.Equal(slices.Sorted(maps.Keys(m.Files)), Files):
		return fmt.Errorf("the files are not %q", Files)
	}
	for name, i := range m.Images {
		if !imageForm.MatchString(i.Manifest) || !imageForm.MatchString(i.Config) {
			return fmt.Errorf("the image of %s has no digest", name)
		}
	}
	size := int64(0) // of the archive's parts
	for n, p := range slices.Concat(m.Archive.Parts, slices.Collect(maps.Values(m.Files))) {
		if !digestForm.MatchString(p.SHA256) || p.Size <= 0 || p.Size > PartSize {
			return fmt.Errorf("part %q has no digest, or a size that is not allowed", p.SHA256)
		}
		if n < len(m.Archive.Parts) {
			size += p.Size
		}
	}
	if !digestForm.MatchString(m.Archive.SHA256) || size != m.Archive.Size || size == 0 {
		return errors.New("the archive's parts are not all of it")
	}
	return nil
}

// name is what an image is called on the machine. It holds the image's digest, so it never means another one.
func (i Image) name(service string) string {
	return "prifly/" + service + ":" + strings.TrimPrefix(i.Manifest, "sha256:")
}
