// Package packets puts together what one Worker job, or Pilot, is given, or refuses it and
// names the input at fault. A refusal never quotes a value that it was handed.
package packets

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Reason says why an input was refused.
type Reason string

const (
	Missing    Reason = "missing"
	Undeclared Reason = "undeclared"
	// NotEmptiable is an input marked empty where the job does not allow that, and
	// NoReason one that is empty without saying why.
	NotEmptiable  Reason = "may_not_be_empty"
	NoReason      Reason = "empty_without_reason"
	Malformed     Reason = "malformed"
	NotText       Reason = "not_text"
	Unresolved    Reason = "unresolved"
	Unavailable   Reason = "unavailable"
	Truncated     Reason = "truncated"
	WrongRevision Reason = "wrong_revision"
	WrongDigest   Reason = "wrong_digest"
	Placeholder   Reason = "placeholder"
	NoLimit       Reason = "no_size_limit"
	TooLarge      Reason = "too_large"
)

// Refusal is the error for an input that was refused.
type Refusal struct {
	Input  string
	Reason Reason
}

func (r *Refusal) Error() string { return "packets: " + r.Input + ": " + string(r.Reason) }

var plainName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

func refuse(input string, why Reason) error {
	if !plainName.MatchString(input) {
		input = "a name that is not plain"
	}
	return &Refusal{input, why}
}

// Content is what a reader returned, or what the caller read earlier and attaches.
type Content struct {
	Bytes []byte
	// Digest is the SHA-256 of the whole content at its source, and Revision its record
	// revision or commit. A reader must state both even when Bytes holds only a part.
	Digest, Revision string
	// Unavailable is a reader's answer when it cannot give the content.
	Unavailable bool
}

// Reader reads one piece of content for one attempt.
type Reader func(ctx context.Context, args map[string]string) Content

// Reference names one exact piece of content and how it is read: attached, or through
// a named reader.
type Reference struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Source string `json:"source"`
	// Authority is "governing" for instructions and approved obligations, else "evidence".
	Authority string `json:"authority"`
	Scope     string `json:"scope"`
	// Either Revision and Digest are set, or Commit and, where it is known, Digest.
	Revision string            `json:"revision,omitempty"`
	Commit   string            `json:"commit,omitempty"`
	Digest   string            `json:"digest"`
	Attached *Content          `json:"-"`
	Reader   string            `json:"reader,omitempty"`
	Args     map[string]string `json:"args,omitempty"`
}

// Resolved is a reference whose content was read and is the assigned one. Digest is always set.
type Resolved struct {
	Reference
	Availability string `json:"availability"` // "attached" or "reader"
	Content      string `json:"content,omitempty"`
}

var (
	digestForm = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitForm = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// flaw says what is wrong with texts that must each say something, or returns "".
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

func (r Reference) flaw() Reason {
	texts := []string{r.Kind, r.ID, r.Source, r.Authority, r.Scope, cmp.Or(r.Commit, r.Revision)}
	if r.Attached == nil {
		texts = append(texts, r.Reader)
	}
	for k, v := range r.Args {
		texts = append(texts, k, v)
	}
	if why := flaw(texts...); why != "" {
		return why
	}
	switch {
	case r.Authority != "governing" && r.Authority != "evidence",
		r.Commit != "" && (r.Revision != "" || !commitForm.MatchString(r.Commit)),
		(r.Commit == "" || r.Digest != "") && !digestForm.MatchString(r.Digest),
		r.Attached != nil && (r.Reader != "" || r.Args != nil):
		return Malformed
	}
	return ""
}

// resolve reads r's content and compares it with what r names.
func (r Reference) resolve(ctx context.Context, readers map[string]Reader) (Resolved, Reason) {
	if why := r.flaw(); why != "" {
		return Resolved{}, why
	}
	out := Resolved{Reference: r, Availability: "attached"}
	if r.Attached == nil {
		read := readers[r.Reader]
		if read == nil {
			return Resolved{}, Unresolved
		}
		c := read(ctx, maps.Clone(r.Args))
		r.Attached, out.Availability = &c, "reader"
	} else {
		out.Content = string(r.Attached.Bytes)
	}
	sum := sha256.Sum256(r.Attached.Bytes)
	out.Digest = hex.EncodeToString(sum[:])
	switch {
	case r.Attached.Unavailable:
		return Resolved{}, Unavailable
	case r.Attached.Revision != cmp.Or(r.Commit, r.Revision):
		return Resolved{}, WrongRevision
	case r.Attached.Digest != out.Digest:
		return Resolved{}, Truncated
	case r.Digest != "" && r.Digest != out.Digest:
		return Resolved{}, WrongDigest
	case !utf8.ValidString(out.Content):
		return Resolved{}, NotText
	}
	out.Attached = nil
	return out, ""
}
