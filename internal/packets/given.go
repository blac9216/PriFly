package packets

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Given is what one attempt was given, read back from what was stored of it.
type Given struct {
	// Contents is the digest of the contents schema that its result has to fit, or "" if it had none.
	Contents string
	packet   map[string]any
}

// ReadBack reads the bytes of a manifest and its instructions, as Build returned them. digest is the
// one in the attempt's own record: any other bytes are refused.
func ReadBack(manifest []byte, digest string, instructions []byte) (Given, error) {
	var m struct {
		Prompt struct{ Instructions string }
		Output struct{ Contents struct{ Digest string } }
	}
	if digestOf(string(manifest)) != digest || json.Unmarshal(manifest, &m) != nil {
		return Given{}, refuse("manifest", Malformed)
	}
	g := Given{Contents: m.Output.Contents.Digest}
	packet := instructions[bytes.LastIndex(instructions, []byte("\n\n"))+1:] // what follows the last empty line
	if digestOf(string(instructions)) != m.Prompt.Instructions || json.Unmarshal(packet, &g.packet) != nil {
		return Given{}, refuse("instructions", Malformed)
	}
	return g, nil
}

// Text is what a field said, such as inputs.task.work_item: its text, or the reason why it was empty.
// Both are "" if it held references, or wasn't there.
func (g Given) Text(field string) (text, empty string) {
	at := g.packet
	for _, name := range strings.Split(field, ".") {
		at, _ = at[name].(map[string]any)
	}
	text, _ = at["text"].(string)
	empty, _ = at["empty"].(string)
	return text, empty
}
