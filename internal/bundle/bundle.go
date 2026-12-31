// Manifest checks for <dir>/bundle.json and its artifact files. Inspect reads
// every file through the input-safety layer (input.go), hashes exact bytes and
// reports diagnostics; it never stages, persists or starts anything. Field
// names, ID encodings and schema/job IDs are implementation allocations (RP-18).

package bundle

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Schema is the only supported manifest schema.
const Schema = "ExternalPlanningBundle/v1"

// artifactSchemas maps each supported artifact schema to its typed-ID prefix.
var artifactSchemas = map[string]string{
	"Baseline/v1": "bsl", "PlanningGraph/v1": "pgr", "ReviewPackage/v1": "rpk",
	"WorkItem/v1": "wi", "Estimate/v1": "est", "ExecutionEnvelope/v1": "xen",
	"ValidationTarget/v1": "vt", "QualityEvaluation/v1": "qev", "PhaseRelease/v1": "rel",
	"EstimateCorrection/v1": "ecr",
}

// jobs is the supported job/version set: the admitted initial Worker jobs (C5).
var jobs = []string{"implementer.implementation/v1", "implementer.current-correction/v1",
	"reviewer.implementation/v1", "rebaser.semantic-conflict-correction/v1", "validator.target-execution/v1"}

// profiles is the supported profile set: the /v1 rubric profiles of
// quality-rubrics.md, which P14 selects.
var profiles = []string{"stakeholder-need-quality/v1", "requirement-quality/v1", "quality-requirement-quality/v1",
	"plan-quality/v1", "architecture-description-quality/v1", "architecture-evaluation-quality/v1", "risk-record-quality/v1",
	"evidence-provenance-quality/v1", "verification-plan-quality/v1", "validation-plan-quality/v1", "product-quality-evaluation/v1",
	"security-engineering-quality/v1", "implementation-quality/v1", "review-inspection-quality/v1", "acceptance-quality/v1",
	"change-impact-quality/v1", "documentation-quality/v1", "estimate-quality/v1", "closure-quality/v1"}

var (
	digestRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	idRE       = regexp.MustCompile(`^([a-z]+)_[0-9a-f]{32}$`)
	revisionRE = regexp.MustCompile(`^[1-9][0-9]*$`)
)

// Diagnostic is one field-level finding at a JSON path.
type Diagnostic struct{ Path, Code, Detail string }

func (d Diagnostic) String() string { return d.Code + " " + d.Path + ": " + d.Detail }

// MaxDiagnostics caps the diagnostics a list holds, so a fault-dense manifest
// within MaxFileBytes cannot fill memory or output with them. It is an
// implementation guard: no planning document fixes a value.
//
// Which diagnostics the cap keeps is decided by path order, with code and then
// detail breaking a tie between findings at one path, and by nothing else.
// PR #340 wrote this down in its merge record and this is that sentence, moved
// here, where a reader of the guard finds it: MaxDiagnostics keeps the first
// 1,000 in path order however many are added, so on a bundle with more than
// 1,000 findings a newly named cycle can displace a diagnostic that sorts after
// it.
//
// So the budget buys the findings with the lexicographically smallest paths,
// and order decides the rest: where the last slot is contested by two findings
// at one path, the smaller code is kept, and between two findings of one code
// the smaller detail. Nothing else enters it — not how serious a finding is,
// not a quota per code, not how many findings a code already has, and not the
// order they arrived in — so a bundle dense enough to reach the bound can have
// the only finding of one code cut while a thousand of another are listed. The
// trigger is a total over every code together, not a quota per code. done says
// the list was cut, with incomplete, but not what left it.
//
// Paths compare as strings, so which findings those are is not the order an
// operator would guess from the entry numbers: over $.artifacts[0] to
// $.artifacts[2400] the last five in order are [997], [998], [999], [99] and
// [9], because after a 9 a ] beats a 9. The finding on the tenth entry is cut
// while the one on the 2,401st is kept.
//
// TestCheckerBudgetBuysSmallestPaths, TestCheckerBudgetBreaksATieByCodeThenDetail
// and TestCheckerBudgetIsATotalOverCodes pin these, and TestCheckerKeepsFirst
// pins that none of it depends on the order the diagnostics were added in.
const MaxDiagnostics = 1000

