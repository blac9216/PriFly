package attempts

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/blac9216/PriFly/schemas/worker"
)

// MaxMessageBytes is the size of the largest message. Larger evidence is referenced.
const MaxMessageBytes = 64 << 10

// SchemaVersion is the only version of the outer message that is accepted.
const SchemaVersion = 1

// Message is the outer message, as schemas/worker/message.1.json defines it.
type Message struct {
	SchemaVersion int    `json:"schema_version"`
	Kind          Kind   `json:"kind"`
	CommandID     string `json:"command_id"`
	Identity
	Number int64  `json:"number,omitempty"`
	Status string `json:"status,omitempty"`
	// Body holds the exact bytes sent. Only their being JSON has been checked.
	Body json.RawMessage `json:"body"`
}

// Outcome is what a receipt says about a message.
type Outcome string

const (
	// Released means that the right attempt delivered the message, never that its
	// content is right.
	Released Outcome = "released"
	Rejected Outcome = "rejected"
	// Unresolved means that a result or a size statement was accepted and its publication is not known yet.
	Unresolved Outcome = "unresolved"
)

// The other reasons for a rejection.
const (
	// Refused is all that a sender learns when the message fails authentication.
	Refused     Reason = "refused"
	TooLarge    Reason = "too_large"
	TooMany     Reason = "too_many"
	Malformed   Reason = "malformed"
	Conflict    Reason = "command_conflict"
	NotRunning  Reason = "not_running"
	Ended       Reason = "already_ended"
	OldProgress Reason = "old_progress"
	NoRepairs   Reason = "no_repairs_left"
)

// Receipt is the answer to the sender. Reason is set only when Outcome is Rejected.
type Receipt struct {
	Outcome Outcome `json:"outcome"`
	Reason  Reason  `json:"reason,omitempty"`
}

// Ref names a record at one revision.
type Ref struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

// Reply is the whole answer to the sender of a message. For a sender that failed authentication it is
// the receipt alone.
type Reply struct {
	Receipt
	Provisional bool   `json:"provisional,omitempty"` // of a kind that nothing is saved of. It then holds only this and the receipt
	Command     string `json:"command_id,omitempty"`
	Changed     *Ref   `json:"changed,omitempty"` // the binding, or a size statement's report, only when released
	Next        string `json:"next,omitempty"`    // what the sender does, when unresolved or when a form is wrong
	Wrong       string `json:"wrong,omitempty"`   // what is wrong with a result's form
	// The published sequence that the answer was given at, and the Factory generation.
	Sequence   *int64 `json:"published_sequence,omitempty"`
	Generation int64  `json:"generation,omitempty"`
}

// Answer is an accepted message that the caller remembers, with its answer as it is now:
// for a result or a size statement, Unresolved until it is published and Released after.
type Answer struct {
	CommandID string
	Kind      Kind
	Digest    [sha256.Size]byte // of the message's exact bytes
	Receipt   Receipt
}

// State is everything outside the binding and the message that a decision depends on.
// The caller must let no other message of the attempt in between reading it and saving
// the outcome, or two results could both be accepted.
type State struct {
	Now        time.Time
	Generation int64 // Factory's current one
	Running    bool
	Progress   int64 // the latest progress number kept, or 0
	Earlier    []Answer
}

// Decision is what to do with one message.
type Decision struct {
	Receipt Receipt
	// Why is the controller's own reason for a rejection. When Receipt says only
	// Refused, it names what was wrong: "secret", "current_generation" or a bound field.
	Why Reason
	// Message is set only when a new message was accepted, and Digest is that of its
	// exact bytes. A resend changes nothing and leaves both empty.
	Message *Message
	Digest  [sha256.Size]byte
	// Ends reports that the message ends the attempt's submissions.
	Ends bool
}

// Decide decides about the message raw, sent with the secret presented, to the attempt b
// binds.
func Decide(b Binding, presented, raw []byte, s State) Decision {
	reject := func(told, why Reason) Decision {
		return Decision{Receipt: Receipt{Rejected, told}, Why: why}
	}
	if !b.proves(presented) {
		return reject(Refused, "secret")
	}
	if b.Generation != s.Generation {
		return reject(Refused, "current_generation")
	}
	if len(raw) > MaxMessageBytes {
		return reject(TooLarge, TooLarge)
	}
	m, ok := parse(raw)
	if !ok {
		return reject(Malformed, Malformed)
	}
	if field := b.differs(m.Identity); field != "" {
		return reject(Refused, field)
	}

	digest, ended := sha256.Sum256(raw), false
	for _, a := range s.Earlier {
		if a.CommandID == m.CommandID {
			if a.Digest != digest {
				return reject(Conflict, Conflict)
			}
			return Decision{Receipt: a.Receipt, Why: a.Receipt.Reason}
		}
		ended = ended || a.Kind == Result && a.Receipt.Outcome != Rejected
	}
	why := b.denies(m.Kind, s.Now)
	switch {
	case why != "":
		return reject(why, why)
	case !s.Running:
		return reject(NotRunning, NotRunning)
	case ended:
		return reject(Ended, Ended)
	case m.Kind == Progress && m.Number <= s.Progress:
		return reject(OldProgress, OldProgress)
	}
	d := Decision{Receipt: Receipt{Outcome: Released}, Message: &m, Digest: digest}
	if m.Kind == Result {
		d.Receipt.Outcome, d.Ends = Unresolved, true
	}
	return d
}

// parse reads one message and reports whether it is what the schema describes. It gives
// no detail, because a detail could quote the message.
func parse(raw []byte) (m Message, ok bool) {
	// The typed read comes first: it refuses a number like 1e999999999, which the schema
	// library would expand.
	if !utf8.Valid(raw) || json.Unmarshal(raw, &m) != nil {
		return m, false
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return m, err == nil && messageSchema.Validate(doc) == nil && noRepeats(raw)
}

// noRepeats reports whether no member name occurs twice in the object raw or in the
// objects inside it, body excepted: its content is not this package's to judge.
func noRepeats(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.Token() // the opening brace: raw has passed the schema
	for seen := map[any]bool{}; d.More(); {
		name, _ := d.Token()
		var v json.RawMessage
		if d.Decode(&v) != nil || seen[name] || name != "body" && v[0] == '{' && !noRepeats(v) {
			return false
		}
		seen[name] = true
	}
	return true
}

var messageSchema = func() *jsonschema.Schema {
	const name = "message.1.json"
	file, err := worker.Files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(file))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource(name, doc); err != nil {
		panic(err)
	}
	return c.MustCompile(name)
}()
