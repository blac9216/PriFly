// Package brief says what a new Pilot is told: what Factory's published records say now, and nothing of an earlier session.
package brief

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/blac9216/PriFly/internal/packets"
	"github.com/blac9216/PriFly/internal/query"
)

// Asker answers from the published records: a query.Reader.
type Asker interface {
	Ask(context.Context, query.Ask) (query.Answer, error)
}

const tries = 20 // before together gives up on records that go on changing

// together lets read ask for what belongs together. If something newer is published meanwhile, it reads all of it again.
func together(ctx context.Context, from Asker, read func(*state) error) (err error) {
	for range tries {
		if err = read(&state{Asker: from}); !errors.Is(err, query.ErrRestart) || ctx.Err() != nil {
			return err
		}
	}
	return fmt.Errorf("the records changed each time while they were read, %d times: %w", tries, err)
}

// state reads the published records as of its first answer.
type state struct {
	Asker
	begun                bool
	sequence, generation int64
}

func (s *state) Ask(ctx context.Context, q query.Ask) (query.Answer, error) {
	a, err := s.Asker.Ask(ctx, q)
	if err == nil && s.begun && (a.Sequence != s.sequence || a.Generation != s.generation) {
		err = query.ErrRestart
	}
	s.begun, s.sequence, s.generation = true, a.Sequence, a.Generation
	return a, err
}

// list is every record of a kind that is in one of these states.
func (s *state) list(ctx context.Context, kind string, states ...string) (rows []query.Row, err error) {
	for _, one := range states {
		for q := (query.Ask{Kind: kind, State: one}); ; {
			a, err := s.Ask(ctx, q)
			if err != nil {
				return nil, err
			}
			rows = append(rows, a.Rows...)
			if q.After = a.Next; q.After == "" {
				break
			}
		}
	}
	return rows, nil
}

// Waits says what work waits for the question that an answer shows. Without it, a brief says that PriFly can't tell.
// It gives IDs, because a Worker's words would stand in the brief as PriFly's own.
type Waits func(question query.Answer) []string

func (w Waits) say(question query.Answer) string {
	if w != nil {
		return cmp.Or(strings.Join(w(question), ", "), "no work waits")
	}
	about := []string{}
	for _, r := range question.Rows[0].Scope { // which is not what waits
		about = append(about, r.Kind+" "+r.ID)
	}
	return "PriFly can't tell yet which work waits. The question is about " + strings.Join(about, ", ")
}

// limit is in bytes of each list, and of all the questions, as they are quoted. What is longer is named with the command
// that reads it. Each is one line of the brief, and an AI tool leaves out a line of more than 30,000 without a word.
const limit = 20_000

// quoted is how long b is in the brief.
func quoted(b []byte) int {
	text, _ := json.Marshal(string(b))
	return len(text)
}

// fit gives the lines up to the limit, and says what is missing and how to read it.
func fit(lines []string, command string) []byte {
	if len(lines) == 0 {
		return []byte("none")
	}
	size := 0
	for n, line := range lines {
		if size += quoted([]byte(line)); size > limit {
			return []byte(strings.Join(append(lines[:n:n], fmt.Sprintf("%d more don't fit here: %s", len(lines)-n, command)), "\n"))
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func text(s string) packets.Input               { return packets.Input{Text: s} }
func refs(r ...packets.Reference) packets.Input { return packets.Input{References: r} }

// attach quotes b as data: what Workers wrote is in it.
func (s *state) attach(kind, id string, revision int64, b []byte) packets.Reference {
	c := packets.Content{Bytes: b, Digest: fmt.Sprintf("%x", sha256.Sum256(b)), Revision: strconv.FormatInt(max(revision, 1), 10)}
	source := "PriFly itself"
	if s.begun {
		source = fmt.Sprintf("Factory's published records, sequence %d", s.sequence)
	}
	return packets.Reference{Kind: kind, ID: id, Source: source, Authority: "evidence", Scope: "all of it, but for what it says is missing", Revision: c.Revision, Digest: c.Digest, Attached: &c}
}