// checker collects diagnostics as a heap whose top is the last in order,
// holding at most MaxDiagnostics+1: past that, a diagnostic replaces the top
// only if it comes before it, so what done lists never depends on the order
// diagnostics were added in.
type checker []Diagnostic

// add adds a diagnostic, its path and detail cut at MaxPathBytes and
// MaxDetailBytes. order compares them as cut, so the list is in the order shown.
func (c *checker) add(path, code, format string, args ...any) {
	path, pathMark := shorten(path, MaxPathBytes)
	detail, detailMark := shorten(fmt.Sprintf(format, args...), MaxDetailBytes)
	d, h := Diagnostic{path + pathMark, code, detail + detailMark}, *c
	i := len(h)
	if i <= MaxDiagnostics { // a new leaf, moved up past each parent before it
		h = append(h, d)
		for ; i > 0 && order(h[(i-1)/2], d) < 0; i = (i - 1) / 2 {
			h[i] = h[(i-1)/2]
		}
	} else if order(d, h[0]) < 0 { // the top, moved down past each child after it
		for i = 0; 2*i+1 < len(h); {
			j := 2*i + 1
			if j+1 < len(h) && order(h[j+1], h[j]) > 0 {
				j++
			}
			if order(h[j], d) <= 0 {
				break
			}
			h[i], i = h[j], j
		}
	} else {
		return
	}
	h[i], *c = d, h
}

// order compares diagnostics by path, then code, then detail.
func order(a, b Diagnostic) int {
	if a.Path != b.Path {
		return strings.Compare(a.Path, b.Path)
	} else if a.Code != b.Code {
		return strings.Compare(a.Code, b.Code)
	}
	return strings.Compare(a.Detail, b.Detail)
}

// done returns c in order and cut to its first MaxDiagnostics, followed by
// incomplete when it held more or complete is false.
func (c checker) done(complete bool) []Diagnostic {
	if slices.SortFunc(c, order); len(c) > MaxDiagnostics {
		c, complete = c[:MaxDiagnostics], false
	}
	if !complete {
		c = append(c, incomplete)
	}
	return c
}

// object returns v as a closed object of schema, reporting unknown and missing
// fields.
func (c *checker) object(v any, path, schema string, keys ...string) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		c.add(path, "invalid-type", "want object")
	}
	c.closed(m, path, schema, keys...)
	for _, k := range keys {
		if _, present := m[k]; ok && !present {
			c.add(path+"."+k, "missing-field", "required field is absent")
		}
	}
	return m
}

// closed reports each field of m that is not one of keys as unknown.
func (c *checker) closed(m map[string]any, path, schema string, keys ...string) {
	for k := range m {
		if !slices.Contains(keys, k) {
			c.add(Member(path, k), "unknown-field", "field is not part of %s", schema)
		}
	}
}

// str returns a string field; ok is false when it is absent or mistyped.
func (c *checker) str(m map[string]any, path, key string) (string, bool) {
	s, ok := m[key].(string)
	if _, present := m[key]; present && !ok {
		c.add(path+"."+key, "invalid-type", "want string")
	}
	return s, ok
}

// id checks a typed ID with the given type prefix; prefix "" (an unsupported
// artifact schema or a reference) accepts any type prefix. It returns the ID,
// or "" when it is absent or invalid.
func (c *checker) id(m map[string]any, path, key, prefix string) string {
	if _, present := m[key]; !present {
		return ""
	}
	return c.idValue(m[key], path+"."+key, prefix)
}

// idValue is id for the value v at path.
func (c *checker) idValue(v any, path, prefix string) string {
	s, ok := v.(string)
	if g := idRE.FindStringSubmatch(s); !ok {
		c.add(path, "invalid-type", "want string")
	} else if g == nil || prefix != "" && g[1] != prefix {
		if prefix == "" {
			prefix = "<type>"
		}
		c.add(path, "invalid-id", "want %s_<32 lowercase hex>, got %s", prefix, Quote(s))
	} else {
		return s
	}
	return ""
}

// revision checks a revision, returning it, or "" when it is absent or invalid.
func (c *checker) revision(m map[string]any, path, key string) string {
	n, ok := m[key].(json.Number)
	if _, present := m[key]; present && (!ok || !revisionRE.MatchString(n.String())) {
		c.add(path+"."+key, "invalid-revision", "want integer >= 1, got %s", Quote(m[key]))
		return ""
	}
	if _, err := strconv.ParseInt(n.String(), 10, 64); ok && err != nil {
		c.add(path+"."+key, "invalid-revision", "want at most %d, got %s", math.MaxInt64, Quote(n))
		return ""
	}
	return n.String()
}

