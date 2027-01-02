package owner

import (
	"fmt"
	"strings"
	"time"
)

// The states of the program. All but Active are "not active", each for its own reason.
const (
	Active       = "ACTIVE"
	Starting     = "STARTING"      // nothing is wrong
	NoSecrets    = "NO_SECRETS"    // it has no key for the storage
	Unreachable  = "UNREACHABLE"   // the storage can't be asked
	NoFactory    = "NO_FACTORY"    // the storage said that it has none
	Another      = "OTHER_FACTORY" // the storage has another one
	Initializing = "INITIALIZING"  // a takeover began and hasn't ended
	NotOurs      = "OTHER_MACHINE" // another generation than this machine's is active
	Broken       = "NEEDS_REPAIR"  // something else on this machine is in the way
	Hold         = "RECOVERY_HOLD" // the local state isn't proved to be the published one
)

// Status is what the owner is told about the program. It is provisional, and may be old by the time it is read.
type Status struct {
	State, Why, Next     string
	Factory              string
	Generation, Sequence int64     // as published
	Pending              string    // why saved commands aren't published yet
	Again                time.Time // when that is tried next. Zero: not by itself
	Holds                []string  // what else doesn't go on, and why
	Waiting              []string  // commands that wait for a file to be stored
	Missing              []string  // what keeps attempts from starting
}

// String is for the owner's terminal: only printable ASCII, a line for each thing.
func (s Status) String() string {
	var b strings.Builder
	line := func(format string, a ...any) {
		b.WriteString(strings.Map(func(c rune) rune {
			if c < ' ' || c > '~' {
				return '?'
			}
			return c
		}, fmt.Sprintf(format, a...)) + "\n")
	}
	line("state: %s", s.State)
	if s.Factory != "" {
		line("factory: %s, generation %d, published up to %d", s.Factory, s.Generation, s.Sequence)
	}
	if s.Why != "" {
		line("why: %s", s.Why)
	}
	if s.Next != "" {
		line("what helps: %s", s.Next)
	}
	if s.Pending != "" && s.Again.IsZero() {
		line("not published yet: %s. It isn't tried again by itself.", s.Pending)
	} else if s.Pending != "" {
		line("not published yet: %s. Tried again at %s.", s.Pending, s.Again.UTC().Format(time.RFC3339))
	}
	for _, h := range s.Holds {
		line("held: %s", h)
	}
	for _, w := range s.Waiting {
		line("waiting: %s", w)
	}
	for _, m := range s.Missing {
		line("no attempt starts: %s", m)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
