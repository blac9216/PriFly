// Package results reads the body of a Worker's result message and refuses one that is
// malformed or claims authority. An accepted body is well formed. It is never evidence that
// the work is right.
package results

import (
	"bytes"
	"encoding/json"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/schemas/worker"
)

// Refusal says why a result was refused. It gives no detail, because a detail could quote
// the result.
type Refusal string

func (r Refusal) Error() string { return "worker result refused: " + string(r) }

const Malformed Refusal = "malformed"

// Body is what is read so far of a result's body, which schemas/worker/result_body.1.json
// defines.
type Body struct {
	SchemaVersion int             `json:"schema_version"`
	Limitations   []string        `json:"limitations"`
	Contents      json.RawMessage `json:"contents"`
}

// read reads a result's body. Every error is a Refusal. The members of contents are not
// checked here, except that none is repeated.
func read(raw []byte) (Body, error) {
	// plain comes before the schema check, because the schema library would expand a
	// number like 1e999999999.
	var b Body
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if json.Unmarshal(raw, &b) != nil || !plain(d) || !valid(bodySchema, raw) {
		return Body{}, Malformed
	}
	return b, nil
}

// plain reads one value of valid JSON and reports whether no object in it, at any depth,
// repeats a member name, and every number in it is an integer of at most 64 bits and not
// written "-0": the only form a record holds.
func plain(d *json.Decoder) bool {
	token, _ := d.Token()
	switch v := token.(type) {
	case json.Number:
		_, err := v.Int64()
		return err == nil && v != "-0"
	case json.Delim:
		for seen := map[any]bool{}; d.More(); {
			if v == '{' {
				name, _ := d.Token()
				if seen[name] {
					return false
				}
				seen[name] = true
			}
			if !plain(d) {
				return false
			}
		}
		d.Token() // the closing delimiter
	}
	return true
}

func valid(s *jsonschema.Schema, raw []byte) bool {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return err == nil && s.Validate(doc) == nil
}

var bodySchema = func() *jsonschema.Schema {
	const name = "result_body.1.json"
	file, err := worker.Files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(file))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(name, doc); err != nil {
		panic(err)
	}
	return c.MustCompile(name)
}()