// digest checks a SHA-256 digest, returning it, or "" when absent or invalid.
func (c *checker) digest(m map[string]any, path, key string) string {
	s, ok := c.str(m, path, key)
	if ok && !digestRE.MatchString(s) {
		c.add(path+"."+key, "invalid-digest", "want 64 lowercase hex SHA-256, got %s", Quote(s))
		return ""
	}
	return s
}

// list returns an array field, reporting a mistyped one.
func (c *checker) list(m map[string]any, path, key string) []any {
	l, ok := m[key].([]any)
	if _, present := m[key]; present && !ok {
		c.add(path+"."+key, "invalid-type", "want array")
	}
	return l
}

// identity is an artifact's or a reference's ID+revision+digest at a path; a
// component that is absent or invalid is "" and never compared.
type identity struct{ path, id, revision, digest string }

// ident checks the id, revision and sha256 fields of m at path p.
func (c *checker) ident(m map[string]any, p, prefix string) identity {
	return identity{p, c.id(m, p, "id", prefix), c.revision(m, p, "revision"), c.digest(m, p, "sha256")}
}

// artifact checks one artifacts[] entry at path p, compares the SHA-256 of its
// file's exact bytes, read through readRegular within the artifact bytes left
// (w.left), with the declared digest, and
// returns the artifact's identity and those of its references with an ID; a WorkItem/v1
// entry is added to w with the body read from its bytes, a Baseline/v1 or
// Estimate/v1 entry with what its bytes declare, every entry's schema
// and ID, and each first ExecutionEnvelope/v1 ID, are added to w, and the
// content of ExecutionEnvelope/v1, QualityEvaluation/v1 and each schema in
// shapes is checked.
func (c *checker) artifact(root *os.Root, p string, a any, w *workItems) (self identity, refs []identity) {
	m := c.object(a, p, Schema, "id", "revision", "schema", "path", "sha256", "refs")
	schema, isString := c.str(m, p, "schema")
	prefix, supported := artifactSchemas[schema]
	if isString && !supported {
		c.add(p+".schema", "unsupported-schema", "artifact schema %s is not supported", Quote(schema))
	}
	self = c.ident(m, p, prefix)
	for i, r := range c.list(m, p, "refs") {
		refs = append(refs, c.ref(r, fmt.Sprintf("%s.refs[%d]", p, i), Schema, "")...)
	}
	isItem, b := schema == "WorkItem/v1", -1
	if schema == "ExecutionEnvelope/v1" && self.id != "" && !w.schemaIDs[schema+" "+self.id] {
		w.envelopes = append(w.envelopes, self)
	}
	if self.id != "" {
		w.schemaIDs[schema+" "+self.id] = true
	}
	// An entry of another WorkItem schema version may be a Work Item.
	w.unknown = w.unknown || !supported && strings.HasPrefix(schema, "WorkItem/")
	defer func() { // an unreadable one is still an entry, with no body
		if isItem {
			w.items = append(w.items, workItem{p, self.id, b})
		} else if schema == "Baseline/v1" && self.id != "" {
			w.baselines = append(w.baselines, workItem{p, self.id, b})
		} else if schema == "Estimate/v1" && self.id != "" {
			w.estimated = append(w.estimated, workItem{p, self.id, b})
		} else if schema == "ExecutionEnvelope/v1" && self.id != "" {
			w.enveloped = append(w.enveloped, workItem{p, self.id, b})
		} else if schema == "EstimateCorrection/v1" && self.id != "" {
			w.corrections = append(w.corrections, workItem{p, self.id, b})
		}
	}()
	name, ok := c.str(m, p, "path")
	if !ok || w.left < 0 { // no entry past MaxArtifactBytes is read
		return self, refs
	}
	content, reason := readRegular(root, name, min(MaxFileBytes, w.left))
	if w.left -= len(content); w.left < 0 {
		c.add(p+".path", "unreadable-artifact", "%s exceeds the %d-byte cap on artifact bytes read per bundle", Quote(name), MaxArtifactBytes)
		return self, refs
	} else if reason != "" {
		c.add(p+".path", "unreadable-artifact", "%s %s", Quote(name), reason)
		return self, refs
	}
	got := fmt.Sprintf("%x", sha256.Sum256(content))
	if self.digest != "" && got != self.digest {
		c.add(p+".sha256", "digest-mismatch", "declared %s, exact bytes hash to %s", Quote(self.digest), got)
	}
	if shapes[schema] != nil || isItem || schema == "ExecutionEnvelope/v1" || schema == "QualityEvaluation/v1" {
		b = w.read(c, p, schema, got, content)
	}
	n, _ := strconv.ParseInt(self.revision, 10, 64)
	w.files = append(w.files, File{ID: self.id, Type: schema, Digest: got, Revision: n, Raw: content, Content: w.contents[got]})
	return self, refs
}

