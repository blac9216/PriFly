//go:build linux

// Package arms launches a Worker Attempt, one published step after the other (C4): its claim, and its secret.
package arms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// Keeper is what this package needs of saved.Keeper.
type Keeper interface {
	Claim(ctx context.Context, c store.Command, kind string, b attempts.Binding, users saved.Users) (publication.Answer, error)
}

// Arms launches attempts.
type Arms struct {
	Keeper Keeper
	Users  saved.Users
	Actor  string
	Given  string // the private folder that holds one folder for each attempt
}

// Plan is one attempt to launch.
type Plan struct {
	attempts.Identity
	Kind    string // what kind of record its subject is
	Expires time.Time
	Allowed []attempts.Kind
}

// Launch claims an attempt, and then writes the secret that only it gets. Its error names the step where it stopped.
// A launch that stopped is never continued, also not by a new controller: its secret was only in memory, or is in a
// file that may be incomplete.
func (a *Arms) Launch(ctx context.Context, p Plan) error {
	secret, b := attempts.Bind(p.Identity, p.Expires, p.Allowed...)
	for _, step := range []struct {
		name string
		take func() error
	}{
		{"CLAIMED", func() error { return released(a.Keeper.Claim(ctx, a.command(p.Attempt), p.Kind, b, a.Users)) }},
		{"the secret's file", func() error { return channel.WriteCredentials(a.Given, p.Attempt, secret, p.Identity) }},
	} {
		if err := step.take(); err != nil {
			return fmt.Errorf("the launch of %s stopped at %s: %w", p.Attempt, step.name, err)
		}
	}
	return nil
}

// released makes an error of a step that is not published: the next one may not be taken then.
func released(got publication.Answer, err error) error {
	if err == nil && got.Disposition != publication.Released {
		err = errors.New("the step is not published: " + string(got.Disposition))
	}
	return err
}

func (a *Arms) command(attempt string) store.Command {
	var id [16]byte
	rand.Read(id[:]) // never fails: the program stops if the system gives no random bytes
	return store.Command{ID: "cmd_" + hex.EncodeToString(id[:]), Actor: a.Actor, Correlation: attempt}
}
