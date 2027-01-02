package saved

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// The command types of a launch (C4): the claim that begins it, and each later step.
const ClaimType, StepType = "attempt.claim", "attempt.step"

// Whoever asks for a refused claim or step gets one of these, store.ErrStep or store.ErrBound, and nothing is saved.
var (
	ErrClaimed    = errors.New("the attempt was claimed before, or is not admitted")
	ErrHeld       = errors.New("another attempt holds the Work Item")
	ErrNoUser     = errors.New("an attempt holds every Linux user of the range")
	ErrRange      = errors.New("the range of Linux users is empty, or reaches past what Linux can use")
	ErrGeneration = errors.New("another generation than the one that launches the attempt")
	ErrClosed     = errors.New("the attempt is closed: nothing is created or started for it any more")
	ErrWaiting    = errors.New("a received message waits: save that the container was seen running, and end the attempt once the message was answered")
)

// Users is the range of Linux users that attempts get, both ends included.
type Users struct{ First, Last int64 }

// lastUser is the highest number that Linux gives a user. The next one means "unchanged".
const lastUser = 1<<32 - 2

// Launch is attempt_launch.1.json, without what the writer adds.
type Launch struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Attempt       ref    `json:"attempt"`
	Generation    int64  `json:"generation"`
	User          int64  `json:"user"`
	Step          string `json:"step"`
	Said
}

// Claim saves in one write that this generation launches the attempt of b, b itself, and the lowest Linux user of the
// range that no attempt holds. An attempt holds its user until that is released, and the
// Work Item that its record names until that says TERMINATED. A claim that is saved and not yet published holds both too.
// kind and a repeated command are as in Bind.
func (k *Keeper) Claim(ctx context.Context, c store.Command, kind string, b attempts.Binding, users Users) (publication.Answer, error) {
	if users.First < 1 || users.First > users.Last || users.Last > lastUser {
		return publication.Answer{}, ErrRange
	}
	r := bound(kind, b)
	c.Type, c.TypeVersion, c.RequestDigest = ClaimType, 1, digest(r, users)
	return k.Lane.Submit(ctx, c, func(v *store.View) (store.Write, error) {
		a, err := look(ctx, v, b.Attempt)
		_, claimed, err2 := v.Binding(ctx, b.Attempt)
		others, err3 := launches(ctx, v)
		if err := errors.Join(err, err2, err3); err != nil {
			return store.Write{}, err
		}
		switch {
		case claimed || !a.open() || a.State != "ADMITTED":
			return store.Write{}, ErrClaimed
		case b.Generation != k.Generation:
			return store.Write{}, ErrGeneration
		case a.WorkItem.ID != "" && slices.ContainsFunc(others, func(h Held) bool { return h.WorkItem == a.WorkItem.ID && !h.Over() }):
			return store.Write{}, ErrHeld
		}
		for user := users.First; user <= users.Last; user++ {
			if held, err := v.UserHeld(ctx, user); err != nil {
				return store.Write{}, err
			} else if !held {
				return written(nil, change{"attempt_binding.bound", r}, change{"attempt_launch.claimed", Launch{Kind: "attempt_launch",
					SchemaVersion: 1, Revision: 1, Attempt: r.Attempt, Generation: k.Generation, User: user, Step: "CLAIMED"}})
			}
		}
		return store.Write{}, ErrNoUser
	})
}

// Launch is an attempt's published launch, and whether it was claimed.
func (k *Keeper) Launch(ctx context.Context, attempt string) (l Launch, found bool, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { l, found, err = launched(ctx, v, attempt); return err })
	return l, found, err
}

// Held is a launch, and the Work Item that its attempt is for, if it is for one.
type Held struct {
	Launch
	WorkItem string
	State    string // the attempt's
}

// Over says that the attempt is ended for good.
func (h Held) Over() bool { return h.State == "TERMINATED" }

// Seen is all that is published of one attempt.
type Seen struct {
	Held
	Role      string
	Cancelled string // why, if it was cancelled
	Result    string // how it ended, once it has
}

// Seen is what is published of an attempt, and whether there is one. Its launch is empty if nobody claimed it.
func (k *Keeper) Seen(ctx context.Context, attempt string) (s Seen, found bool, err error) {
	err = k.Published.Read(func(v *store.View) error {
		raw, there, err := v.Record(ctx, attempt)
		if err != nil || !there || !strings.HasPrefix(attempt, "att_") { // an ID also says the kind
			return err
		}
		var a struct {
			Role         string
			Result       string `json:"terminal_result"`
			Cancellation struct{ Reason string }
		}
		l, _, err := launched(ctx, v, attempt)
		is, err2 := look(ctx, v, attempt)
		if err = errors.Join(err, err2, json.Unmarshal(raw, &a)); err == nil {
			s, found = Seen{Held{l, is.WorkItem.ID, is.State}, a.Role, a.Cancellation.Reason, a.Result}, true
		}
		return err
	})
	return s, found, err
}

// Launches is every published launch whose attempt holds its Linux user.
func (k *Keeper) Launches(ctx context.Context) (all []Held, err error) {
	err = k.Published.Read(func(v *store.View) (err error) { all, err = launches(ctx, v); return err })
	return all, err
}

func launches(ctx context.Context, v *store.View) (all []Held, err error) {
	attempts, err := v.Launches(ctx)
	for _, id := range attempts {
		l, _, err := launched(ctx, v, string(id))
		a, err2 := look(ctx, v, string(id))
		if err := errors.Join(err, err2); err != nil {
			return nil, err
		}
		all = append(all, Held{l, a.WorkItem.ID, a.State})
	}
	return all, err
}

// Open is an attempt's launch, and whether the attempt was claimed by this generation and is open. Only then may
// something be armed for it.
func Open(ctx context.Context, v *store.View, attempt string, generation int64) (Launch, bool, error) {
	l, _, err := launched(ctx, v, attempt)
	a, err2 := look(ctx, v, attempt)
	err = errors.Join(err, err2)
	return l, err == nil && a.open() && l.Generation == generation, err
}

func launched(ctx context.Context, v *store.View, attempt string) (l Launch, found bool, err error) {
	b, there, err := v.Launch(ctx, attempt)
	if err == nil && !there {
		return l, false, nil
	}
	if err = whole(b, err, &l); err == nil && (l.Kind != "attempt_launch" || l.Attempt.ID != attempt) {
		err = errors.New("its record is another's")
	}
	if err != nil {
		return Launch{}, false, fmt.Errorf("the launch of %s: %w", attempt, err)
	}
	return l, true, nil
}