// ref checks the reference object v at path, a field of schema, and returns
// its identity when it has an ID: closure compares only references with one. An
// ID of a type other than prefix is invalid; prefix "" accepts any type.
func (c *checker) ref(v any, path, schema, prefix string) []identity {
	if r := c.ident(c.object(v, path, schema, "id", "revision", "sha256"), path, prefix); r.id != "" {
		return []identity{r}
	}
	return nil
}

// declared checks what the manifest top says of the bundle as a whole: its
// scope, its package kind (C1: FEATURE for this slice) and the jobs and
// profiles it needs. It returns the parent baselines, which closure resolves, and
// what the contents must agree with.
func (c *checker) declared(top map[string]any) (parents []identity, declared header) {
	if v, present := top["scope"]; present {
		scope := c.object(v, "$.scope", Schema, "project", "initiative")
		declared.project = c.id(scope, "$.scope", "project", "prj")
		declared.initiative = c.id(scope, "$.scope", "initiative", "ini")
	}
	if kind, ok := c.str(top, "$", "package_kind"); ok && kind != "FEATURE" {
		c.add("$.package_kind", "unsupported-package-kind", `want "FEATURE", got %s`, Quote(kind))
	}
	if v, present := top["parents"]; present {
		both := c.object(v, "$.parents", Schema, "product", "design")
		for _, key := range []string{"product", "design"} {
			if v, present := both[key]; present {
				parents = append(parents, c.ref(v, "$.parents."+key, Schema, "bsl")...)
			}
		}
	}
	declared.jobs = c.supported(top, "jobs", "job", jobs)
	declared.profiles = c.supported(top, "profiles", "profile", profiles)
	return parents, declared
}

// supported reports each value of the set at $.key that is not in allowed. It
// returns the set, or nil when it is absent, empty or holds a value that is not a
// string, so what it declares is not known.
func (c *checker) supported(top map[string]any, key, noun string, allowed []string) map[string]bool {
	declared, known := map[string]bool{}, true
	for i, v := range c.set(top, key) {
		s, isString := v.(string)
		if declared[s], known = true, known && isString; !slices.Contains(allowed, s) {
			c.add(fmt.Sprintf("$.%s[%d]", key, i), "unsupported-"+noun, "%s/version %s is not supported", noun, Quote(v))
		}
	}
	if !known || len(declared) == 0 {
		return nil
	}
	return declared
}

// set is list for a manifest set that must not be empty (C1: missing content
// fails explicitly). An absent or mistyped set is reported as that alone.
func (c *checker) set(top map[string]any, key string) []any {
	l := c.list(top, "$", key)
	if l != nil && len(l) == 0 {
		c.add("$."+key, "empty-set", "bundle declares no %s; missing content is not admissible", key)
	}
	return l
}

// entries checks each artifacts[] entry of list and returns the identities
// closure compares: only artifacts and references with an ID, so an entry
// without one, such as 0 or {}, is checked but not held.
func (c *checker) entries(root *os.Root, list []any, w *workItems) (artifacts, refs []identity) {
	for i, a := range list {
		self, r := c.artifact(root, fmt.Sprintf("$.artifacts[%d]", i), a, w)
		if refs = append(refs, r...); self.id != "" {
			artifacts = append(artifacts, self)
		}
	}
	return artifacts, refs
}

