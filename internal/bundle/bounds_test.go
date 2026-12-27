package bundle

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// writeBundle writes manifest as bundle.json, with each artifacts[] entry in
// it from artifact, and the contents as files f0, f1 and so on.
func writeBundle(t *testing.T, manifest string, contents ...string) string {
	dir := t.TempDir()
	err := os.WriteFile(dir+"/bundle.json", []byte(manifest), 0o644)
	for n, text := range contents {
		err = errors.Join(err, os.WriteFile(fmt.Sprintf("%s/f%d", dir, n), []byte(text), 0o644))
	}
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// manifest is a bundle.json valid but for its artifacts, given as JSON, and its
// parents, which it lacks: Inspect lists noParents for it.
func manifest(artifacts ...string) string {
	id := strings.Repeat("0", 32)
	return `{"schema": "` + Schema + `", "bundle_id": "bnd_` + id + `", "revision": 1, "scope": {"project": "prj_` + id + `", "initiative": "ini_` + id + `"},
		"package_kind": "FEATURE", "jobs": ["implementer.implementation/v1"], "profiles": ["plan-quality/v1"], "artifacts": [` + strings.Join(artifacts, ", ") + `]}`
}

const noParents = "missing-field $.parents: required field is absent"

// evaluation is the artifacts[] entry of QualityEvaluation/v1 n, whose bytes
// are content, in file f<file>.
func evaluation(n, file int, content string) string {
	return fmt.Sprintf(`{"id": "qev_%032x", "revision": 1, "schema": "QualityEvaluation/v1", "path": "f%d", "sha256": "%x", "refs": []}`, n, file, sha256.Sum256([]byte(content)))
}

// inspected is Inspect's diagnostics as lines, the manifest digest dropped.
func inspected(dir string) (lines []string) {
	diags, _, _ := Inspect(dir, nil)
	for _, d := range diags {
		lines = append(lines, d.String())
	}
	return lines
}

// TestInspectShortensText pins the lines printed for a value or key of exactly
// MaxTextBytes, shown whole, and past it, cut and marked: a key plain as cut, a
// quoted key, a string cut before a two-byte character it splits, and a number.
func TestInspectShortensText(t *testing.T) {
	k := strings.Repeat("k", 256)
	want := []string{
		"empty-set $.artifacts: bundle declares no artifacts; missing content is not admissible",
		`invalid-id $.bundle_id: want bnd_<32 lowercase hex>, got "` + k[1:] + `"...(shortened)`,
		`unsupported-job $.jobs[0]: job/version "` + k + `" is not supported`,
		`unsupported-job $.jobs[1]: job/version "` + k + `"...(shortened) is not supported`,
		`unsupported-job $.jobs[2]: job/version "x...(shortened)" is not supported`,
		"unknown-field $." + k + ": field is not part of ExternalPlanningBundle/v1",
		"unknown-field $." + k + "...(shortened): field is not part of ExternalPlanningBundle/v1",
		`unsupported-package-kind $.package_kind: want "FEATURE", got "` + k + `"...(shortened)`,
		noParents,
		`unsupported-profile $.profiles[0]: profile/version "` + k + `"...(shortened) is not supported`,
		"invalid-revision $.revision: want integer >= 1, got -" + strings.Repeat("7", 255) + "...(shortened)",
		"missing-field $.scope: required field is absent",
		`unknown-field $["-` + k[1:] + `"...(shortened)]: field is not part of ExternalPlanningBundle/v1`,
	}
	dir := writeBundle(t, `{"schema": "ExternalPlanningBundle/v1", "bundle_id": "`+k[1:]+"\u00e9"+`", "revision": -`+strings.Repeat("7", 256)+`,
		"jobs": ["`+k+`", "`+k+`k", "x...(shortened)"], "package_kind": "`+k+`k", "profiles": ["`+k+`k"], "artifacts": [], "`+k+`": 1, "`+k+`-": 1, "-`+k+`": 1}`)
	if got := inspected(dir); !slices.Equal(got, want) {
		t.Errorf("Inspect listed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestInspectShortensPaths nests 2,000 objects under 99-byte keys, each
// repeating its key. The paths of the first ten levels, up to 1,001 bytes, are
// shown whole and every deeper one is cut at MaxPathBytes. A path is built only
// until it passes that, at 1,101 bytes, and the deepest faults come first, so
// the paths built spend the file's length on a list of exactly this many: a path
// built whole would spend it on two.
func TestInspectShortensPaths(t *testing.T) {
	key := strings.Repeat("k", 99)
	line := func(d int) string {
		path := "$" + strings.Repeat("."+key, d)
		if len(path) > 1024 {
			path = path[:1024] + "...(shortened)"
		}
		return "duplicate-key " + path + ": key repeats an earlier key of this object"
	}
	for d, whole := range map[int]int{12: 10, 2000: 0} {
		raw := strings.Repeat(`{"`+key+`":`, d) + "1" + strings.Repeat(`,"`+key+`":1}`, d)
		want := []string{}
		if whole == 0 { // each path charged 1,101 bytes
			raw += strings.Repeat(" ", 1101*400-len(raw))
			want = append(slices.Repeat([]string{line(d)}, 400), incomplete.String())
		} else { // enough room for every path
			raw += strings.Repeat(" ", 20000)
			for n := 1; n <= d; n++ {
				want = append(want, line(n))
			}
		}
		if got := inspected(writeBundle(t, raw)); !slices.Equal(got, want) {
			t.Errorf("%d levels: %d lines, want %d; first %.80q, last %.80q", d, len(got), len(want), got[0], got[len(got)-1])
		}
	}
}

// TestAddShortensLine pins the caps add itself puts on a path and a detail,
// whatever built them, at the cap and one byte past it.
func TestAddShortensLine(t *testing.T) {
	path, detail, c := strings.Repeat("p", 1024), strings.Repeat("d", 3072), checker{}
	c.add(path, "code", "%s", detail)
	c.add(path+"p", "code", "%s", detail+"d")
	if got, want := c.done(true), []Diagnostic{{path, "code", detail}, {path + "...(shortened)", "code", detail + "...(shortened)"}}; !slices.Equal(got, want) {
		t.Errorf("add kept %q, want %q", got, want)
	}
}

// TestDetailKeepsItsReason names two texts, each longer than MaxTextBytes and
// all escapes, in one detail: MaxDetailBytes leaves the words after them.
func TestDetailKeepsItsReason(t *testing.T) {
	var c checker
	name := strings.Repeat("\x7f", 300)
	c.provenance(map[string]any{"producer": name, "reviewer": name + "b"}, "$", nil)
	want := strings.Repeat(`\x7f`, 256)
	if d := c[0].Detail; d != `producer "`+want+`"...(shortened) and reviewer "`+want+`"...(shortened) are not a pair the owner-attested trust profile names` {
		t.Errorf("detail of %d bytes ends %q", len(d), d[max(0, len(d)-80):])
	}
}

func TestCountValues(t *testing.T) {
	for raw, want := range map[string]int{
		`0`: 0, `[]`: 1, `{}`: 1, `[1, 2, 3]`: 3, `{"a": [1, {"b": 2}], "c": 3}`: 5,
		`["[,{", "\",[", "\\", 1]`: 4, `{"\\\"[{,": 1}`: 1, `["`: 1, `["\`: 1,
	} {
		if got := countValues([]byte(raw)); got != want {
			t.Errorf("countValues(%q) = %d, want %d", raw, got, want)
		}
	}
}

// zeros is a JSON array that countValues counts as n.
func zeros(n int) string { return "[" + strings.Repeat("0,", n-1) + "0]" }

// TestValuesCap pins MaxValues, 524,288, at it and one value past it: over
// bundle.json alone, and over bundle.json and its artifact contents together.
// Bytes named twice count once, a content past the cap is reported in place of
// what decoding it would find, and no later content is decoded or reported, but
// for the end of the list saying so.
func TestValuesCap(t *testing.T) {
	const notObject = ".content: want one JSON object with unique keys and exact strings"
	for n, want := range map[int]string{524288: "invalid-type $: want object", 524289: "too-many-values $: bundle.json holds more than 524288 JSON values"} {
		if got := inspected(writeBundle(t, zeros(n))); !slices.Equal(got, []string{want}) {
			t.Errorf("%d values in bundle.json: Inspect listed %q, want %q", n, got, want)
		}
	}
	for over, want := range [][]string{
		{"invalid-content $.artifacts[0]" + notObject, "invalid-content $.artifacts[2]" + notObject, noParents},
		{"invalid-content $.artifacts[0]" + notObject, "too-many-values $.artifacts[2].content: content takes the bundle past 524288 JSON values", noParents, incomplete.String()},
	} {
		t.Run(fmt.Sprintf("bundle-%d-past-cap", over), func(t *testing.T) {
			first := zeros(200000)
			// The manifest's own values: its object, 7 commas, its scope and
			// the comma in it, 3 arrays and, for each entry, an object, its 5
			// commas, its refs and, but for the first, the comma before it.
			own := 13 + 8*(3+over) - 1
			second := zeros(524288 - own - 200000 + over)
			entries := []string{evaluation(0, 0, first), evaluation(1, 0, first), evaluation(2, 1, second), evaluation(3, 2, "[]")}
			if got := inspected(writeBundle(t, manifest(entries[:3+over]...), first, second, "[]")); !slices.Equal(got, want) {
				t.Errorf("Inspect listed %q, want %q", got, want)
			}
		})
	}
}

// chains is as many chains of 9,000 one-field objects as countValues counts, in
// a list, as at most n; encoding/json decodes no more than 10,000 levels.
func chains(n int) string {
	chain := strings.Repeat(`{"":`, 9000) + "0" + strings.Repeat("}", 9000)
	return strings.TrimSuffix(strings.Repeat(chain+",", n/9001), ",")
}

// TestValueMemory decodes about 100,000 counted values of each shape and bounds
// the bytes they hold to 512 for each counted: the shapes are those with the
// most structure for the values they count, and objects of nine fields, the
// first size past a map's smallest.
func TestValueMemory(t *testing.T) {
	list := func(unit string) string {
		return "[" + strings.Repeat(unit+",", 100000/countValues([]byte(unit+","))) + "0]"
	}
	for label, text := range map[string]string{"zeros": list("0"), "empty-objects": list("{}"), "empty-arrays": list("[]"), "arrays": list("[0]"),
		"objects": list(`{"":0}`), "nested-objects": list(`{"":{"":{"":{"":0}}}}`), "chains": "[" + chains(100000) + "]",
		"nine-fields": list(`{"a":0,"b":0,"c":0,"d":0,"e":0,"f":0,"g":0,"h":0,"i":0}`)} {
		t.Run(label, func(t *testing.T) {
			raw := []byte(text)
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			v, ok := decodeValue(raw)
			runtime.GC()
			runtime.ReadMemStats(&after)
			held, n := int64(after.HeapAlloc)-int64(before.HeapAlloc), int64(countValues(raw))
			t.Logf("%d bytes held for each of %d values", held/n, n)
			if !ok || n < 90000 || held > 512*n {
				t.Errorf("decoded %v: %d bytes held for %d values, want at most 512 each", ok, held, n)
			}
			runtime.KeepAlive(v)
			runtime.KeepAlive(raw)
		})
	}
}

// TestInspectMemory inspects, each in a process of its own, bundles at MaxValues
// and bounds the heap that process ever took from the system to 1 GiB: chains
// beside 8 evaluations that keep a 16 MiB revision each, so at MaxArtifactBytes
// too; and entries that are each a Work Item. The count of diagnostics at one
// field shows that its content was decoded, not refused. It logs the figure.
func TestInspectMemory(t *testing.T) {
	const dirVar, fieldVar = "PRIFLY_TEST_INSPECT_DIR", "PRIFLY_TEST_INSPECT_FIELD"
	if dir := os.Getenv(dirVar); dir != "" {
		diags, _, _ := Inspect(dir, nil)
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		found := 0
		for _, d := range diags {
			if strings.HasSuffix(d.Path, os.Getenv(fieldVar)) {
				found++
			}
		}
		fmt.Printf("heap %d found %d\n", m.HeapSys, found)
		return
	}
	pad := func(s string) string { return s + strings.Repeat(" ", MaxFileBytes-len(s)) }
	revisions, revisionEntries := []string{}, []string{}
	for i := range 8 {
		head, tail := fmt.Sprintf(`{"results": [{"evidence": {"id": "bsl_%032x", "revision": `, i), `}}]}`
		revisions = append(revisions, head+strings.Repeat("7", MaxFileBytes-len(head)-len(tail))+tail)
		revisionEntries = append(revisionEntries, evaluation(i, i, revisions[i]))
	}
	items := make([]string, MaxValues/3-10)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id":"wi_%032x","schema":"WorkItem/v1"}`, i)
	}
	for label, c := range map[string]struct {
		manifest string
		contents []string
		field    string
		found    int
	}{
		"chains-and-revisions": {pad(manifest(strings.Join(revisionEntries, ","), chains(MaxValues-9001))), revisions, ".evidence.id", 8},
		"work-items":           {manifest(items...), nil, ".path", 250},
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel() // each measures only its own process
			cmd := exec.Command(os.Args[0], "-test.run=^TestInspectMemory$", "-test.count=1")
			cmd.Env = append(os.Environ(), dirVar+"="+writeBundle(t, c.manifest, c.contents...), fieldVar+"="+c.field)
			out, err := cmd.CombinedOutput()
			var heap, found int
			if _, scanErr := fmt.Sscanf(string(out), "heap %d found %d", &heap, &found); err != nil || scanErr != nil {
				t.Fatalf("%v, %v: %.500s", err, scanErr, out)
			}
			t.Logf("%d MiB of heap", heap>>20)
			if heap > 1<<30 || found != c.found {
				t.Errorf("%d bytes of heap, %d diagnostics at %s; want at most %d, %d", heap, found, c.field, 1<<30, c.found)
			}
		})
	}
}
