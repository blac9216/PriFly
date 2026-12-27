// Package bundle inspects local external planning bundles. This file is its
// input-safety layer: every read of bundle content goes through ReadRegular
// (bundle.json) or readRegular (artifacts, within MaxArtifactBytes), every
// JSON document through DecodeJSON (Inspect applies its two checks,
// decodeValue and faults, separately), and every bundle-derived string that
// reaches output through Quote or Member.
package bundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"unicode/utf8"
)

// MaxFileBytes caps every file ReadRegular reads; reading stops one byte past
// the cap, so a larger file is reported and never read into memory whole.
const MaxFileBytes = 16 << 20

// MaxArtifactBytes caps the bytes Inspect reads from artifact files in one
// bundle, counted per read, so entries naming one file many times cannot make
// it read without end; as for MaxFileBytes, reading stops one byte past the
// cap. It is an implementation guard: no planning document fixes a value.
const MaxArtifactBytes = 8 * MaxFileBytes

// MaxValues caps the JSON values Inspect decodes in one bundle, as countValues
// counts them over bundle.json and each distinct artifact content it decodes. A
// content that takes the total past the cap is reported and never decoded, and
// no later one is. It is an implementation guard: no planning document fixes a
// value.
//
// It bounds memory, which MaxFileBytes does not: a decoded value can cost far
// more than its text. The dearest known per value counted is a chain of
// one-field objects, {"":{"":0}}, each level a map of about 340 bytes; at 512
// bytes a value, this cap holds 256 MiB, and the text caps above about as much
// again. Go's collector by default lets a heap reach about twice what is held,
// so an inspection is expected to stay within 1 GiB of heap. TestValueMemory
// pins the 512 bytes and TestInspectMemory the 1 GiB, each on the shapes it
// names.
const MaxValues = 1 << 19

// MaxTextBytes, MaxPathBytes and MaxDetailBytes cap the text of one diagnostic:
// the bytes of a bundle's string, number or key shown by Quote or Member,
// before escaping, and of a whole path and a whole detail. What is longer is cut
// there and followed by shortened, so a line is at most its code, the last two
// caps, two marks and three separators. MaxTextBytes shows any one file name
// whole (Linux allows 255 bytes), and MaxDetailBytes any detail naming two such
// texts, fully escaped, with its reason; only the names of a long cycle pass
// it. They are implementation guards: no planning document fixes a value.
const (
	MaxTextBytes   = 256
	MaxPathBytes   = 1024
	MaxDetailBytes = 3072
)

// shortened marks text cut at a cap. It stands outside any closed quotes, or
// ends the path or detail, where exact text never has it: inside closed quotes
// the same characters are the bundle's own.
const shortened = "...(shortened)"

// shorten returns s and "" when s holds at most limit bytes, else its first
// limit bytes, or in valid UTF-8 up to three fewer so as not to split a
// character, and shortened.
func shorten(s string, limit int) (head, mark string) {
	if len(s) <= limit {
		return s, ""
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit], shortened
}

// incomplete ends a diagnostic list that stopped at a bound: MaxDiagnostics,
// the path budget of Faults, MaxArtifactBytes or, in an artifact, MaxValues.
var incomplete = Diagnostic{"$", "incomplete-diagnostics", "list is incomplete: inspect stopped at a bound and diagnostics past it are not listed"}

// incompleteNotices ends a list of notices cut at MaxDiagnostics.
var incompleteNotices = Diagnostic{"$", "incomplete-notices", "more notices were found than are listed"}

// Incomplete reports whether d is the entry ending a list that was cut short.
func (d Diagnostic) Incomplete() bool { return d == incomplete || d == incompleteNotices }

// ReadRegular reads name through root, so the name cannot resolve outside the
// root by "..", an absolute path or a symlink. The file must be a regular file,
// checked before it is opened so a FIFO or device found there is never opened
// (opening one can block; one swapped in between the check and the open still
// can, a risk the owner accepted), still the same file once open, and at most
// MaxFileBytes long. On failure it returns a fixed reason for a diagnostic
// instead of the bytes; the reason never contains name.
func ReadRegular(root *os.Root, name string) ([]byte, string) {
	b, reason := readRegular(root, name, MaxFileBytes)
	if reason != "" {
		b = nil
	}
	return b, reason
}

