package store

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Record bytes (P18) are canonical JSON validated by their family's draft 2020-12 JSON
// Schema, one per kind and schema version, in schemas/<kind>.<version>.json with the $id
// urn:prifly:schema:<kind>:<version>. common.1.json holds the shared definitions.
// docs/adr/0032-implement-migrations-without-a-library.md records the choices.
//
// ValidateRecord is structural validation only (schemas.md "Common identity and reference
// rules"): domain validation of authority, exact references, transitions and
// cross-record consistency is separate and is not here.

//go:embed schemas
var embeddedSchemas embed.FS

// ErrUnknownSchema is returned for a record whose kind and schema version name no schema.
// An unsupported version fails admission (PRD §21.7, PF-API-07).
var ErrUnknownSchema = errors.New("no schema for this record kind and schema version")

// ErrNotCanonical is returned for bytes that are not the canonical encoding of their value.
var ErrNotCanonical = errors.New("record bytes are not canonical JSON")

const draft2020 = "https://json-schema.org/draft/2020-12/schema"

var schemaFile = regexp.MustCompile(`^([a-z_]+)\.([1-9][0-9]*)\.json$`)

// integer is the only number form a record may hold.
var integer = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

// Schemas is a compiled set of record schemas, keyed by "<kind>:<version>".
type Schemas struct{ byKey map[string]*jsonschema.Schema }

// RecordSchemas compiles the embedded record schemas.
func RecordSchemas() (*Schemas, error) { return CompileSchemas(embeddedSchemas, "schemas") }

// CompileSchemas compiles every file in dir as a record schema. Every file must be named
// <kind>.<version>.json and declare the matching $id and draft 2020-12.
func CompileSchemas(fsys fs.FS, dir string) (*Schemas, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read schemas: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(refuseLoader{})
	var keys []string
	for _, e := range entries {
		m := schemaFile.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			return nil, fmt.Errorf("schema file %q: not <kind>.<version>.json", e.Name())
		}
		f, err := fsys.Open(path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("schema file %q: %w", e.Name(), err)
		}
		id := "urn:prifly:schema:" + m[1] + ":" + m[2]
		obj, _ := doc.(map[string]any)
		if obj["$id"] != id {
			return nil, fmt.Errorf("schema file %q: $id is not %s", e.Name(), id)
		}
		if obj["$schema"] != draft2020 {
			return nil, fmt.Errorf("schema file %q: $schema is not %s", e.Name(), draft2020)
		}
		if err := c.AddResource(id, doc); err != nil {
			return nil, err
		}
		if m[1] != "common" {
			keys = append(keys, m[1]+":"+m[2])
		}
	}
	s := &Schemas{byKey: map[string]*jsonschema.Schema{}}
	for _, k := range keys {
		sch, err := c.Compile("urn:prifly:schema:" + k)
		if err != nil {
			return nil, err
		}
		s.byKey[k] = sch
	}
	return s, nil
}

// refuseLoader keeps every reference inside the compiled set: a schema may not reach a
// file or the network.
type refuseLoader struct{}

func (refuseLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema %s is not in the record schema set", url)
}

// ValidateRecord checks that b is canonical JSON, names a known kind and schema version,
// and is valid against that schema.
func (s *Schemas) ValidateRecord(b []byte) error {
	v, err := decodeRecord(b)
	if err != nil {
		return err
	}
	canon, err := Canonical(v)
	if err != nil {
		return err
	}
	if !bytes.Equal(canon, b) {
		return ErrNotCanonical
	}
	obj, _ := v.(map[string]any)
	kind, _ := obj["kind"].(string)
	version, _ := obj["schema_version"].(json.Number)
	sch := s.byKey[kind+":"+version.String()]
	if sch == nil {
		return fmt.Errorf("%w: kind %q, schema_version %q", ErrUnknownSchema, kind, version)
	}
	return sch.Validate(v)
}

func decodeRecord(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	// Anything after the first value makes the bytes differ from its canonical encoding.
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("record bytes: %w", err)
	}
	return v, nil
}

// Canonical encodes a decoded record value canonically: object keys in byte order, no
// insignificant whitespace, no HTML escaping, no trailing newline, and only integer
// numbers, written without a fraction, exponent, leading zero or "-0". It is encoding/json's output for that value, so decoding and re-encoding a
// canonical record gives the same bytes, and its SHA-256 is its content digest. It refuses
// text that is not valid UTF-8, which encoding/json would change, and types it cannot check.
func Canonical(v any) ([]byte, error) {
	if err := checkValue(v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func checkValue(v any) error {
	switch t := v.(type) {
	case nil, bool, int, int64:
	case string:
		if !utf8.ValidString(t) {
			return fmt.Errorf("%w: text %q is not valid UTF-8", ErrNotCanonical, t)
		}
	case json.Number:
		if !integer.MatchString(t.String()) {
			return fmt.Errorf("%w: number %s is not an integer in canonical form", ErrNotCanonical, t)
		}
		if _, err := t.Int64(); err != nil {
			return fmt.Errorf("%w: number %s does not fit 64 bits", ErrNotCanonical, t)
		}
	case map[string]any:
		for k, x := range t {
			if err := errors.Join(checkValue(k), checkValue(x)); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range t {
			if err := checkValue(x); err != nil {
				return err
			}
		}
	default: // such as float64, which decoding without UseNumber gives
		return fmt.Errorf("%w: a %T is not a record value", ErrNotCanonical, v)
	}
	return nil
}
