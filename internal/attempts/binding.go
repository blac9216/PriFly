// Package attempts holds the rules for whether a message comes from the Worker Attempt it
// names. It reads no clock, file, database or network: the caller passes in everything a
// decision depends on, and saves what comes out. prifly-worker will use the message types,
// so this package must not import internal/store or a database driver.
package attempts

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"slices"
	"time"
)

// Kind is what a message is. Only a Result can end an attempt. The others are
// provisional and satisfy no gate.
type Kind string

const (
	Progress       Kind = "progress"
	Result         Kind = "result"
	ContextRequest Kind = "context_request"
	Blocker        Kind = "blocker"
	ContractError  Kind = "contract_error"
)

// Reason says why a message was rejected.
type Reason string

const (
	NotAllowed Reason = "not_allowed"
	Expired    Reason = "expired"
)

// Secret is what an attempt proves itself with: 32 random bytes. A function holds
// them so that printing a Secret, or any value holding one, shows no byte of it: for some
// verbs fmt follows even a pointer.
type Secret struct{ reveal func() [32]byte }

// Bytes returns the secret itself, for the one file the attempt reads it from.
func (s Secret) Bytes() []byte { v := s.reveal(); return v[:] }

// Subject is the exact record revision an attempt works on.
type Subject struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Digest   string `json:"digest"`
}

// Manifests holds the digests of the prompt, tool and output manifests of an attempt.
type Manifests struct {
	Prompt string `json:"prompt"`
	Tool   string `json:"tool"`
	Output string `json:"output"`
}

// Identity is what a secret is bound to and every message repeats. Role and job are
// compared as exact text: this package defines no names for either.
type Identity struct {
	Attempt    string    `json:"attempt"`
	Run        string    `json:"run"`
	Generation int64     `json:"generation"`
	Role       string    `json:"role"`
	Job        string    `json:"job"`
	Subject    Subject   `json:"subject"`
	Manifests  Manifests `json:"manifests"`
}

// Binding is Factory's side of a secret. It holds the secret's digest, never the secret.
type Binding struct {
	Identity
	// Expires is the first moment at which the secret is no longer valid.
	Expires time.Time
	// Allowed names the kinds of message the attempt may send.
	Allowed      []Kind
	SecretDigest [sha256.Size]byte
}

// Bind makes a new secret and binds it to who, until expires, for the allowed kinds.
func Bind(who Identity, expires time.Time, allowed ...Kind) (Secret, Binding) {
	var v [32]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return Secret{func() [32]byte { return v }}, Binding{who, expires, slices.Clone(allowed), sha256.Sum256(v[:])}
}

// Proves reports whether presented is the secret of b's attempt, in the Factory's current generation.
func (b Binding) Proves(presented []byte, generation int64) bool {
	return b.proves(presented) && b.Generation == generation
}

// proves reports whether presented is the secret b was made with.
func (b Binding) proves(presented []byte) bool {
	d := sha256.Sum256(presented)
	return subtle.ConstantTimeCompare(d[:], b.SecretDigest[:]) == 1
}

// differs names the first field of m that is not the bound one, or returns "".
func (b Binding) differs(m Identity) Reason {
	for _, f := range []struct {
		name  Reason
		equal bool
	}{
		{"attempt", m.Attempt == b.Attempt},
		{"run", m.Run == b.Run},
		{"generation", m.Generation == b.Generation},
		{"role", m.Role == b.Role},
		{"job", m.Job == b.Job},
		{"subject.id", m.Subject.ID == b.Subject.ID},
		{"subject.revision", m.Subject.Revision == b.Subject.Revision},
		{"subject.digest", m.Subject.Digest == b.Subject.Digest},
		{"manifests.prompt", m.Manifests.Prompt == b.Manifests.Prompt},
		{"manifests.tool", m.Manifests.Tool == b.Manifests.Tool},
		{"manifests.output", m.Manifests.Output == b.Manifests.Output},
	} {
		if !f.equal {
			return f.name
		}
	}
	return ""
}

// denies says why the secret does not cover a new message of kind k at now, or returns "".
func (b Binding) denies(k Kind, now time.Time) Reason {
	switch {
	case !slices.Contains(b.Allowed, k):
		return NotAllowed
	case !now.Before(b.Expires):
		return Expired
	}
	return ""
}