// closure rejects a repeated artifact ID and resolves each reference by ID,
// then compares its revision and digest with the first artifact declaring
// that ID (C1 closure of references; C2 ID+revision+digest).
func (c *checker) closure(artifacts, refs []identity) {
	byID := map[string]identity{}
	for _, a := range artifacts {
		if first, seen := byID[a.id]; a.id != "" && seen {
			c.add(a.path+".id", "duplicate-id", "artifact ID %s is already declared at %s.id", Quote(a.id), first.path)
		} else if a.id != "" {
			byID[a.id] = a
		}
	}
	for _, r := range refs {
		a, found := byID[r.id]
		if r.id != "" && !found {
			c.add(r.path+".id", "unresolved-reference", "no artifact in this bundle has ID %s", Quote(r.id))
		}
		if found && r.revision != "" && a.revision != "" && r.revision != a.revision {
			c.add(r.path+".revision", "reference-revision-mismatch", "reference names %s, artifact %s has revision %s", Quote(json.Number(r.revision)), a.path, Quote(json.Number(a.revision)))
		}
		if found && r.digest != "" && a.digest != "" && r.digest != a.digest {
			c.add(r.path+".sha256", "reference-digest-mismatch", "reference names %s, artifact %s declares %s", Quote(r.digest), a.path, Quote(a.digest))
		}
	}
}

// Inspect reads and validates the bundle in dir without writing, trusting only
// the external producer/reviewer pairs in trusted (provenance.go); a nil
// profile trusts none. It returns diagnostics as checker.done lists them, notices,
// which reject nothing, listed the same way but ended by incompleteNotices when
// cut, and the manifest's SHA-256.
func Inspect(dir string, trusted Profile) (diags, notices []Diagnostic, manifestSHA256 string) {
	b, diags, notices := Read(dir, trusted)
	return diags, notices, b.Digest
}

// File is one artifact file of a bundle: what the manifest says of it, its exact bytes, and what they decode to.
type File struct {
	ID, Type, Digest string // Type is the schema that the manifest names
	Revision         int64
	Raw              []byte
	Content          map[string]any // one map for all files with the same bytes, so a caller must not change it
}

// Bundle is what Read found. Only a bundle without a diagnostic may be relied on.
type Bundle struct {
	ID, Digest, Project string
	Initiative          string
	Raw                 []byte // of bundle.json
	Revision            int64
	Files               []File
}

// Read is Inspect that also returns the bundle.
func Read(dir string, trusted Profile) (b Bundle, diags, notices []Diagnostic) {
	var c, noted checker
	complete := true
	defer func() {
		if diags, notices = c.done(complete), noted.done(true); len(notices) > MaxDiagnostics {
			notices[MaxDiagnostics] = incompleteNotices
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		c.add("$", "unreadable-bundle", "bundle directory cannot be opened")
		return
	}
	defer root.Close()
	raw, reason := ReadRegular(root, "bundle.json")
	if reason != "" {
		c.add("$", "unreadable-bundle", "bundle.json %s", reason)
		return
	}
	b.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	w := workItems{digest: map[string]int{}, contents: map[string]map[string]any{}, schemaIDs: map[string]bool{}, left: MaxArtifactBytes, trusted: trusted}
	if w.values = countValues(raw); w.values > MaxValues {
		c.add("$", "too-many-values", "bundle.json holds more than %d JSON values", MaxValues)
		return
	}
	doc, isJSON := decodeValue(raw)
	if c, complete = faults(raw); !isJSON {
		c.add("$", "invalid-json", "bundle.json is not a single JSON value")
	}
	if len(c) > 0 {
		return
	}
	if m, ok := doc.(map[string]any); ok && m["schema"] != Schema {
		c.add("$.schema", "unsupported-schema", "want %q, got %s", Schema, Quote(m["schema"]))
		return
	}
	top := c.object(doc, "$", Schema, "schema", "bundle_id", "revision", "scope", "package_kind", "parents", "jobs", "profiles", "artifacts")
	b.ID = c.id(top, "$", "bundle_id", "bnd")
	b.Revision, _ = strconv.ParseInt(c.revision(top, "$", "revision"), 10, 64)
	parents, declared := c.declared(top)
	w.top = declared
	artifacts, refs := c.entries(root, c.set(top, "artifacts"), &w)
	c.closure(artifacts, slices.Concat(refs, w.refs, parents))
	c.graph(w)
	c.parents(parents, w)
	noted = c.sizes(w)
	complete = w.left >= 0 && w.values <= MaxValues
	b.Project, b.Initiative, b.Raw = declared.project, declared.initiative, raw
	if len(c) == 0 {
		b.Files = w.files
	}
	return
}
