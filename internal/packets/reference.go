// Package packets puts together what a Worker job or Pilot is given beside its instructions.
// Every field that the job declares is present and every reference is the exact content that
// was assigned, or the job is refused with the field's name and the reason. A refusal never
// quotes a value it was handed. The tools are still missing, so the result is not a packet.
package packets

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Reason says why something was refused.
type Reason string

const (
	Malformed     Reason = "malformed"
	NotText       Reason = "not_text"
	Placeholder   Reason = "placeholder"
	Unresolved    Reason = "unresolved" // a reader that does not exist
	Unavailable   Reason = "unavailable"
	WrongRevision Reason = "wrong_revision"
	// Truncated is content whose bytes are not the ones that its own digest names.
	Truncated   Reason = "truncated"
	WrongDigest Reason = "wrong_digest"
)

// Content is what a reader returned, or what the caller read earlier and attaches.
type Content struct {
	Bytes []byte
	// Digest is the SHA-256 of the whole content at its source, in lower-case hex, and
	// Revision its record revision or commit. A reader states both for what it found, never
	// for what it was asked for, also when Bytes holds only a part.
	Digest, Revision string
	// Unavailable is a reader's answer when it cannot give the content.
	Unavailable bool
}

// Reader reads one piece of content for one attempt.
type Reader func(ctx context.Context, args map[string]string) Content

// Reference names one exact piece of content and how it is read.
type Reference struct {
	// Kind, ID and Source say what the content is, which one, and where it comes from.
	Kind, ID, Source string
	// Authority is "governing" for instructions and approved obligations, else "evidence".
	Authority string
	// Scope says what the content covers.
	Scope string
	// Exactly one of Revision, a record's revision number, and Commit is set. With a
	// Commit, Digest may be left out, and then only the reader's own digest is compared.
	Revision, Commit, Digest string
	// Exactly one of Attached and Reader is set. Args are the arguments for Reader.
	Attached *Content
	Reader   string
	Args     map[string]string
}

// Resolved is a reference whose content was read and is the assigned one. Its Digest is
// always set.
type Resolved struct {
	Reference
	// Text is the attached content. It is empty for content that is read through a reader.
	Text string
}

var (
	digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitForm = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// flaw says what is wrong with the first of texts that is blank, is not UTF-8 or holds a
// placeholder, or returns "".
func flaw(texts ...string) Reason {
	for _, t := range texts {
		switch {
		case !utf8.ValidString(t):
			return NotText
		case strings.TrimSpace(t) == "":
			return Malformed
		case strings.Contains(t, "${") || strings.Contains(t, "{{"):
			return Placeholder
		}
	}
	return ""
}

// flaw says what is wrong with r itself, before anything is read, or returns "".
func (r Reference) flaw() Reason {
	texts := []string{r.Kind, r.ID, r.Source, r.Authority, r.Scope, cmp.Or(r.Commit, r.Revision)}
	if r.Digest != "" {
		texts = append(texts, r.Digest)
	}
	if r.Attached == nil {
		texts = append(texts, r.Reader)
	}
	for _, name := range slices.Sorted(maps.Keys(r.Args)) {
		texts = append(texts, name, r.Args[name])
	}
	if why := flaw(texts...); why != "" {
		return why
	}
	n, err := strconv.ParseInt(r.Revision, 10, 64)
	byRevision := r.Commit == "" && err == nil && n > 0 && strconv.FormatInt(n, 10) == r.Revision && r.Digest != ""
	byCommit := r.Revision == "" && commitForm.MatchString(r.Commit)
	switch {
	case r.Authority != "governing" && r.Authority != "evidence",
		!byRevision && !byCommit,
		r.Digest != "" && !digestForm.MatchString(r.Digest),
		r.Attached != nil && (r.Reader != "" || len(r.Args) > 0):
		return Malformed
	}
	return ""
}

// resolve reads r's content and compares it with what r names. It returns the reason when r
// is refused, and "" otherwise.
func (r Reference) resolve(ctx context.Context, readers map[string]Reader) (Resolved, Reason) {
	if why := r.flaw(); why != "" {
		return Resolved{}, why
	}
	content, text := r.Attached, ""
	if content == nil {
		read := readers[r.Reader]
		if read == nil {
			return Resolved{}, Unresolved
		}
		c := read(ctx, maps.Clone(r.Args))
		content = &c
	} else {
		text = string(content.Bytes)
	}
	sum := sha256.Sum256(content.Bytes)
	digest := hex.EncodeToString(sum[:])
	switch {
	case content.Unavailable:
		return Resolved{}, Unavailable
	case content.Revision != cmp.Or(r.Commit, r.Revision):
		return Resolved{}, WrongRevision
	case content.Digest != digest:
		return Resolved{}, Truncated
	case r.Digest != "" && r.Digest != digest:
		return Resolved{}, WrongDigest
	case !utf8.ValidString(text):
		return Resolved{}, NotText
	}
	r.Digest, r.Attached, r.Args = digest, nil, maps.Clone(r.Args)
	return Resolved{r, text}, ""
}
