package packets

import (
	"encoding/json"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/results"
)

// Load is a manifest that Build made and somebody saved, with its instructions: digest is what the saved attempt says of it.
// One that may start no Worker is refused.
func Load(raw []byte, digest string, instructions []byte) (Manifest, error) {
	var top struct {
		Job     string
		Subject attempts.Subject
		Prompt  struct{ Instructions string }
		Output  struct {
			Contents *struct {
				Digest string
				Test   bool
			}
		}
		Harness, Fixtures *struct{}
	}
	var sections map[string]json.RawMessage
	switch {
	case digestOf(string(raw)) != digest || json.Unmarshal(raw, &top) != nil || json.Unmarshal(raw, &sections) != nil:
		return Manifest{}, refuse("manifest", Malformed)
	case digestOf(string(instructions)) != top.Prompt.Instructions:
		return Manifest{}, refuse("instructions", Malformed)
	case top.Harness == nil || top.Fixtures == nil || top.Output.Contents == nil:
		return Manifest{}, refuse("manifest", Missing)
	case top.Output.Contents.Test:
		return Manifest{}, refuse("io.result.schema", TestSchema)
	}
	m := Manifest{JSON: raw, Digest: digest, Instructions: instructions, checked: digest}
	// The sections are canonical inside the whole, so their bytes there are what their digests are of.
	m.Sections = attempts.Manifests{Prompt: digestOf(string(sections["prompt"])), Tool: digestOf(string(sections["tool"])), Output: digestOf(string(sections["output"]))}
	m.promise = results.Promise{Job: top.Job, Subject: top.Subject, Contents: top.Output.Contents.Digest, Output: m.Sections.Output}
	return m, nil
}

// Job and Subject are what the manifest is for.
func (m Manifest) Job() string               { return m.promise.Job }
func (m Manifest) Subject() attempts.Subject { return m.promise.Subject }
