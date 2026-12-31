package attention

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types, for the lane.
const (
	RaiseType    = "attention.raise"
	CloseType    = "attention.close"
	NotClearType = "attention.not_clear"
	RewordType   = "attention.reword"
)

// Types is what the lane must know of them. Each decides on the published items, so it needs every earlier one of
// them published. All go on at the storage limit, where the owner has to decide something.
func Types() map[string]publication.Type {
	all := []string{RaiseType, CloseType, NotClearType, RewordType}
	types := map[string]publication.Type{}
	for _, name := range all {
		types[name] = publication.Type{Needs: all, Control: true}
	}
	return types
}

// Problem is what every raise says, wherever it comes from. The condition is the problem's identity.
type Problem struct {
	Condition  string
	Scope      []Ref
	Urgency    string
	NextAction string
	Answer     string  // NEEDED, or NONE if the item asks for nothing
	Action     *Action // the one option that can be confirmed, if any. The others are only described
}

// Desk raises and closes attention items. A problem counts as reported only when its command's answer is RELEASED,
// because only then is its record published.
type Desk struct {
	Lane *publication.Lane
	Now  func() time.Time
}

// Raise records a problem in the words of one of Factory's own templates: of its checks, of a Worker's result, or
// of a decision that is the owner's and has no package. Its caller raises a decision as soon as it is known. It opens
// the condition's item, or updates the open one, which keeps its first-raised time.
func (d *Desk) Raise(ctx context.Context, c store.Command, name string, facts map[string]string, evidence []Ref, p Problem) (publication.Answer, error) {
	// The request is what the caller sent and not the finished words, so that the same command gets its answer even
	// after its template has changed.
	return d.raise(ctx, c, p, []any{name, facts, append([]Ref{}, evidence...)}, func() (string, Author, Parts, error) {
		t, by, parts, err := write(name, facts, evidence)
		return t.source, by, parts, err
	})
}

func (d *Desk) raise(ctx context.Context, c store.Command, p Problem, request []any, words func() (string, Author, Parts, error)) (publication.Answer, error) {
	return d.submit(ctx, c, RaiseType, append(request, p), func(v *store.View) (Item, string, error) {
		source, by, parts, err := words()
		if err == nil && strings.HasPrefix(p.Condition, observed) != (source == "OBSERVATION") {
			err = fmt.Errorf("only an observation's condition starts with %q: %w", observed, ErrSource)
		}
		if err != nil {
			return Item{}, "", err
		}
		event := "attention_item.updated"
		i, err := Open(v.Attention(ctx, p.Condition))
		switch {
		case errors.Is(err, ErrNoItem):
			i, event = Item{Kind: "attention_item", SchemaVersion: 1, ID: newID("atn"), Source: source, Author: by,
				Condition: p.Condition, FirstRaisedAt: d.Now().UTC(), State: "OPEN"}, "attention_item.raised"
		case err != nil:
			return i, "", err
		case i.Source != source || source == "OBSERVATION" && i.Author != by:
			return i, "", ErrSource
		}
		i.Scope, i.Urgency, i.NextAction, i.Answer, i.OwnerAction = p.Scope, p.Urgency, p.NextAction, p.Answer, p.Action
		i.keep(parts, by)
		return i, event, nil
	})
}

// Close closes the condition's open item. Its caller has seen the condition end, or withdraws the question. If the
// condition comes back, that is a new item.
func (d *Desk) Close(ctx context.Context, c store.Command, condition, reason string) (publication.Answer, error) {
	return d.submit(ctx, c, CloseType, []any{condition, reason}, func(v *store.View) (Item, string, error) {
		i, err := Open(v.Attention(ctx, condition))
		i.State, i.Closed = "CLOSED", &Closed{d.Now().UTC(), reason}
		return i, "attention_item.closed", err
	})
}

// Open reads an open item that the store gave.
func Open(b []byte, found bool, err error) (i Item, _ error) {
	if err == nil && found {
		err = json.Unmarshal(b, &i)
	}
	if err == nil && i.State != "OPEN" {
		err = ErrNoItem
	}
	return i, err
}

// submit runs one command that saves the item that decide returns, as its next revision.
func (d *Desk) submit(ctx context.Context, c store.Command, kind string, request []any, decide func(*store.View) (Item, string, error)) (publication.Answer, error) {
	b, _ := json.Marshal([]any{c.Actor, c.Target, request}) // of these types, none fails
	c.Type, c.TypeVersion, c.RequestDigest = kind, 1, fmt.Sprintf("%x", sha256.Sum256(b))
	return d.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		i, event, err := decide(v)
		if err != nil {
			return store.Write{}, err
		}
		i.Revision++
		rec, err := i.record()
		if err != nil {
			return store.Write{}, err
		}
		return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: newID("evt"), Type: event, TypeVersion: 1,
			Subject: store.Ref{Kind: i.Kind, ID: i.ID, Revision: i.Revision}}}}, nil
	})
}

func newID(prefix string) string {
	var v [16]byte
	rand.Read(v[:]) // never fails: the program stops if the system gives no random bytes
	return fmt.Sprintf("%s_%x", prefix, v)
}