// directory is what readRegular uses of an *os.Root, so a test can swap a file.
type directory interface {
	Stat(name string) (os.FileInfo, error)
	Open(name string) (*os.File, error)
}

// readRegular is ReadRegular with a cap of limit bytes; on failure it also
// returns any bytes it consumed.
func readRegular(root directory, name string, limit int) ([]byte, string) {
	info, err := root.Stat(name)
	// A permission error names a file that is present but out of reach, through
	// a directory component that may not be traversed: reporting it as a name
	// that does not resolve would tell the operator the file is missing or
	// outside the bundle. A mode-000 file is reported the same way, by the open
	// below, since stat succeeds on it.
	if errors.Is(err, fs.ErrPermission) {
		return nil, "cannot be read"
	} else if err != nil {
		return nil, "does not resolve to a file inside the bundle directory"
	} else if !info.Mode().IsRegular() {
		return nil, "is not a regular file"
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, "cannot be read"
	}
	defer f.Close()
	return readChecked(f, info, limit)
}

// readChecked reads f, opened for the regular file that info describes. It
// first re-checks that f is that same file, so a FIFO or other file swapped in
// between the check and the open is rejected before any read can block on it;
// being the same file as info, f is regular.
func readChecked(f *os.File, info os.FileInfo, limit int) ([]byte, string) {
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, "changed between the check and the open"
	}
	return readCapped(f, limit)
}

// readCapped reads r to EOF but consumes at most limit+1 bytes, so a larger
// input is reported without being read into memory whole. On failure it
// returns the bytes consumed with the reason.
func readCapped(r io.Reader, limit int) ([]byte, string) {
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if err != nil {
		return b, "cannot be read"
	} else if len(b) > limit {
		return b, fmt.Sprintf("exceeds the %d-byte size cap", limit)
	}
	return b, ""
}

// countValues returns how many JSON values raw holds, counted without decoding
// it as the commas and opening brackets outside its strings: at least one per
// value but the outermost, and one more for an empty array or object. Where raw
// is not valid JSON the count still covers all that decodeValue and faults read
// of it, since they stop at the first error.
func countValues(raw []byte) (n int) {
	inString := false
	for i := 0; i < len(raw); i++ {
		switch b := raw[i]; {
		case b == '"':
			inString = !inString
		case b == '\\': // only in a string, in valid JSON
			i++
		case !inString && (b == ',' || b == '[' || b == '{'):
			n++
		}
	}
	return n
}

// DecodeJSON decodes raw as exactly one JSON value, keeping numbers as
// json.Number. ok is false when raw is not valid JSON, when anything but JSON
// whitespace follows the value (a stray "}", "]]]" or a second value), or when
// Faults finds a repeated key or a string that would not decode exactly. It does
// not count values: the caller checks countValues first.
func DecodeJSON(raw []byte) (v any, ok bool) {
	v, ok = decodeValue(raw)
	return v, ok && Faults(raw) == nil
}

// decodeValue is DecodeJSON without Faults: ok is whether raw is one JSON value.
func decodeValue(raw []byte) (v any, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	// InputOffset is the end of the decoded value.
	ok = dec.Decode(&v) == nil && dec.InputOffset() == int64(len(bytes.TrimRight(raw, " \t\r\n")))
	return v, ok
}

// Quote renders a decoded JSON value for output as printable ASCII: a string
// quoted with every control and non-ASCII character escaped, a number or
// boolean as its JSON literal, null as "null", and an array or object by kind
// only, so none of its contents are printed. A string or number past
// MaxTextBytes is cut there and marked, after the closing quote of a string.
func Quote(v any) string {
	switch v := v.(type) {
	case string:
		head, mark := shorten(v, MaxTextBytes)
		return strconv.QuoteToASCII(head) + mark
	case json.Number:
		head, mark := shorten(string(v), MaxTextBytes)
		return head + mark
	case bool:
		return fmt.Sprint(v)
	case nil:
		return "null"
	case []any:
		return "array"
	}
	return "object"
}

var plainKeyRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Member returns the JSON path of object field key under path: path.key when
// key is a plain identifier, otherwise path["key"] with key escaped as by Quote.
// A key past MaxTextBytes is cut there and marked: path.key...(shortened), when
// what is left is plain, or path["key"...(shortened)].
func Member(path, key string) string {
	head, mark := shorten(key, MaxTextBytes)
	if plainKeyRE.MatchString(head) {
		return path + "." + head + mark
	}
	return path + "[" + strconv.QuoteToASCII(head) + mark + "]"
}

// Faults returns the diagnostics of faults as a list (see checker.done).
func Faults(raw []byte) []Diagnostic {
	c, complete := faults(raw)
	return c.done(complete)
}

// faults walks raw's tokens and collects a diagnostic at
// the JSON path of each object key repeated in its object and of each key or
// string value that is not valid UTF-8 or escapes an unpaired surrogate, which
// encoding/json would silently resolve to the last value or map to U+FFFD. The
// walk ends at a syntax error or after the first value without reporting it:
// DecodeJSON then returns ok=false and Inspect adds invalid-json. A path is
// built only for a fault and only until it passes MaxPathBytes, where add cuts
// it, and the walk ends, with complete false, at a fault found once the paths
// built total len(raw) bytes, so the time spent on paths stays linear in
// len(raw) however deep raw nests.
func faults(raw []byte) (c checker, complete bool) {
	type frame struct {
		key  string          // object: the key whose value is next or open
		keys map[string]bool // nil for an array
		next int             // array: next index; object: 1 when a value is next
	}
	// The root frame is an object awaiting the value of its member at $.
	dec, stack, budget := json.NewDecoder(bytes.NewReader(raw)), []*frame{{keys: map[string]bool{}, next: 1}}, len(raw)
	dec.UseNumber() // as DecodeJSON: 1e400 is valid JSON and must not end the walk
	add := func(code, detail string) {
		if complete = budget > 0; !complete {
			return
		}
		path := []byte("$") // appended to, never re-copied per level
		for _, f := range stack[1:] {
			if len(path) > MaxPathBytes {
				break
			} else if f.keys == nil {
				path = fmt.Appendf(path, "[%d]", f.next-1)
			} else {
				path = append(path, Member("", f.key)...)
			}
		}
		c.add(string(path), code, "%s", detail)
		budget -= len(path)
	}
	for complete = true; complete && (len(stack) > 1 || stack[0].next == 1); {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return c, true
		}
		f, isKey := stack[len(stack)-1], false
		s, isString := tok.(string)
		switch {
		case tok == json.Delim('}') || tok == json.Delim(']'):
			stack = stack[:len(stack)-1]
		case f.keys == nil:
			f.next++
		case f.next == 0:
			f.key, f.next, isKey = s, 1, true
		default:
			f.next = 0
		}
		reason := ""
		if isString {
			reason = textFault(raw[start:dec.InputOffset()])
		}
		switch {
		case tok == json.Delim('{'):
			stack = append(stack, &frame{keys: map[string]bool{}})
		case tok == json.Delim('['):
			stack = append(stack, &frame{})
		case reason != "":
			add("invalid-string", "string "+reason)
		case isKey && f.keys[s]:
			add("duplicate-key", "key repeats an earlier key of this object")
		case isKey:
			f.keys[s] = true
		}
	}
	return c, complete
}

// textFault returns why the string token in lit (the token and any separators
// before it) would not decode exactly: invalid UTF-8 or a \u escape of an
// unpaired surrogate; "" if it decodes exactly. Token has checked its syntax.
func textFault(lit []byte) string {
	if !utf8.Valid(lit) {
		return "is not valid UTF-8"
	}
	// escape reports whether lit holds, at i, a \u escape of a unit in [lo, hi].
	escape := func(i int, lo, hi uint64) bool {
		if i+6 > len(lit) || lit[i] != '\\' || lit[i+1] != 'u' {
			return false
		}
		n, _ := strconv.ParseUint(string(lit[i+2:i+6]), 16, 16)
		return n >= lo && n <= hi
	}
	for i := 0; i < len(lit); i++ {
		switch {
		case escape(i, 0xd800, 0xdbff) && escape(i+6, 0xdc00, 0xdfff):
			i += 11
		case escape(i, 0xd800, 0xdfff):
			return "escapes an unpaired surrogate"
		case lit[i] == '\\':
			i++
		}
	}
	return ""
}
