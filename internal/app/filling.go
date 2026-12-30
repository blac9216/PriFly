// Package app is what PriFly does by itself, from the parts that the other packages are.
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// What the owner is told of before a limit is reached: 24 of the storage's 40 GiB (P12), and the size of database that the
// design is qualified for (P13). At twice that no whole copy of it can be sent any more (P12b).
const (
	storageWarning, databaseWarning = 24 << 30, 64 << 20

	storageFills, databaseFills = "the storage fills", "the database fills"
)

// Filling tells the owner of both, once each time.
type Filling struct {
	Read  func(func(published *store.View) error) error // query.Snapshot's
	Desk  *attention.Desk
	Actor string
}

// Look asks what is published. An outage ends nothing.
func (f *Filling) Look(ctx context.Context) error {
	var stored, granted, size int64
	told := map[string]bool{}
	if err := f.Read(func(v *store.View) (err error) {
		for _, c := range []string{storageFills, databaseFills} {
			if _, told[c], err = v.Attention(ctx, c); err != nil {
				return err
			}
		}
		if size, err = v.Size(); err == nil {
			stored, granted, err = v.Storage(ctx)
		}
		return err
	}); err != nil {
		return err
	}
	n := stored + granted
	return errors.Join(
		f.tell(ctx, storageFills, told[storageFills], n >= storageWarning, "Free space, or raise the limit.",
			fmt.Sprintf("%d MiB count against the storage's limit of 40 GiB: at most %d MiB are stored, and %d MiB are granted. New work stops when 32 GiB would be passed. Only stopping, cleaning up and repair go on from there, up to 40 GiB. Nothing is deleted.", n>>20, stored>>20, granted>>20)),
		f.tell(ctx, databaseFills, told[databaseFills], size >= databaseWarning, "Decide what becomes of a database this large.",
			fmt.Sprintf("The published database has %d MiB. From 64 MiB on, a whole copy of it, which is sent after a restart, has no second try. From 128 MiB on it can't be sent at all, and nothing is saved any more after the next restart. Nothing in PriFly makes it smaller.", size>>20)))
}

// tell opens the item of a condition that has begun, or closes that of one that is over.
func (f *Filling) tell(ctx context.Context, condition string, told, is bool, next, found string) (err error) {
	if told == is {
		return nil
	}
	id := make([]byte, 16)
	rand.Read(id)
	c, a := store.Command{ID: fmt.Sprintf("cmd_%x", id), Actor: f.Actor, Correlation: condition}, publication.Answer{}
	if is {
		a, err = f.Desk.Raise(ctx, c, "factory_check", map[string]string{"found": found}, nil,
			attention.Problem{Condition: condition, Scope: []attention.Ref{{Kind: "actor", ID: f.Actor}}, Urgency: "ACTION_REQUIRED", NextAction: next, Answer: "NONE"})
	} else {
		a, err = f.Desk.Close(ctx, c, condition, "It is below the warning again.")
	}
	if err == nil && a.Disposition != publication.Released {
		err = fmt.Errorf("%s: the owner's item is %s", condition, a.Disposition)
	}
	return err
}
