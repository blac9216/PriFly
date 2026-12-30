// Artifact content shapes: the fields each artifact schema's own bytes must
// hold, may hold and may not hold (schemas.md "Structural validation checks
// types, required fields, closed enums and declared extension points"). A shape
// is data, and members its only reader, so a schema is added by listing its
// fields. Field names are implementation allocations (RP-18). Rules between
// fields, artifacts or records are not checked here.

package bundle

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// rule is what one field's value must be.
type rule struct {
	is     string   // the value's kind: see value
	of     []string // enum: its values
	prefix string   // id, ref and exact: the ID's type prefix, "" for any
	fields []field  // object: its fields, closed
	list   bool     // the value is an array of such values
	min    int      // list: its least length
}

// field is a member of an object: required unless optional.
type field struct {
	name     string
	rule     rule
	optional bool
}

// shapes maps an artifact schema to the fields of its content, under the file
// that lists them. The content of a schema with no entry is not checked here.
var shapes = map[string][]field{
	// shape_authority.go
	"ReviewPackage/v1": reviewPackage,
	"PhaseRelease/v1":  phaseRelease,

	// shape_baseline.go
	"Baseline/v1": baseline,

	// shape_checks.go
	"ExecutionEnvelope/v1": executionEnvelope,
	"QualityEvaluation/v1": qualityEvaluation,

	// shape_estimates.go
	"EstimateCorrection/v1": estimateCorrection,

	// shape_plan.go
	"Estimate/v1": estimate,

	// shape_planning.go
	"PlanningGraph/v1":    planningGraph,
	"ValidationTarget/v1": validationTarget,

	// shape_work.go
	"WorkItem/v1": workItemFields,
}

var (
	elsewhere = rule{is: "elsewhere"} // checked by the code that reads its meaning
	text      = rule{is: "text"}
	inside    = rule{is: "path"} // of a file or folder in the repository
	count     = rule{is: "count"}
	positive  = rule{is: "positive"}
	digest    = rule{is: "digest"}
	commit    = rule{is: "commit"}
	timestamp = rule{is: "timestamp"}

	countRE  = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	// timestampRE bounds each part but not a day by its month: it takes February 30.
	timestampRE = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]([.][0-9]{1,9})?Z$`)
)

func object(fields ...field) rule { return rule{is: "object", fields: fields} }
func enum(values ...string) rule  { return rule{is: "enum", of: values} }
func typedID(prefix string) rule  { return rule{is: "id", prefix: prefix} }
func ref(prefix string) rule      { return rule{is: "ref", prefix: prefix} }

// exact is ref for a record that need not be in the bundle: it is not resolved.
func exact(prefix string) rule      { return rule{is: "exact", prefix: prefix} }
func list(min int, r rule) rule     { r.list, r.min = true, min; return r }
func req(name string, r rule) field { return field{name: name, rule: r} }
func opt(name string, r rule) field { return field{name, r, true} }

// members checks the object v at path against fields, and returns the
// references it holds, for closure.
func (c *checker) members(v any, path, schema string, fields []field) (refs []identity) {
	names := []string{}
	for _, f := range fields {
		names = append(names, f.name)
	}
	m, isObject := v.(map[string]any)
	if !isObject {
		c.add(path, "invalid-type", "want object")
		return nil
	}
	c.closed(m, path, schema, names...)
	for _, f := range fields {
		fp := path + "." + f.name
		if v, present := m[f.name]; present {
			refs = append(refs, c.values(v, fp, schema, f.rule)...)
		} else if !f.optional {
			c.add(fp, "missing-field", "required field is absent")
		}
	}
	return refs
}

// values checks v at path against r, item by item when r is a list.
func (c *checker) values(v any, path, schema string, r rule) (refs []identity) {
	if !r.list {
		return c.value(v, path, schema, r)
	}
	l, isList := v.([]any)
	if !isList {
		c.add(path, "invalid-type", "want array")
	} else if len(l) < r.min {
		c.add(path, "empty-list", "want %d or more items", r.min)
	}
	for i, item := range l {
		refs = append(refs, c.value(item, fmt.Sprintf("%s[%d]", path, i), schema, r)...)
	}
	return refs
}

// value checks one value at path against r.
func (c *checker) value(v any, path, schema string, r rule) []identity {
	s, isString := v.(string)
	switch {
	case r.is == "elsewhere":
	case r.is == "object":
		return c.members(v, path, schema, r.fields)
	case r.is == "ref":
		return c.ref(v, path, schema, r.prefix)
	case r.is == "exact":
		c.ref(v, path, schema, r.prefix)
	case r.is == "count":
		if !countRE.MatchString(numberText(v)) {
			c.add(path, "invalid-count", "want integer >= 0, got %s", Quote(v))
		}
	case r.is == "positive":
		if !revisionRE.MatchString(numberText(v)) {
			c.add(path, "invalid-count", "want integer >= 1, got %s", Quote(v))
		}
	case r.is == "id":
		c.idValue(v, path, r.prefix)
	case !isString:
		c.add(path, "invalid-type", "want string")
	case r.is == "path" && (strings.Contains(s, `\`) || !fs.ValidPath(strings.TrimSuffix(s, "/")) || strings.TrimSuffix(s, "/") == "."):
		c.add(path, "invalid-path", "want a file or folder in the repository, relative to its top, got %s", Quote(s))
	case r.is == "text" && s == "":
		c.add(path, "empty-text", "want a non-empty string")
	case r.is == "commit" && !commitRE.MatchString(s):
		c.add(path, "invalid-commit", "want 40 or 64 lowercase hex, got %s", Quote(s))
	case r.is == "digest" && !digestRE.MatchString(s):
		c.add(path, "invalid-digest", "want 64 lowercase hex SHA-256, got %s", Quote(s))
	case r.is == "timestamp" && !timestampRE.MatchString(s):
		c.add(path, "invalid-timestamp", "want a UTC time such as 2026-01-02T03:04:05Z, got %s", Quote(s))
	case r.is == "enum" && !slices.Contains(r.of, s):
		c.add(path, "invalid-value", "want one of %s, got %s", strings.Join(r.of, ", "), Quote(s))
	}
	return nil
}
