package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/blac9216/PriFly/internal/bundle"
)

// inspectionSchema names the shape inspection documents. A change that removes,
// renames or changes the meaning of a field, or adds one, needs a new version.
const inspectionSchema = "BundleInspection/v1"

// inspection is what "bundle inspect --json" prints: one object on one line of
// printable ASCII, then a newline. It carries what the text form carries, and
// the exit codes are the same. A usage error prints no object.
//
//   - schema is always "BundleInspection/v1".
//   - result is "ok" when there are no diagnostics (exit 0), else "invalid"
//     (exit 1).
//   - effect is always "none": the inspection staged and started nothing, so
//     this object is no record of an import or a release.
//   - manifest_sha256 is the lowercase hex SHA-256 of bundle.json's exact
//     bytes. It is present only when result is "ok".
//   - complete is false when the inspection stopped at a bound, so that there may
//     be findings it does not list. The last diagnostic then has the code
//     incomplete-diagnostics and says so. True means only that no bound was
//     reached. A finding can still end or skip later checks (an unsupported
//     manifest schema ends the inspection), so correcting the listed findings
//     may bring out others.
//   - diagnostics is always an array, empty when result is "ok". Its entries are
//     the text form's diagnostic lines, in the same order.
type inspection struct {
	Schema         string                 `json:"schema"`
	Result         string                 `json:"result"`
	Effect         string                 `json:"effect"`
	ManifestSHA256 string                 `json:"manifest_sha256,omitempty"`
	Complete       bool                   `json:"complete"`
	Diagnostics    []inspectionDiagnostic `json:"diagnostics"`
}

// inspectionDiagnostic is one finding: a JSON path into bundle.json, which
// continues into an artifact's content after .content, a code, and a detail for
// a person to read. A consumer decides on code and path, not on the wording of
// detail. A code this version did not have before may appear without a new
// version.
type inspectionDiagnostic struct {
	Path   string `json:"path"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// runBundle implements "bundle inspect [--json] <bundle-dir>", which stages and
// starts nothing. Exit 0: no diagnostics; 1: diagnostics; 2: usage error.
// --json is read only before the directory; a directory of that name is
// ./--json.
func runBundle(args []string, stdout, stderr io.Writer) int {
	asJSON := len(args) > 1 && args[1] == "--json"
	want := 2
	if asJSON {
		want = 3
	}
	if len(args) != want || args[0] != "inspect" {
		fmt.Fprintf(stderr, "prifly: want bundle inspect [--json] <bundle-dir> (got %s)\n\n%s", quoteArgs(args), usage)
		return 2
	}
	// No trust profile source exists yet, so every external producer/reviewer
	// binding is refused as untrusted.
	diags, manifestSHA256 := bundle.Inspect(args[want-1], nil)
	n := len(diags)
	complete := n == 0 || !diags[n-1].Incomplete()
	code := 0
	if n > 0 {
		code = 1
	}
	if asJSON {
		fmt.Fprint(stdout, inspectionJSON(diags, manifestSHA256, complete))
		return code
	}
	for _, d := range diags {
		fmt.Fprintln(stdout, d)
	}
	if !complete {
		fmt.Fprintf(stdout, "result: invalid diagnostics-listed=%d (list incomplete; nothing staged or started)\n", n)
	} else if n > 0 {
		fmt.Fprintf(stdout, "result: invalid diagnostics=%d (nothing staged or started)\n", n)
	} else {
		fmt.Fprintf(stdout, "result: ok manifest_sha256=%s (nothing staged or started)\n", manifestSHA256)
	}
	return code
}

// inspectionJSON renders an inspection's outcome as one inspection object and a
// newline. Every diagnostic is already printable ASCII, and JSON encoding adds
// nothing else. HTML escaping is off: it would write each angle bracket and
// ampersand of a detail as six bytes, and nothing here is HTML.
func inspectionJSON(diags []bundle.Diagnostic, manifestSHA256 string, complete bool) string {
	out := inspection{Schema: inspectionSchema, Result: "ok", Effect: "none", ManifestSHA256: manifestSHA256,
		Complete: complete, Diagnostics: make([]inspectionDiagnostic, len(diags))}
	if len(diags) > 0 {
		out.Result, out.ManifestSHA256 = "invalid", ""
	}
	for i, d := range diags {
		out.Diagnostics[i] = inspectionDiagnostic(d)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(out) // cannot fail: out holds only strings and a bool, and a Buffer takes every write
	return b.String()
}
