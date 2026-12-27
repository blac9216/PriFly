package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/blac9216/PriFly/internal/bundle"
)

// inspectionSchema names the shape of inspection. The page that inspection points
// to says which changes need a new version.
const inspectionSchema = "BundleInspection/v2"

// inspection is what "bundle inspect --json" prints.
// docs/reference/bundle-inspection.md is the one description of the object and
// its fields: change the two together.
type inspection struct {
	Schema         string                 `json:"schema"`
	Result         string                 `json:"result"`
	Effect         string                 `json:"effect"`
	ManifestSHA256 string                 `json:"manifest_sha256,omitempty"`
	Complete       bool                   `json:"complete"`
	Diagnostics    []inspectionDiagnostic `json:"diagnostics"`
	Notices        []inspectionDiagnostic `json:"notices"`
}

// inspectionDiagnostic is one finding or notice, described on the same page.
type inspectionDiagnostic struct {
	Path   string `json:"path"`
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// runBundle implements "bundle inspect [--json] <bundle-dir>", which stages and
// starts nothing. Exit 0: no diagnostics; 1: diagnostics; 2: usage error.
// A notice changes no exit code.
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
	diags, notices, manifestSHA256 := bundle.Inspect(args[want-1], nil)
	n := len(diags)
	complete := whole(diags) && whole(notices)
	code := 0
	if n > 0 {
		code = 1
	}
	if asJSON {
		fmt.Fprint(stdout, inspectionJSON(diags, notices, manifestSHA256, complete))
		return code
	}
	for _, d := range diags {
		fmt.Fprintln(stdout, d)
	}
	for _, d := range notices {
		fmt.Fprintln(stdout, "notice:", d)
	}
	if !whole(diags) {
		fmt.Fprintf(stdout, "result: invalid diagnostics-listed=%d (list incomplete; nothing staged or started)\n", n)
	} else if n > 0 {
		fmt.Fprintf(stdout, "result: invalid diagnostics=%d (nothing staged or started)\n", n)
	} else {
		fmt.Fprintf(stdout, "result: ok manifest_sha256=%s (nothing staged or started)\n", manifestSHA256)
	}
	return code
}

// whole reports whether list was not cut short at a bound.
func whole(list []bundle.Diagnostic) bool { return len(list) == 0 || !list[len(list)-1].Incomplete() }

// inspectionJSON renders an inspection's outcome as one inspection object and a
// newline. Every diagnostic is already printable ASCII, and JSON encoding adds
// nothing else. HTML escaping is off: it would write each angle bracket and
// ampersand of a detail as six bytes, and nothing here is HTML.
func inspectionJSON(diags, notices []bundle.Diagnostic, manifestSHA256 string, complete bool) string {
	out := inspection{Schema: inspectionSchema, Result: "ok", Effect: "none", ManifestSHA256: manifestSHA256,
		Complete: complete, Diagnostics: make([]inspectionDiagnostic, len(diags)), Notices: make([]inspectionDiagnostic, len(notices))}
	if len(diags) > 0 {
		out.Result, out.ManifestSHA256 = "invalid", ""
	}
	for i, d := range diags {
		out.Diagnostics[i] = inspectionDiagnostic(d)
	}
	for i, d := range notices {
		out.Notices[i] = inspectionDiagnostic(d)
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(out) // cannot fail: out holds only strings and a bool, and a Buffer takes every write
	return b.String()
}
