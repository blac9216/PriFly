package publication

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/store"
)

// ErrConflict is returned for a command ID that is already taken by other request bytes or another sender.
var ErrConflict = errors.New("this command ID belongs to another request")

// Type is what the lane must know of a command type.
type Type struct {
	// Needs names the types whose results must be published before this one relies on them.
	// Nil means not declared, and then the type always publishes alone. A type that needs
	// nothing declares an empty list.
	Needs []string
	// ForgetsRejections is set only for a type whose rejections the API contract says are not
	// remembered: a Worker's messages. They are answered Declined and not stored. Every other
	// rejection is stored, uses a sequence number and is final.
	ForgetsRejections bool
	// Control is set for a type that goes on at the storage limit: cancelling and ending, saving what is seen of an
	// attempt, repair, recovery, an audit, an inventory, and telling the owner. A type that says nothing is refused there.
	Control bool
}

// Shares reports whether a command of this type may be published together with earlier ones
// of the given types.
func (t Type) Shares(earlier ...string) bool {
	if t.Needs == nil {
		return false
	}
	for _, e := range earlier {
		for _, n := range t.Needs {
			if e == n {
				return false
			}
		}
	}
	return true
}

// Disposition is a command's outcome as the caller may know it.
type Disposition string

// The three dispositions of the API contract, and Declined, which is not one of them.
const (
	Released   Disposition = "RELEASED"
	Rejected   Disposition = "REJECTED"
	Unresolved Disposition = "OUTCOME_UNRESOLVED"
	// Declined answers a command that was not taken now and left no trace. It is not final:
	// the same ID may succeed later. The command's own package says it in its own terms.
	Declined Disposition = "DECLINED"
)

// Answer is the reply to a command. Sequence is the last published application sequence when it
// was given, and Generation the Factory generation. An unresolved answer names no record: the
// caller sends the same bytes again under the same ID.
type Answer struct {
	Command     string
	Disposition Disposition
	Changed     []store.Ref
	Rejection   *store.Rejection
	Sequence    int64
	Generation  int64
}

// published is the answer that a stored and published result gives, or ErrConflict.
func published(c store.Command, s store.Stored) (Answer, error) {
	var r struct {
		Provenance struct {
			Actor struct {
				ID string `json:"id"`
			} `json:"actor"`
		} `json:"provenance"`
		RequestDigest string      `json:"request_digest"`
		Disposition   Disposition `json:"disposition"`
		Released      struct {
			Changed []store.Ref `json:"changed"`
		} `json:"released"`
		Rejected *struct {
			Reason     string `json:"reason"`
			Detail     string `json:"detail"`
			NextAction string `json:"next_action"`
		} `json:"rejected"`
	}
	if err := json.Unmarshal(s.Result, &r); err != nil {
		return Answer{}, fmt.Errorf("the stored result of %s: %w", c.ID, err)
	}
	if r.RequestDigest != c.RequestDigest || r.Provenance.Actor.ID != c.Actor {
		return Answer{}, fmt.Errorf("%s: %w", c.ID, ErrConflict)
	}
	a := Answer{Command: c.ID, Disposition: r.Disposition, Changed: r.Released.Changed}
	if r.Rejected != nil {
		a.Rejection = &store.Rejection{Reason: r.Rejected.Reason, Detail: r.Rejected.Detail, NextAction: r.Rejected.NextAction}
	}
	return a, nil
}
